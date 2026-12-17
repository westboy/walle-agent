package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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
	"github.com/cloudwego/eino/schema"
)

func TestTaskContinuationReconcilesGitBaselineChange(t *testing.T) {
	ctx := context.Background()
	bus, db := newTestEnv(t)
	workspace := initGitRepo(t)
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{
		Title: "范围复核", ModelID: MakeModelRef("p", "m"), WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound,
	}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	manager := workitem.NewManager(storage.NewWorkItemRepo(db, testTaskPolicy()), bus)
	create, err := builtin.NewTaskCreate(manager)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	if err := registry.Register(tools.Entry{Name: "TaskCreate", Risk: tools.RiskLow, Effect: tools.EffectNone, Tool: create}); err != nil {
		t.Fatal(err)
	}
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	taskRepo := storage.NewConversationTaskRepo(db, testTaskPolicy())
	var models atomic.Int32
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: runRepo,
		WorkTasks: manager, TaskRepo: taskRepo, ToolReg: registry, Approval: tools.NewApprovalManager(bus),
		Workspace: workspace, Resolver: workspacepkg.NewResolver(conversations, workspace),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			models.Add(1)
			return &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
				if turn == 1 {
					return autoTaskToolCall("create", "TaskCreate", `{"subject":"整理项目分析结论"}`), nil
				}
				return schema.AssistantMessage("已建立工作项。", nil), nil
			}}, nil
		},
	})
	preset := &Preset{ID: "scope-recheck", Tools: []string{"TaskCreate"}, PermissionMode: tools.PermAuto, MaxIterations: 1}
	modelRef := MakeModelRef("p", "m")
	_, _, done, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "整理项目分析结论", modelRef, preset, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, done); result.StopReason != storage.RunStopIterationLimit {
		t.Fatalf("initial result = %+v", result)
	}
	tasks, err := taskRepo.List(ctx, conversation.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %+v, err = %v", tasks, err)
	}
	view, err := taskRepo.GetView(ctx, conversation.ID, tasks[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := taskRepo.GetCheckpoint(ctx, conversation.ID, view.Task.ID, view.Task.CheckpointID)
	if err != nil || checkpoint.BaselineDigest == "" {
		t.Fatalf("initial checkpoint = %+v, err = %v", checkpoint, err)
	}
	oldDigest := checkpoint.BaselineDigest
	preset.MaxIterations = 3

	if err := os.WriteFile(filepath.Join(workspace, "next.txt"), []byte("next"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, workspace, "add", "next.txt")
	gitIn(t, workspace, "commit", "-m", "advance HEAD")

	drift := RunOptions{TaskContinuation: &RunTaskContinuation{TaskID: view.Task.ID, RequestID: "scope-drift", ExpectedRevision: view.Task.Revision}}
	_, _, driftDone, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "继续", modelRef, preset, drift)
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, driftDone); result.Status != storage.StatusDone {
		t.Fatalf("drift result = %+v", result)
	}
	ready, err := taskRepo.Get(ctx, conversation.ID, view.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ready.State != storage.ConversationTaskReady {
		t.Fatalf("reconciled task = %+v", ready)
	}
	refreshed, err := taskRepo.GetCheckpoint(ctx, conversation.ID, ready.ID, ready.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := taskBaselineDigest(ctx, workspace, refreshed.OperationIDs, view.Operations)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.BaselineDigest != expected || refreshed.BaselineDigest == oldDigest {
		t.Fatalf("reconciliation did not adopt the current baseline: old=%s new=%s expected=%s", oldDigest, refreshed.BaselineDigest, expected)
	}
	if models.Load() != 2 {
		t.Fatalf("reconciled continuation dispatched %d model calls", models.Load())
	}
}

func TestTaskScopeRecheckAdoptsCurrentGitBaseline(t *testing.T) {
	ctx := context.Background()
	bus, db := newTestEnv(t)
	workspace := initGitRepo(t)
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{
		Title: "内容复核", ModelID: MakeModelRef("p", "m"), WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound,
	}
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
	reader, err := builtin.NewFileRead(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "file_read", Tool: reader, Risk: tools.RiskLow, Effect: tools.EffectNone}); err != nil {
		t.Fatal(err)
	}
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
			return &taskAttemptModel{continuation: models.Load() > 1, itemID: continuationItemID, requireWorkspaceNotice: true, requireCurrentContent: "external change"}, nil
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
	preset := &Preset{ID: "content-recheck", Tools: []string{"TaskCreate", "TaskUpdate", "TaskComplete", "file_write", "file_read"}, PermissionMode: tools.PermAuto, MaxIterations: 1}
	modelRef := MakeModelRef("p", "m")
	_, _, done, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "创建结果并保留后续核验", modelRef, preset, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result := wait(done); result.StopReason != storage.RunStopIterationLimit {
		t.Fatalf("initial result = %+v", result)
	}
	tasks, err := taskRepo.List(ctx, conversation.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %+v, err = %v", tasks, err)
	}
	view, err := taskRepo.GetView(ctx, conversation.ID, tasks[0].ID)
	if err != nil || len(view.Items) != 1 || len(view.Operations) != 1 {
		t.Fatalf("initial view = %+v, err = %v", view, err)
	}
	continuationItemID = view.Items[0].ID
	checkpoint, err := taskRepo.GetCheckpoint(ctx, conversation.ID, view.Task.ID, view.Task.CheckpointID)
	if err != nil || checkpoint.BaselineDigest == "" {
		t.Fatalf("initial checkpoint = %+v, err = %v", checkpoint, err)
	}
	oldDigest := checkpoint.BaselineDigest
	path := filepath.Join(workspace, "receipt.txt")
	if err := os.WriteFile(path, []byte("external change"), 0o644); err != nil {
		t.Fatal(err)
	}
	blocked, err := taskRepo.MarkScopeChanged(ctx, conversation.ID, view.Task.ID, view.Task.Revision)
	if err != nil || blocked.State != storage.ConversationTaskNeedsReview || blocked.StopReason != storage.RunStopScopeChanged {
		t.Fatalf("blocked task = %+v, err = %v", blocked, err)
	}

	ready, err := engine.RecheckTaskWorkspace(ctx, conversation.ID, blocked.ID, blocked.Revision)
	if err != nil || ready.State != storage.ConversationTaskReady || models.Load() != 1 {
		t.Fatalf("content recheck rejected the current workspace: %+v, %v", ready, err)
	}
	refreshed, err := taskRepo.GetCheckpoint(ctx, conversation.ID, ready.ID, ready.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := taskBaselineDigest(ctx, workspace, refreshed.OperationIDs, view.Operations)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.BaselineDigest != expected || refreshed.BaselineDigest == oldDigest {
		t.Fatalf("recheck did not adopt the current baseline: old=%s new=%s expected=%s", oldDigest, refreshed.BaselineDigest, expected)
	}
	after, err := taskRepo.GetView(ctx, conversation.ID, ready.ID)
	if err != nil || len(after.Operations) != 1 || !after.Operations[0].EvidenceStale {
		t.Fatalf("recheck did not stale the old receipt: %+v, err = %v", after, err)
	}

	preset.MaxIterations = 4
	_, continued, continuedDone, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "继续剩余事项", modelRef, preset, RunOptions{
		TaskContinuation: &RunTaskContinuation{TaskID: ready.ID, RequestID: "continue-after-content-recheck", ExpectedRevision: ready.Revision},
	})
	if err != nil || continuedDone == nil {
		t.Fatalf("continuation after recheck did not start: %+v, %v", continued, err)
	}
	if result := wait(continuedDone); result.Status != storage.StatusDone {
		t.Fatalf("continuation after recheck = %+v", result)
	}
	if models.Load() != 2 {
		t.Fatalf("recheck and continuation dispatched %d model calls", models.Load())
	}
	finished, err := taskRepo.Get(ctx, conversation.ID, ready.ID)
	if err != nil || finished.State != storage.ConversationTaskCompleted {
		t.Fatalf("current evidence did not allow completion: %+v %v", finished, err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "external change" {
		t.Fatalf("continuation changed the reconciled file: %q, %v", got, err)
	}
}

func TestTaskScopeRecheckKeepsUnknownEffectReviewWithContentDrift(t *testing.T) {
	ctx := context.Background()
	_, db := newTestEnv(t)
	workspace := initGitRepo(t)
	identity, err := TaskWorkspaceIdentity(workspace)
	if err != nil {
		t.Fatal(err)
	}
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{
		Title: "未知效果与内容变化", ModelID: MakeModelRef("p", "m"), WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound,
	}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	workItems := storage.NewWorkItemRepo(db, testTaskPolicy())
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	taskRepo := storage.NewConversationTaskRepo(db, testTaskPolicy())
	input := storage.PrepareRunInput{
		ConversationID: conversation.ID, Content: "建立待复核任务", ModelRef: MakeModelRef("p", "m"), PresetID: "standard",
		WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound, WorkspaceIdentity: identity,
	}
	first, err := runRepo.Prepare(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	item := &storage.WorkItem{ConversationID: conversation.ID, RunID: first.Run.ID, Subject: "保留未知效果", Status: storage.WorkItemPending}
	if err := workItems.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: first.Run.ID, ConversationID: conversation.ID, AssistantMessageID: first.AssistantMessage.ID,
		MessageStatus: storage.StatusError, StopReason: storage.RunStopIterationLimit,
	}); err != nil {
		t.Fatal(err)
	}
	task, err := taskRepo.GetByRun(ctx, conversation.ID, first.Run.ID)
	if err != nil || task.State != storage.ConversationTaskReady {
		t.Fatalf("initial task = %+v, err = %v", task, err)
	}
	input.Content = "核验未知效果"
	input.TaskContinuation = &storage.TaskContinuationInput{TaskID: task.ID, ExpectedRevision: task.Revision, RequestID: "unknown-effect-content-drift"}
	active, err := runRepo.Prepare(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(workspace, "README.md")
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := taskFileDigest(file)
	_ = file.Close()
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := json.Marshal(tools.EffectEvidence{Path: "README.md", SHA256: digest})
	if err != nil {
		t.Fatal(err)
	}
	succeeded, err := workItems.BeginOperation(ctx, storage.TaskOperationInput{
		ConversationID: conversation.ID, RunID: active.Run.ID, OperationKey: "file:README.md",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: workspace,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := workItems.FinishOperation(ctx, storage.FinishTaskOperationInput{
		ConversationID: conversation.ID, RunID: active.Run.ID, OperationID: succeeded.ID, AttemptID: succeeded.AttemptID,
		Status: storage.TaskOperationSucceeded, Evidence: string(evidence),
	}); err != nil {
		t.Fatal(err)
	}
	unknown, err := workItems.BeginOperation(ctx, storage.TaskOperationInput{
		ConversationID: conversation.ID, RunID: active.Run.ID, OperationKey: "unknown-effect",
		ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec", Scope: "隔离服务请求", ReviewRequired: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := workItems.FinishOperation(ctx, storage.FinishTaskOperationInput{
		ConversationID: conversation.ID, RunID: active.Run.ID, OperationID: unknown.ID, AttemptID: unknown.AttemptID,
		Status: storage.TaskOperationUnknown, Evidence: "执行结果未知，需要人工核验",
	}); err != nil {
		t.Fatal(err)
	}
	if err := runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: active.Run.ID, ConversationID: conversation.ID, AssistantMessageID: active.AssistantMessage.ID,
		MessageStatus: storage.StatusError, StopReason: storage.RunStopScopeChanged,
	}); err != nil {
		t.Fatal(err)
	}
	blocked, err := taskRepo.Get(ctx, conversation.ID, task.ID)
	if err != nil || blocked.State != storage.ConversationTaskNeedsReview || blocked.StopReason != storage.RunStopScopeChanged {
		t.Fatalf("blocked task = %+v, err = %v", blocked, err)
	}
	if err := os.WriteFile(path, []byte("external content drift"), 0o644); err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(EngineDeps{TaskRepo: taskRepo, Resolver: workspacepkg.NewResolver(conversations, workspace)})
	rechecked, err := engine.RecheckTaskWorkspace(ctx, conversation.ID, blocked.ID, blocked.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if rechecked.State != storage.ConversationTaskNeedsReview || rechecked.StopReason != storage.RunStopUnknownEffect {
		t.Fatalf("content drift cleared unknown effect review: %+v", rechecked)
	}
	view, err := taskRepo.GetView(ctx, conversation.ID, task.ID)
	if err != nil || len(view.Operations) != 2 {
		t.Fatalf("operations after drift = %+v, %v", view, err)
	}
	for _, operation := range view.Operations {
		switch operation.ID {
		case succeeded.ID:
			if !operation.EvidenceStale {
				t.Fatalf("drifted receipt was not marked stale: %+v", operation)
			}
		case unknown.ID:
			if operation.Status != storage.TaskOperationUnknown || operation.EvidenceStale || operation.AcceptedFailure {
				t.Fatalf("unknown effect was resolved by content drift: %+v", operation)
			}
		}
	}
	record, err := taskRepo.GetWorkspaceReconciliation(ctx, conversation.ID, task.ID, rechecked.CheckpointID)
	if err != nil || len(record.Changes) == 0 || record.Changes[0].Kind != "file_modified" || record.Changes[0].Path != "README.md" {
		t.Fatalf("content drift reconciliation = %+v, %v", record, err)
	}
}

func TestTaskScopeRecheckKeepsUnknownEffectReviewWithoutDrift(t *testing.T) {
	ctx := context.Background()
	_, db := newTestEnv(t)
	workspace := initGitRepo(t)
	identity, err := TaskWorkspaceIdentity(workspace)
	if err != nil {
		t.Fatal(err)
	}
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{
		Title: "未知效果复核", ModelID: MakeModelRef("p", "m"), WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound,
	}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	workItems := storage.NewWorkItemRepo(db, testTaskPolicy())
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	taskRepo := storage.NewConversationTaskRepo(db, testTaskPolicy())
	input := storage.PrepareRunInput{
		ConversationID: conversation.ID, Content: "建立待复核任务", ModelRef: MakeModelRef("p", "m"), PresetID: "standard",
		WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound, WorkspaceIdentity: identity,
	}
	first, err := runRepo.Prepare(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	item := &storage.WorkItem{ConversationID: conversation.ID, RunID: first.Run.ID, Subject: "保留未知效果", Status: storage.WorkItemPending}
	if err := workItems.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: first.Run.ID, ConversationID: conversation.ID, AssistantMessageID: first.AssistantMessage.ID,
		MessageStatus: storage.StatusError, StopReason: storage.RunStopIterationLimit,
	}); err != nil {
		t.Fatal(err)
	}
	task, err := taskRepo.GetByRun(ctx, conversation.ID, first.Run.ID)
	if err != nil || task.State != storage.ConversationTaskReady {
		t.Fatalf("initial task = %+v, err = %v", task, err)
	}
	input.Content = "核验未知效果"
	input.TaskContinuation = &storage.TaskContinuationInput{TaskID: task.ID, ExpectedRevision: task.Revision, RequestID: "unknown-effect-recheck"}
	active, err := runRepo.Prepare(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	operation, err := workItems.BeginOperation(ctx, storage.TaskOperationInput{
		ConversationID: conversation.ID, RunID: active.Run.ID, OperationKey: "unknown-effect",
		ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec", Scope: "隔离服务请求", ReviewRequired: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := workItems.FinishOperation(ctx, storage.FinishTaskOperationInput{
		ConversationID: conversation.ID, RunID: active.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
		Status: storage.TaskOperationUnknown, Evidence: "执行结果未知，需要人工核验",
	}); err != nil {
		t.Fatal(err)
	}
	if err := runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: active.Run.ID, ConversationID: conversation.ID, AssistantMessageID: active.AssistantMessage.ID,
		MessageStatus: storage.StatusError, StopReason: storage.RunStopScopeChanged,
	}); err != nil {
		t.Fatal(err)
	}
	blocked, err := taskRepo.Get(ctx, conversation.ID, task.ID)
	if err != nil || blocked.State != storage.ConversationTaskNeedsReview || blocked.StopReason != storage.RunStopScopeChanged {
		t.Fatalf("blocked task = %+v, err = %v", blocked, err)
	}

	engine := NewEngine(EngineDeps{TaskRepo: taskRepo, Resolver: workspacepkg.NewResolver(conversations, workspace)})
	rechecked, err := engine.RecheckTaskWorkspace(ctx, conversation.ID, blocked.ID, blocked.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if rechecked.State != storage.ConversationTaskNeedsReview || rechecked.StopReason != storage.RunStopUnknownEffect {
		t.Fatalf("recheck cleared unknown effect review: %+v", rechecked)
	}
	checkpoint, err := taskRepo.GetCheckpoint(ctx, conversation.ID, rechecked.ID, rechecked.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	if checkpoint.Step != "workspace_rechecked" || checkpoint.Summary != "工作区复核通过" {
		t.Fatalf("recheck summary does not match retained review state: %+v", checkpoint)
	}
	reconciliation, err := taskRepo.GetWorkspaceReconciliation(ctx, conversation.ID, rechecked.ID, rechecked.CheckpointID)
	if err != nil || len(reconciliation.Changes) != 1 || reconciliation.Changes[0].Kind != "rechecked" {
		t.Fatalf("no-drift reconciliation = %+v, err = %v", reconciliation, err)
	}
}
