package services

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/artifact"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"
	"walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/tool"
)

func TestReadRunDiffPersistsNetChangesAcrossRestart(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	root, _, err := workspace.CanonicalizeDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	identity, err := agent.TaskWorkspaceIdentity(root)
	if err != nil {
		t.Fatal(err)
	}
	conv := &storage.Conversation{Title: "写入", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: root}
	other := &storage.Conversation{Title: "其他", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: root}
	for _, c := range []*storage.Conversation{conv, other} {
		if err := storage.NewConversationRepo(db).Create(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(root, "note.md")
	if err := os.WriteFile(path, []byte("local before\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runs := storage.NewRunRepo(db, testTaskPolicy())
	results := storage.NewRunResultRepo(db)
	writer, err := builtin.NewFileWriteWithRecorder(root, results.AddFile, results.SaveOriginal)
	if err != nil {
		t.Fatal(err)
	}
	execute := func(args ...string) string {
		record, err := runs.Prepare(ctx, storage.PrepareRunInput{ConversationID: conv.ID, Content: "修改", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: root, WorkspaceIdentity: identity})
		if err != nil {
			t.Fatal(err)
		}
		runID := record.Run.ID
		toolCtx := tools.WithRunContext(ctx, &tools.RunContext{RunID: runID, ConversationID: conv.ID, Workspace: root, WorkspaceBound: true})
		for _, arg := range args {
			if _, err := writer.InvokableRun(toolCtx, arg); err != nil {
				t.Fatal(err)
			}
		}
		if err := runs.Finish(ctx, storage.FinishRunInput{RunID: runID, ConversationID: conv.ID, AssistantMessageID: record.AssistantMessage.ID, MessageStatus: storage.StatusDone}); err != nil {
			t.Fatal(err)
		}
		return runID
	}
	first := execute(`{"path":"note.md","content":"temporary"}`, `{"path":"note.md","content":"one\n"}`, `{"path":"note.md","content":"two\n","append":true}`)
	second := execute(`{"path":"note.md","content":"three\n"}`)
	if err := os.WriteFile(path, []byte("later edit"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	service := NewRunResultService(storage.NewRunRepo(db, testTaskPolicy()), storage.NewRunResultRepo(db), storage.NewArtifactRepo(db), storage.NewMessageRepo(db), nil, nil, nil)
	service.resolver = workspace.NewResolver(storage.NewConversationRepo(db), root)
	out, err := service.GetRunOutputs(conv.ID, first)
	if err != nil || len(out.Files) != 1 || out.Files[0].Added != 2 || out.Files[0].Removed != 1 || out.Files[0].DiffState != "modified" {
		t.Fatalf("summary: %+v %v", out, err)
	}
	a, err := service.ReadRunDiff(conv.ID, first, "note.md", 1, 2)
	if err != nil || !a.Truncated || !strings.Contains(a.Content, "-local before") {
		t.Fatalf("first page %+v %v", a, err)
	}
	b, err := service.ReadRunDiff(conv.ID, first, "note.md", a.NextOffset, 2)
	if err != nil || b.Version != a.Version || b.Content != "+one\n+two" || b.Truncated {
		t.Fatalf("second page %+v %v", b, err)
	}
	later, err := service.ReadRunDiff(conv.ID, second, "note.md", 1, 500)
	if err != nil || later.Version == a.Version || !strings.Contains(later.Content, "+three") || strings.Contains(later.Content, "later edit") {
		t.Fatalf("new run %+v %v", later, err)
	}
	for _, tc := range [][2]string{{other.ID, "note.md"}, {conv.ID, "../note.md"}, {conv.ID, "another.md"}} {
		if _, err := service.ReadRunDiff(tc[0], first, tc[1], 1, 500); err == nil {
			t.Fatal("unauthorized snapshot", tc)
		}
	}
	if err := os.Rename(root, root+"-old"); err != nil {
		t.Fatal(err)
	}
	defer os.Rename(root+"-old", root)
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(root)
	if _, err := service.ReadRunDiff(conv.ID, first, "note.md", 1, 500); err == nil {
		t.Fatal("replaced workspace accepted")
	}
}

func TestRunResultServiceEnforcesConversationAndSourceOwnership(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	resultRepo := storage.NewRunResultRepo(db)
	artifactRepo := storage.NewArtifactRepo(db)
	trajRepo := storage.NewTrajectoryRepo(db)
	conversation := &storage.Conversation{Title: "来源会话"}
	other := &storage.Conversation{Title: "其他会话"}
	childConversation := &storage.Conversation{Title: "子会话"}
	for _, item := range []*storage.Conversation{conversation, other, childConversation} {
		if err := convRepo.Create(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	prepared, err := runRepo.Prepare(ctx, storage.PrepareRunInput{ConversationID: conversation.ID, Content: "执行"})
	if err != nil {
		t.Fatal(err)
	}
	validation := &storage.RunValidation{RunID: prepared.Run.ID, ItemID: "v1", Action: "go test ./...", CallID: "call-1"}
	if err := resultRepo.StartValidation(ctx, validation); err != nil {
		t.Fatal(err)
	}
	exitCode := 0
	if err := resultRepo.FinishValidation(ctx, validation.ID, storage.ValidationPassed, &exitCode, "通过"); err != nil {
		t.Fatal(err)
	}
	if err := resultRepo.AddFile(ctx, &storage.RunFile{RunID: prepared.Run.ID, WorkspacePath: "/workspace", RelativePath: "main.go", Source: "file_write"}); err != nil {
		t.Fatal(err)
	}
	artifactRecord := &storage.Artifact{ConversationID: conversation.ID, RunID: prepared.Run.ID, Title: "报告", Type: "markdown"}
	if err := artifactRepo.Create(ctx, artifactRecord, "第一版"); err != nil {
		t.Fatal(err)
	}
	service := NewRunResultService(runRepo, resultRepo, artifactRepo, msgRepo, trajRepo, storage.NewPlanRepo(db, testTaskPolicy()), storage.NewWorkItemRepo(db, testTaskPolicy()))
	detail, err := service.GetRunDetail(conversation.ID, prepared.Run.ID)
	if err != nil || len(detail.Validations) != 1 || len(detail.Files) != 1 || len(detail.Artifacts) != 1 || detail.Artifacts[0].Version != 1 {
		t.Fatalf("run detail = %+v, %v", detail, err)
	}
	outputs, err := service.GetRunOutputs(conversation.ID, prepared.Run.ID)
	if err != nil || len(outputs.Files) != 1 || outputs.Files[0].RelativePath != "main.go" ||
		len(outputs.Artifacts) != 1 || outputs.Artifacts[0].ArtifactID != artifactRecord.ID || outputs.Artifacts[0].Version != 1 {
		t.Fatalf("run outputs = %+v, %v", outputs, err)
	}
	if _, err := service.GetRunDetail(other.ID, prepared.Run.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("cross-conversation run read error = %v", err)
	}
	if _, err := service.GetRunOutputs(other.ID, prepared.Run.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("cross-conversation run outputs error = %v", err)
	}
	artifactService := NewArtifactService(artifact.NewManager(artifactRepo, eventbus.New(64)), msgRepo)
	if _, err := artifactService.GetDetail(other.ID, artifactRecord.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("cross-conversation artifact read error = %v", err)
	}

	child, err := runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: childConversation.ID, ParentRunID: prepared.Run.ID, Content: "子任务",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.GetRunDetail(conversation.ID, child.Run.ID); err != nil {
		t.Fatalf("child run should be readable from parent conversation: %v", err)
	}

	adopted := &storage.Message{ConversationID: other.ID, Role: storage.RoleAssistant, Status: storage.StatusDone, RunID: prepared.Run.ID}
	if err := msgRepo.Create(ctx, adopted); err != nil {
		t.Fatal(err)
	}
	if _, err := service.GetRunDetail(other.ID, prepared.Run.ID); err != nil {
		t.Fatalf("compare adoption source should be readable: %v", err)
	}
	if _, err := artifactService.GetDetail(other.ID, artifactRecord.ID); err != nil {
		t.Fatalf("compare adoption artifact should be readable: %v", err)
	}

	if _, err := artifactService.UpdateContent(conversation.ID, artifactRecord.ID, "第二版"); err != nil {
		t.Fatal(err)
	}
	detail, err = service.GetRunDetail(conversation.ID, prepared.Run.ID)
	if err != nil || detail.Artifacts[0].Version != 1 {
		t.Fatalf("run must keep the original artifact version: %+v, %v", detail, err)
	}
	outputs, err = service.GetRunOutputs(conversation.ID, prepared.Run.ID)
	if err != nil || outputs.Artifacts[0].Version != 1 {
		t.Fatalf("message outputs must keep the original artifact version: %+v, %v", outputs, err)
	}

	const legacyID = "legacy-run-without-execution-row"
	legacy := &storage.Message{ConversationID: conversation.ID, Role: storage.RoleAssistant, Status: storage.StatusDone, RunID: legacyID}
	if err := msgRepo.Create(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	comparison := &storage.Message{ConversationID: other.ID, Role: storage.RoleUser, Status: storage.StatusDone, RunID: legacyID}
	if err := msgRepo.Create(ctx, comparison); err != nil {
		t.Fatal(err)
	}
	if err := trajRepo.Append(ctx, &storage.RunEvent{RunID: legacyID, Seq: 1, Type: "delta", Payload: []byte(`{"text":"legacy output"}`)}); err != nil {
		t.Fatal(err)
	}
	legacyDetail, err := service.GetRunDetail(conversation.ID, legacyID)
	if err != nil || legacyDetail.Source != "legacy" || legacyDetail.Status != storage.RunDone || legacyDetail.CreatedAt != legacy.CreatedAt.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("legacy run detail = %+v, %v", legacyDetail, err)
	}
	if events, err := service.GetRunEvents(conversation.ID, legacyID); err != nil || len(events) != 1 {
		t.Fatalf("legacy trace = %+v, %v", events, err)
	}
	if _, err := service.GetRunDetail(other.ID, legacyID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("other conversation must not read legacy evidence: %v", err)
	}
}

func TestRunResultServiceReadsActualShellEvidenceWithoutTrajectory(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	workspace := t.TempDir()
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := context.Background()
	planRepo := storage.NewPlanRepo(db, testTaskPolicy())
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	resultRepo := storage.NewRunResultRepo(db)
	conversation := &storage.Conversation{Title: "计划验证"}
	if err := storage.NewConversationRepo(db).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	chain := &storage.Plan{ConversationID: conversation.ID, Status: storage.PlanDraft}
	if err := planRepo.Create(ctx, chain); err != nil {
		t.Fatal(err)
	}
	const structured = `{
		"goal":"生成报告","writePaths":["report.txt"],"steps":[{"title":"生成"}],"validations":[
			{"id":"success","name":"成功命令","action":"echo evidence-fixture","expected":"退出码为 0"},
			{"id":"failure","name":"失败命令","action":"exit 7","expected":"退出码为 0"},
			{"id":"cancelled","name":"取消命令","action":"echo cancelled > cancelled-marker.txt","expected":"退出码为 0"},
			{"id":"unknown","name":"未能保存结果","action":"echo finished","expected":"退出码为 0"},
			{"id":"untouched","name":"尚未执行","action":"echo untouched","expected":"退出码为 0"}
		]
	}`
	if err := planRepo.PublishVersion(ctx, storage.PublishVersionInput{
		PlanID: chain.ID, ExpectedVersion: 0, FromStatus: storage.PlanDraft, ToStatus: storage.PlanAwaiting,
		Version: storage.PlanVersion{PlanID: chain.ID, Version: 1, Body: "已确认的验证", StructuredJSON: structured},
	}); err != nil {
		t.Fatal(err)
	}
	chain, err = planRepo.Get(ctx, chain.ID)
	if err != nil {
		t.Fatal(err)
	}
	const runID = "test-confirmed-validation"
	if err := planRepo.ConfirmVersion(ctx, storage.ConfirmPlanInput{
		PlanID: chain.ID, ExpectedVersion: 1, ExpectedRevision: chain.Revision,
		RunID: runID, ConversationID: conversation.ID, ModelRef: "p::m", EndpointID: "endpoint", PresetID: "standard",
		WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound, ConfigJSON: `{}`,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := runRepo.ClaimPendingWithMessages(ctx, storage.ClaimPendingInput{
		RunID: runID, ConversationID: conversation.ID, Content: "开始验证",
	}); err != nil {
		t.Fatal(err)
	}
	trajRepo := storage.NewTrajectoryRepo(db)
	service := NewRunResultService(runRepo, resultRepo, storage.NewArtifactRepo(db), storage.NewMessageRepo(db), trajRepo, planRepo, storage.NewWorkItemRepo(db, testTaskPolicy()))
	bus := eventbus.New(8)
	approval := tools.NewApprovalManager(bus)
	approvalEvents, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	runContext := &tools.RunContext{
		ConversationID: conversation.ID, RunID: runID, Workspace: workspace, WorkspaceBound: true,
		PermissionMode: tools.PermAuto, Approval: approval,
		Verification: &tools.RunVerification{
			PlanID: chain.ID, Version: 1, FinishContext: ctx,
			Commands: map[string]string{
				"success": "echo evidence-fixture", "failure": "exit 7", "cancelled": "echo cancelled > cancelled-marker.txt",
				"unknown": "echo finished", "untouched": "echo untouched",
			},
		},
	}
	shell := runEvidenceShell(t, workspace, resultRepo)
	invocationCtx, cancelInvocation := context.WithTimeout(ctx, 10*time.Second)
	defer cancelInvocation()
	invocation := tools.WithRunContext(invocationCtx, runContext)
	type shellOutcome struct {
		out string
		err error
	}
	validationResult := make(chan shellOutcome, 1)
	go func() {
		out, err := shell.InvokableRun(invocation, `{"command":"echo mismatched > rejected-marker.txt","validationItemId":"success"}`)
		validationResult <- shellOutcome{out: out, err: err}
	}()
	select {
	case value := <-approvalEvents:
		event := value.(events.StreamEvent)
		if event.Type != events.EventInterrupt || event.RunID != runID {
			t.Fatalf("unexpected shell approval event: %+v", event)
		}
		request := event.Payload.(tools.ApprovalRequest)
		if err := approval.Resolve(request.ToolCallID, tools.ApprovalDecision{Allow: true, Remember: true}); err != nil {
			t.Fatal(err)
		}
	case <-invocationCtx.Done():
		t.Fatal("high-risk shell did not request approval")
	}
	mismatch := <-validationResult
	if mismatch.err != nil || !strings.Contains(mismatch.out, "本次调用未执行") {
		t.Fatalf("mismatched validation command must return non-fatal unexecuted feedback, out=%q err=%v", mismatch.out, mismatch.err)
	}
	if _, err := shell.InvokableRun(invocation, `{"command":"echo evidence-fixture","validationItemId":"success"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := shell.InvokableRun(invocation, `{"command":"exit 7"}`); err != nil {
		t.Fatalf("configured shell reports nonzero exit in output: %v", err)
	}
	cancelCtx, cancel := context.WithCancel(invocation)
	defer cancel()
	cancelShell := runEvidenceShell(t, workspace, evidenceRecorder{RunResultRepo: resultRepo, afterStart: cancel})
	if _, err := cancelShell.InvokableRun(cancelCtx, `{"command":"echo cancelled > cancelled-marker.txt","validationItemId":"cancelled"}`); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled command error = %v", err)
	}
	unknownShell := runEvidenceShell(t, workspace, evidenceRecorder{RunResultRepo: resultRepo, finishErr: errors.New("write unavailable")})
	archiveOut, archiveErr := unknownShell.InvokableRun(invocation, `{"command":"echo finished","validationItemId":"unknown"}`)
	if archiveErr != nil || !strings.Contains(archiveOut, "验证结果归档暂不可用") || !strings.Contains(archiveOut, "finished") {
		t.Fatalf("validation archive failure must degrade without losing real output, out=%q err=%v", archiveOut, archiveErr)
	}
	for _, name := range []string{"rejected-marker.txt", "cancelled-marker.txt"} {
		if _, err := os.Stat(filepath.Join(workspace, name)); !os.IsNotExist(err) {
			t.Fatalf("command ran unexpectedly, marker %s: %v", name, err)
		}
	}

	detail, err := service.GetRunDetail(conversation.ID, runID)
	if err != nil || len(detail.Validations) != 5 {
		t.Fatalf("validation details = %+v, %v", detail, err)
	}
	verdicts := make(map[string]RunValidationDTO, len(detail.Validations))
	for _, validation := range detail.Validations {
		verdicts[validation.ItemID] = validation
	}
	for itemID, want := range map[string]string{
		"success": storage.ValidationPassed, "failure": storage.ValidationFailed, "cancelled": storage.ValidationCancelled,
		"unknown": storage.ValidationUnknown, "untouched": storage.ValidationNotRun,
	} {
		if got := verdicts[itemID].Status; got != want {
			t.Errorf("%s = %q, want %q", itemID, got, want)
		}
	}
	for itemID, code := range map[string]int{"success": 0, "failure": 7} {
		evidence := verdicts[itemID]
		if evidence.ExitCode == nil || *evidence.ExitCode != code || evidence.CallID == "" || evidence.StartedAt == nil || evidence.FinishedAt == nil {
			t.Errorf("incomplete %s evidence: %+v", itemID, evidence)
		}
	}
	if verdicts["unknown"].StartedAt == nil || verdicts["unknown"].FinishedAt != nil || verdicts["untouched"].StartedAt != nil {
		t.Fatal("unknown and unexecuted checks must retain distinct timestamps")
	}
	if events, err := trajRepo.ListByRun(ctx, runID); err != nil || len(events) != 0 {
		t.Fatalf("test must remain independent of diagnostic traces: %v, %v", events, err)
	}
}

func runEvidenceShell(t *testing.T, workspace string, recorder builtin.ShellValidationRecorder) tool.InvokableTool {
	t.Helper()
	shell, err := builtin.NewShellExecWithRecorder(workspace, recorder)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	if err := registry.Register(tools.Entry{Name: "shell_exec", Tool: shell, Risk: tools.RiskHigh}); err != nil {
		t.Fatal(err)
	}
	guarded, err := registry.WrapWhitelist([]string{"shell_exec"}, nil, nil)
	if err != nil || len(guarded) != 1 {
		t.Fatalf("shell must use the common tool guard: %v", err)
	}
	return guarded[0].(tool.InvokableTool)
}

type evidenceRecorder struct {
	*storage.RunResultRepo
	afterStart func()
	finishErr  error
}

func (r evidenceRecorder) StartValidation(ctx context.Context, validation *storage.RunValidation) error {
	if err := r.RunResultRepo.StartValidation(ctx, validation); err != nil {
		return err
	}
	if r.afterStart != nil {
		r.afterStart()
	}
	return nil
}

func (r evidenceRecorder) FinishValidation(ctx context.Context, id, status string, exitCode *int, summary string) error {
	if r.finishErr != nil {
		return r.finishErr
	}
	return r.RunResultRepo.FinishValidation(ctx, id, status, exitCode, summary)
}
