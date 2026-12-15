package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"
	"walle-agent/internal/workitem"
	workspacepkg "walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/model"
)

func TestTaskContinuationReconcilesExternalFileChangeBeforeModel(t *testing.T) {
	ctx := context.Background()
	bus, db := newTestEnv(t)
	workspace := initGitRepo(t)
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "工作区恢复", ModelID: MakeModelRef("p", "m"), WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	manager := workitem.NewManager(storage.NewWorkItemRepo(db, testTaskPolicy()), bus)
	create, err := builtin.NewTaskCreate(manager)
	if err != nil {
		t.Fatal(err)
	}
	update, err := builtin.NewTaskUpdate(manager)
	if err != nil {
		t.Fatal(err)
	}
	complete, err := builtin.NewTaskComplete(manager)
	if err != nil {
		t.Fatal(err)
	}
	write, err := builtin.NewFileWriteWithRecorder(workspace, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	if err := registry.Register(tools.Entry{Name: "TaskCreate", Risk: tools.RiskLow, Effect: tools.EffectNone, Tool: create}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "TaskUpdate", Risk: tools.RiskLow, Effect: tools.EffectNone, Tool: update}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "TaskComplete", Risk: tools.RiskLow, Effect: tools.EffectNone, Tool: complete}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "file_write", Risk: tools.RiskHigh, Effect: tools.EffectReported, Tool: write}); err != nil {
		t.Fatal(err)
	}
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	taskRepo := storage.NewConversationTaskRepo(db, testTaskPolicy())
	var models atomic.Int32
	var continuationItemID string
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: runRepo,
		WorkTasks: manager, TaskRepo: taskRepo, ToolReg: registry, Approval: tools.NewApprovalManager(bus),
		Workspace: workspace, Resolver: workspacepkg.NewResolver(conversations, workspace),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			models.Add(1)
			return &taskAttemptModel{continuation: models.Load() > 1, itemID: continuationItemID, requireWorkspaceNotice: true}, nil
		},
	})
	changes, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	wait := func(done <-chan RunResult) RunResult {
		t.Helper()
		deadline := time.After(15 * time.Second)
		for {
			select {
			case result := <-done:
				return result
			case value := <-changes:
				event := value.(events.StreamEvent)
				if event.Type == events.EventInterrupt {
					request := event.Payload.(tools.ApprovalRequest)
					if err := engine.Approval().Resolve(request.ToolCallID, tools.ApprovalDecision{Allow: true}); err != nil {
						t.Fatal(err)
					}
				}
			case <-deadline:
				t.Fatal("task run did not finish")
				return RunResult{}
			}
		}
	}
	preset := &Preset{ID: "reconcile", Tools: []string{"TaskCreate", "TaskUpdate", "TaskComplete", "file_write"}, PermissionMode: tools.PermAuto, MaxIterations: 1}
	modelRef := MakeModelRef("p", "m")
	_, original, done, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "创建待核对后续结果", modelRef, preset, RunOptions{TaskAutoContinue: true})
	if err != nil {
		t.Fatal(err)
	}
	if result := wait(done); result.StopReason != storage.RunStopIterationLimit {
		t.Fatalf("initial result = %+v", result)
	}
	tasks, err := taskRepo.List(ctx, conversation.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %+v, %v", tasks, err)
	}
	view, err := taskRepo.GetView(ctx, conversation.ID, tasks[0].ID)
	if err != nil || len(view.Items) != 1 {
		t.Fatalf("view = %+v, %v", view, err)
	}
	continuationItemID = view.Items[0].ID
	if err := os.WriteFile(filepath.Join(workspace, "receipt.txt"), []byte("external change"), 0o644); err != nil {
		t.Fatal(err)
	}
	preset.MaxIterations = 3
	_, continued, continuedDone, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "继续", modelRef, preset, RunOptions{
		TaskContinuation: &RunTaskContinuation{TaskID: tasks[0].ID, RequestID: "reconcile-external", ExpectedRevision: tasks[0].Revision},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result := wait(continuedDone); result.Status != storage.StatusDone || result.StopReason == storage.RunStopScopeChanged {
		t.Fatalf("continued result = %+v", result)
	}
	if models.Load() != 2 || continued.RunID == original.RunID {
		t.Fatalf("models = %d, continued = %s", models.Load(), continued.RunID)
	}
	view, err = taskRepo.GetView(ctx, conversation.ID, tasks[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Operations) == 0 || !view.Operations[len(view.Operations)-1].EvidenceStale {
		t.Fatalf("operations = %+v", view.Operations)
	}
}

func TestInspectTaskWorkspaceReconcilesFileDeletion(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	path := filepath.Join(workspace, "receipt.txt")
	if err := os.WriteFile(path, []byte("known result"), 0o644); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := taskFileDigest(file)
	_ = file.Close()
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := json.Marshal(tools.EffectEvidence{Path: "receipt.txt", SHA256: digest})
	if err != nil {
		t.Fatal(err)
	}
	operation := storage.TaskOperation{ID: "operation", Status: storage.TaskOperationSucceeded, Evidence: string(evidence)}
	_, baselineDigest, baselineJSON, err := captureTaskBaseline(ctx, workspace, []string{operation.ID}, []storage.TaskOperation{operation})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := TaskWorkspaceIdentity(workspace)
	if err != nil {
		t.Fatal(err)
	}
	facts := &storage.TaskResumeFacts{
		Task:       &storage.ConversationTask{WorkspaceIdentity: identity},
		Checkpoint: &storage.TaskCheckpoint{OperationIDs: []string{operation.ID}, BaselineDigest: baselineDigest, BaselineJSON: baselineJSON},
		Operations: []storage.TaskOperation{operation},
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	inspection, err := (&Engine{}).inspectTaskWorkspace(ctx, "", workspace, facts)
	if err != nil {
		t.Fatal(err)
	}
	if len(inspection.Changes) != 1 || inspection.Changes[0].Kind != "file_deleted" || inspection.Changes[0].Path != "receipt.txt" || inspection.Changes[0].OperationID != operation.ID {
		t.Fatalf("changes = %+v", inspection.Changes)
	}
	if len(inspection.StaleOperationIDs) != 1 || inspection.StaleOperationIDs[0] != operation.ID {
		t.Fatalf("stale operations = %+v", inspection.StaleOperationIDs)
	}
}

func TestInspectTaskWorkspaceRejectsDirectoryIdentityChange(t *testing.T) {
	workspace := t.TempDir()
	facts := &storage.TaskResumeFacts{
		Task:       &storage.ConversationTask{WorkspaceIdentity: "different-directory"},
		Checkpoint: &storage.TaskCheckpoint{},
	}
	_, err := (&Engine{}).inspectTaskWorkspace(context.Background(), "", workspace, facts)
	if !errors.Is(err, errTaskScopeChanged) {
		t.Fatalf("identity change error = %v", err)
	}
}

func TestInspectTaskWorkspaceRejectsEvidenceTypeChange(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	path := filepath.Join(workspace, "receipt.txt")
	if err := os.WriteFile(path, []byte("known result"), 0o644); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := taskFileDigest(file)
	_ = file.Close()
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := json.Marshal(tools.EffectEvidence{Path: "receipt.txt", SHA256: digest})
	if err != nil {
		t.Fatal(err)
	}
	operation := storage.TaskOperation{ID: "operation", Status: storage.TaskOperationSucceeded, Evidence: string(evidence)}
	_, baselineDigest, baselineJSON, err := captureTaskBaseline(ctx, workspace, []string{operation.ID}, []storage.TaskOperation{operation})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := TaskWorkspaceIdentity(workspace)
	if err != nil {
		t.Fatal(err)
	}
	facts := &storage.TaskResumeFacts{
		Task:       &storage.ConversationTask{WorkspaceIdentity: identity},
		Checkpoint: &storage.TaskCheckpoint{OperationIDs: []string{operation.ID}, BaselineDigest: baselineDigest, BaselineJSON: baselineJSON},
		Operations: []storage.TaskOperation{operation},
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = (&Engine{}).inspectTaskWorkspace(ctx, "", workspace, facts)
	if !errors.Is(err, errTaskScopeChanged) {
		t.Fatalf("evidence type change error = %v", err)
	}
}

func TestTaskResumeTextDescribesWorkspaceReconciliation(t *testing.T) {
	facts := &storage.TaskResumeFacts{
		Task: &storage.ConversationTask{OriginalRequest: "原始请求", Objective: "当前目标", CompletionCriteria: "完成条件"},
		WorkspaceReconciliation: &storage.TaskWorkspaceReconciliation{Changes: []storage.TaskWorkspaceChange{
			{Kind: "file_modified", Path: "receipt.txt"},
			{Kind: "git"},
		}},
		Operations: []storage.TaskOperation{{ID: "operation", Status: storage.TaskOperationSucceeded, Evidence: "文件写入完成", EvidenceStale: true}},
	}
	text := taskResumeText(facts, nil)
	for _, want := range []string{"## 工作区已重新同步", "receipt.txt：内容已变化", "Git 分支或 HEAD 已变化", "历史回执过期", "文件写入完成"} {
		if !strings.Contains(text, want) {
			t.Fatalf("resume text missing %q:\n%s", want, text)
		}
	}
}

func TestInspectTaskWorkspaceHandlesMissingCheckpointByWorkspaceMode(t *testing.T) {
	t.Run("legacy unbound", func(t *testing.T) {
		facts := &storage.TaskResumeFacts{Task: &storage.ConversationTask{WorkspaceMode: storage.WorkspaceUnbound}}
		inspection, err := (&Engine{}).inspectTaskWorkspace(context.Background(), "", "", facts)
		if err != nil || len(inspection.Changes) != 0 {
			t.Fatalf("legacy unbound inspection = %+v, %v", inspection, err)
		}
	})
	t.Run("bound", func(t *testing.T) {
		workspace := t.TempDir()
		identity, err := TaskWorkspaceIdentity(workspace)
		if err != nil {
			t.Fatal(err)
		}
		facts := &storage.TaskResumeFacts{Task: &storage.ConversationTask{WorkspaceMode: storage.WorkspaceBound, WorkspaceIdentity: identity}}
		_, err = (&Engine{}).inspectTaskWorkspace(context.Background(), "", workspace, facts)
		if !errors.Is(err, errTaskScopeChanged) {
			t.Fatalf("bound task without checkpoint error = %v", err)
		}
	})
}
