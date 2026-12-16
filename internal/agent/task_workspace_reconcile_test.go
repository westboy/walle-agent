package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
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

func TestTaskContinuationWorkspaceIdentityChangeFailsRunBeforeModel(t *testing.T) {
	ctx := context.Background()
	bus, db := newTestEnv(t)
	workspace := initGitRepo(t)
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "目录身份硬停止", ModelID: MakeModelRef("p", "m"), WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	manager := workitem.NewManager(storage.NewWorkItemRepo(db, testTaskPolicy()), bus)
	create, err := builtin.NewTaskCreate(manager)
	if err != nil {
		t.Fatal(err)
	}
	write, err := builtin.NewFileWrite(workspace)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	if err := registry.Register(tools.Entry{Name: "TaskCreate", Risk: tools.RiskLow, Effect: tools.EffectNone, Tool: create}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "file_write", Risk: tools.RiskHigh, Effect: tools.EffectReported, Tool: write}); err != nil {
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
			return &taskAttemptModel{continuation: models.Load() > 1}, nil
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
	preset := &Preset{ID: "identity-stop", Tools: []string{"TaskCreate", "file_write"}, PermissionMode: tools.PermAuto, MaxIterations: 1}
	modelRef := MakeModelRef("p", "m")
	_, _, done, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "建立目录身份任务", modelRef, preset, RunOptions{})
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
	original := tasks[0]
	oldPath := workspace + "-replaced"
	if err := os.Rename(workspace, oldPath); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(oldPath)
	if err := os.Mkdir(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	preset.MaxIterations = 3
	_, continued, continuedDone, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "继续", modelRef, preset, RunOptions{
		TaskContinuation: &RunTaskContinuation{TaskID: original.ID, RequestID: "identity-stop", ExpectedRevision: original.Revision},
	})
	if err != nil {
		t.Fatalf("identity drift was rejected before a Run could finish: %v", err)
	}
	if continuedDone == nil || continued.RunID == "" {
		t.Fatal("identity drift did not produce a terminal Run")
	}
	result := wait(continuedDone)
	if result.Status != storage.StatusError || result.StopReason != storage.RunStopScopeChanged || result.FailureCode != storage.RunFailureWorkspaceChanged {
		t.Fatalf("identity drift result = %+v", result)
	}
	if models.Load() != 1 {
		t.Fatalf("identity drift dispatched %d model calls", models.Load())
	}
	run, err := runRepo.Get(ctx, continued.RunID)
	if err != nil || run.Status != storage.RunFailed || run.StopReason != storage.RunStopScopeChanged || run.FailureCode != string(storage.RunFailureWorkspaceChanged) {
		t.Fatalf("persisted identity drift Run = %+v, %v", run, err)
	}
	task, err := taskRepo.Get(ctx, conversation.ID, original.ID)
	if err != nil || task.State != storage.ConversationTaskNeedsReview || task.StopReason != storage.RunStopScopeChanged || task.ActiveRunID != "" {
		t.Fatalf("identity drift task = %+v, %v", task, err)
	}
	if task.WorkspaceMode != original.WorkspaceMode || task.WorkspacePath != original.WorkspacePath || task.WorkspaceIdentity != original.WorkspaceIdentity {
		t.Fatalf("identity drift replaced the saved task scope: %+v", task)
	}
}

func TestTaskContinuationInvalidRootFailsRunBeforeModel(t *testing.T) {
	for _, scenario := range []string{"deleted", "replaced_by_file", "inaccessible_parent"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			bus, db := newTestEnv(t)
			parent := t.TempDir()
			workspace := filepath.Join(parent, "workspace")
			if err := os.Mkdir(workspace, 0o755); err != nil {
				t.Fatal(err)
			}
			conversations := storage.NewConversationRepo(db)
			conversation := &storage.Conversation{Title: "失效目录终态", ModelID: MakeModelRef("p", "m"), WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound}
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
							return autoTaskToolCall("create", "TaskCreate", `{"subject":"目录失效后保留任务"}`), nil
						}
						return schema.AssistantMessage("不应调用模型。", nil), nil
					}}, nil
				},
			})
			preset := &Preset{ID: "invalid-root", Tools: []string{"TaskCreate"}, PermissionMode: tools.PermAuto, MaxIterations: 1}
			modelRef := MakeModelRef("p", "m")
			_, original, done, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "建立任务", modelRef, preset, RunOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if result := waitAutoTaskResult(t, done); result.StopReason != storage.RunStopIterationLimit {
				t.Fatalf("initial result = %+v", result)
			}
			tasks, err := taskRepo.List(ctx, conversation.ID)
			if err != nil || len(tasks) != 1 {
				t.Fatalf("tasks = %+v, %v", tasks, err)
			}
			task := tasks[0]
			switch scenario {
			case "deleted":
				if err := os.RemoveAll(workspace); err != nil {
					t.Fatal(err)
				}
			case "replaced_by_file":
				if err := os.RemoveAll(workspace); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(workspace, []byte("not a directory"), 0o644); err != nil {
					t.Fatal(err)
				}
			case "inaccessible_parent":
				if err := os.RemoveAll(workspace); err != nil {
					t.Fatal(err)
				}
				if err := os.RemoveAll(parent); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(parent, []byte("not a directory"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			preset.MaxIterations = 3
			_, continued, continuedDone, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "继续", modelRef, preset, RunOptions{
				TaskContinuation: &RunTaskContinuation{TaskID: task.ID, RequestID: "invalid-root-" + scenario, ExpectedRevision: task.Revision},
			})
			if err != nil {
				t.Fatalf("invalid root did not produce a terminal Run: %v", err)
			}
			if continuedDone == nil || continued.RunID == "" || continued.RunID == original.RunID {
				t.Fatalf("invalid root continuation = %+v", continued)
			}
			result := waitAutoTaskResult(t, continuedDone)
			if result.Status != storage.StatusError || result.StopReason != storage.RunStopScopeChanged || result.FailureCode != storage.RunFailureWorkspaceChanged {
				t.Fatalf("invalid root result = %+v", result)
			}
			if models.Load() != 1 {
				t.Fatalf("invalid root dispatched %d model calls", models.Load())
			}
			run, err := runRepo.Get(ctx, continued.RunID)
			if err != nil || run.Status != storage.RunFailed || run.StopReason != storage.RunStopScopeChanged || run.FailureCode != string(storage.RunFailureWorkspaceChanged) {
				t.Fatalf("persisted invalid root Run = %+v, %v", run, err)
			}
			stored, err := taskRepo.Get(ctx, conversation.ID, task.ID)
			if err != nil || stored.State != storage.ConversationTaskNeedsReview || stored.StopReason != storage.RunStopScopeChanged || stored.ActiveRunID != "" {
				t.Fatalf("invalid root task = %+v, %v", stored, err)
			}
			if stored.WorkspacePath != task.WorkspacePath || stored.WorkspaceMode != task.WorkspaceMode || stored.WorkspaceIdentity != task.WorkspaceIdentity {
				t.Fatalf("invalid root replaced saved scope: %+v", stored)
			}
		})
	}
}

func TestDeferredWorkspaceAdmissionRetainsIdentityValidation(t *testing.T) {
	ctx := context.Background()
	bus, db := newTestEnv(t)
	workspace := t.TempDir()
	identity, err := TaskWorkspaceIdentity(workspace)
	if err != nil {
		t.Fatal(err)
	}
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "延迟准入验证", ModelID: MakeModelRef("p", "m"), WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	manager := workitem.NewManager(storage.NewWorkItemRepo(db, testTaskPolicy()), bus)
	var probeCalls atomic.Int32
	probe, err := utils.InferTool("probe", "identity guard probe", func(context.Context, struct{}) (string, error) {
		probeCalls.Add(1)
		return "executed", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	if err := registry.Register(tools.Entry{Name: "probe", Tool: probe, Risk: tools.RiskLow, Effect: tools.EffectNone}); err != nil {
		t.Fatal(err)
	}
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	taskRepo := storage.NewConversationTaskRepo(db, testTaskPolicy())
	workItems := storage.NewWorkItemRepo(db, testTaskPolicy())
	prepared, err := runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: conversation.ID, Content: "建立延迟准入任务", ModelRef: MakeModelRef("p", "m"), PresetID: "standard",
		WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound, WorkspaceIdentity: identity,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := workItems.CreateForExecution(ctx, &storage.WorkItem{ConversationID: conversation.ID, RunID: prepared.Run.ID, Subject: "保留目录身份", Status: storage.WorkItemPending}); err != nil {
		t.Fatal(err)
	}
	if err := runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: conversation.ID, AssistantMessageID: prepared.AssistantMessage.ID,
		MessageStatus: storage.StatusError, StopReason: storage.RunStopIterationLimit,
	}); err != nil {
		t.Fatal(err)
	}
	task, err := taskRepo.GetByRun(ctx, conversation.ID, prepared.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: runRepo,
		WorkTasks: manager, TaskRepo: taskRepo, ToolReg: registry, Approval: tools.NewApprovalManager(bus),
		Workspace: workspace, Resolver: workspacepkg.NewResolver(conversations, workspace),
	})
	savedPath := workspace + "-saved"
	if err := os.Rename(workspace, savedPath); err != nil {
		t.Fatal(err)
	}
	options := RunOptions{TaskContinuation: &RunTaskContinuation{TaskID: task.ID, RequestID: "deferred-validation", ExpectedRevision: task.Revision}}
	if !engine.deferWorkspaceAdmission(ctx, conversation.ID, &options) {
		t.Fatal("deferred admission did not load the saved task scope")
	}
	if options.ValidateWorkspace == nil || options.Workspace != task.WorkspacePath || options.workspaceIdentity != task.WorkspaceIdentity {
		t.Fatalf("deferred admission lost saved scope validation: %+v", options)
	}
	if err := os.Rename(savedPath, workspace); err != nil {
		t.Fatal(err)
	}
	if err := options.ValidateWorkspace(ctx); err != nil {
		t.Fatalf("restored original root failed validation: %v", err)
	}
	preset := &Preset{ID: "deferred-validation", Tools: []string{"probe"}, PermissionMode: tools.PermAuto, MaxIterations: 1}
	active, err := engine.prepareRun(ctx, "deferred-validation-run", conversation, "继续", MakeModelRef("p", "m"), "p", "m", preset, options)
	if err != nil {
		t.Fatal(err)
	}
	if active.Options.ValidateWorkspace == nil {
		t.Fatal("PreparedRun.Options lost deferred workspace validation")
	}
	reboundWorkspace := t.TempDir()
	if _, err := db.SQL.ExecContext(ctx, `UPDATE conversations SET workspace_path = ?, workspace_mode = ? WHERE id = ?`, reboundWorkspace, storage.WorkspaceBound, conversation.ID); err != nil {
		t.Fatal(err)
	}
	if err := active.Options.ValidateWorkspace(ctx); !errors.Is(err, errTaskScopeChanged) {
		t.Fatalf("rebound conversation validation error = %v", err)
	}
	runTools, err := engine.buildRunTools(conversation.ID, active.AssistantMessage.ID, active.RunID, preset, active.Options)
	if err != nil {
		t.Fatal(err)
	}
	_, err = runTools.allowedTools["probe"].InvokableRun(tools.WithRunContext(ctx, runTools.context), `{}`)
	if !errors.Is(err, errTaskScopeChanged) {
		t.Fatalf("tool guard accepted a rebound conversation: %v", err)
	}
	if probeCalls.Load() != 0 {
		t.Fatalf("tool executed after conversation rebinding: %d calls", probeCalls.Load())
	}
	if _, err := db.SQL.ExecContext(ctx, `UPDATE conversations SET workspace_path = ?, workspace_mode = ? WHERE id = ?`, workspace, storage.WorkspaceBound, conversation.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(workspace, savedPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := active.Options.ValidateWorkspace(ctx); !errors.Is(err, errTaskScopeChanged) {
		t.Fatalf("replaced root validation error = %v", err)
	}
	runTools, err = engine.buildRunTools(conversation.ID, active.AssistantMessage.ID, active.RunID, preset, active.Options)
	if err != nil {
		t.Fatal(err)
	}
	_, err = runTools.allowedTools["probe"].InvokableRun(tools.WithRunContext(ctx, runTools.context), `{}`)
	if !errors.Is(err, errTaskScopeChanged) {
		t.Fatalf("tool guard validation error = %v", err)
	}
	if probeCalls.Load() != 0 {
		t.Fatalf("tool executed after workspace identity changed: %d calls", probeCalls.Load())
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
	if len(inspection.Changes) != 2 || inspection.Changes[0].Kind != "file_deleted" || inspection.Changes[0].Path != "receipt.txt" || inspection.Changes[0].OperationID != operation.ID || inspection.Changes[1].Kind != "worktree" {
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

func TestInspectTaskWorkspaceReconcilesEvidenceDirectoryChange(t *testing.T) {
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
	inspection, err := (&Engine{}).inspectTaskWorkspace(ctx, "", workspace, facts)
	if err != nil {
		t.Fatalf("directory replacement must be recoverable: %v", err)
	}
	if len(inspection.Changes) == 0 || inspection.Changes[0].Kind != "file_type_changed" || inspection.Changes[0].Path != "receipt.txt" || inspection.Changes[0].OperationID != operation.ID {
		t.Fatalf("directory replacement changes = %+v", inspection.Changes)
	}
	if len(inspection.StaleOperationIDs) != 1 || inspection.StaleOperationIDs[0] != operation.ID {
		t.Fatalf("directory replacement stale operations = %+v", inspection.StaleOperationIDs)
	}
}

func TestInspectTaskWorkspaceRejectsEvidenceSymlink(t *testing.T) {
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
	if err := os.Symlink("missing.txt", path); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	_, err = (&Engine{}).inspectTaskWorkspace(ctx, "", workspace, facts)
	if !errors.Is(err, errTaskScopeChanged) {
		t.Fatalf("symlink replacement error = %v", err)
	}
}

func TestInspectTaskWorkspaceRejectsEscapingParentSymlink(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "receipt.txt"), []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(workspace, "parent")
	if err := os.Mkdir(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, "receipt.txt")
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
	evidence, err := json.Marshal(tools.EffectEvidence{Path: "parent/receipt.txt", SHA256: digest})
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
	if err := os.RemoveAll(parent); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, parent); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	_, err = (&Engine{}).inspectTaskWorkspace(ctx, "", workspace, facts)
	if !errors.Is(err, errTaskScopeChanged) {
		t.Fatalf("escaping parent symlink error = %v", err)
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

func TestInspectTaskWorkspaceHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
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
	identity, err := TaskWorkspaceIdentity(workspace)
	if err != nil {
		t.Fatal(err)
	}
	facts := &storage.TaskResumeFacts{
		Task:       &storage.ConversationTask{WorkspaceIdentity: identity},
		Checkpoint: &storage.TaskCheckpoint{OperationIDs: []string{operation.ID}},
		Operations: []storage.TaskOperation{operation},
	}
	if _, err := (&Engine{}).inspectTaskWorkspace(ctx, "", workspace, facts); !errors.Is(err, context.Canceled) {
		t.Fatalf("workspace inspection cancellation error = %v", err)
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, _, err := inspectTaskFile(ctx, root, "receipt.txt", digest); !errors.Is(err, context.Canceled) {
		t.Fatalf("file inspection cancellation error = %v", err)
	}
}

func TestUniqueTaskWorkspaceChangesPreservesAuditDetails(t *testing.T) {
	changes := []storage.TaskWorkspaceChange{
		{Kind: "file_modified", Path: "Receipt.txt", BeforeHash: "generic", AfterHash: "generic"},
		{Kind: "file_modified", Path: "Receipt.txt", OperationID: "operation", BeforeHash: "before", AfterHash: "after"},
		{Kind: "worktree", Path: "Receipt.txt"},
		{Kind: "index", Path: "Receipt.txt"},
		{Kind: "untracked", Path: "Receipt.txt"},
		{Kind: "worktree", Path: "Receipt.txt"},
	}
	got := uniqueTaskWorkspaceChanges(changes)
	if len(got) != 4 {
		t.Fatalf("changes = %+v, want 4 distinct audit entries", got)
	}
	if got[0].Kind != "file_modified" || got[0].OperationID != "operation" || got[0].BeforeHash != "before" || got[0].AfterHash != "after" {
		t.Fatalf("evidence-backed change lost precedence: %+v", got[0])
	}
}

func TestUniqueTaskWorkspaceChangesRespectsPlatformCaseSensitivity(t *testing.T) {
	changes := []storage.TaskWorkspaceChange{
		{Kind: "worktree", Path: "Receipt.txt"},
		{Kind: "worktree", Path: "receipt.txt"},
	}
	got := uniqueTaskWorkspaceChanges(changes)
	want := 2
	if runtime.GOOS == "windows" {
		want = 1
	}
	if len(got) != want {
		t.Fatalf("case-distinct changes = %d, want %d on %s", len(got), want, runtime.GOOS)
	}
}

func TestTaskContinuationUnmergedIndexFailsTemporarilyBeforeModel(t *testing.T) {
	ctx := context.Background()
	bus, db := newTestEnv(t)
	workspace := initGitRepo(t)
	identity, err := TaskWorkspaceIdentity(workspace)
	if err != nil {
		t.Fatal(err)
	}
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "暂存区冲突", ModelID: MakeModelRef("p", "m"), WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	taskRepo := storage.NewConversationTaskRepo(db, testTaskPolicy())
	workItems := storage.NewWorkItemRepo(db, testTaskPolicy())
	prepared, err := runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: conversation.ID, Content: "建立暂存区检查任务", ModelRef: MakeModelRef("p", "m"), PresetID: "standard",
		WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound, WorkspaceIdentity: identity,
	})
	if err != nil {
		t.Fatal(err)
	}
	item := &storage.WorkItem{ConversationID: conversation.ID, RunID: prepared.Run.ID, Subject: "保留文件回执", Status: storage.WorkItemInProgress}
	if err := workItems.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	operation, err := workItems.BeginOperation(ctx, storage.TaskOperationInput{
		ConversationID: conversation.ID, RunID: prepared.Run.ID, OperationKey: "file:README.md",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: workspace,
	})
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
	if err := workItems.FinishOperation(ctx, storage.FinishTaskOperationInput{
		ConversationID: conversation.ID, RunID: prepared.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
		Status: storage.TaskOperationSucceeded, Evidence: string(evidence),
	}); err != nil {
		t.Fatal(err)
	}
	view, err := taskRepo.GetView(ctx, conversation.ID, operation.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	_, baselineDigest, baselineJSON, err := captureTaskBaseline(ctx, workspace, []string{operation.ID}, view.Operations)
	if err != nil {
		t.Fatal(err)
	}
	if err := runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: conversation.ID, AssistantMessageID: prepared.AssistantMessage.ID,
		MessageStatus: storage.StatusError, StopReason: storage.RunStopIterationLimit,
		Checkpoint: &storage.TaskCheckpointInput{Step: "attempt_finished", Summary: "已保存文件回执", OperationIDs: []string{operation.ID}, BaselineDigest: baselineDigest, BaselineJSON: baselineJSON},
	}); err != nil {
		t.Fatal(err)
	}
	task, err := taskRepo.Get(ctx, conversation.ID, operation.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	base := gitTestOutput(t, workspace, "", "rev-parse", "HEAD:README.md")
	ours := gitTestOutput(t, workspace, "ours", "hash-object", "-w", "--stdin")
	theirs := gitTestOutput(t, workspace, "theirs", "hash-object", "-w", "--stdin")
	gitTestOutput(t, workspace, fmt.Sprintf("100644 %s 1\tREADME.md\n100644 %s 2\tREADME.md\n100644 %s 3\tREADME.md\n", base, ours, theirs), "update-index", "--index-info")
	if unmerged := gitTestOutput(t, workspace, "", "ls-files", "--unmerged", "README.md"); !strings.Contains(unmerged, "README.md") {
		t.Fatalf("fixture did not create an unmerged index: %q", unmerged)
	}
	var models atomic.Int32
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: runRepo,
		WorkTasks: workitem.NewManager(workItems, bus), TaskRepo: taskRepo, ToolReg: tools.NewRegistry(), Approval: tools.NewApprovalManager(bus),
		Workspace: workspace, Resolver: workspacepkg.NewResolver(conversations, workspace),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			models.Add(1)
			return &autoTaskModel{script: func(context.Context, int) (*schema.Message, error) {
				return schema.AssistantMessage("不应调用模型。", nil), nil
			}}, nil
		},
	})
	preset := &Preset{ID: "unmerged-index", Tools: []string{}, PermissionMode: tools.PermAuto, MaxIterations: 1}
	_, continued, done, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "继续", MakeModelRef("p", "m"), preset, RunOptions{
		TaskContinuation: &RunTaskContinuation{TaskID: task.ID, RequestID: "unmerged-index", ExpectedRevision: task.Revision},
	})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusError || result.StopReason != storage.RunStopTemporaryFailure || result.FailureCode != storage.RunFailureWorkspaceInspection {
		t.Fatalf("unmerged index result = %+v", result)
	}
	if result.FailureCode == storage.RunFailureWorkspaceChanged || models.Load() != 0 {
		t.Fatalf("unmerged index classification = %s, model calls = %d", result.FailureCode, models.Load())
	}
	run, err := runRepo.Get(ctx, continued.RunID)
	if err != nil || run.Status != storage.RunFailed || run.StopReason != storage.RunStopTemporaryFailure || run.FailureCode != string(storage.RunFailureWorkspaceInspection) {
		t.Fatalf("persisted unmerged index Run = %+v, %v", run, err)
	}
	stored, err := taskRepo.Get(ctx, conversation.ID, task.ID)
	if err != nil || stored.State != storage.ConversationTaskReady || stored.StopReason != storage.RunStopTemporaryFailure {
		t.Fatalf("unmerged index task = %+v, %v", stored, err)
	}
}

func gitTestOutput(t *testing.T, dir, input string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", dir}, args...)...)
	command.Stdin = strings.NewReader(input)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

type taskFileFSStub struct {
	lstat func(string) (os.FileInfo, error)
	open  func(string) (*os.File, error)
}

func (s taskFileFSStub) Lstat(path string) (os.FileInfo, error) { return s.lstat(path) }
func (s taskFileFSStub) Open(path string) (*os.File, error)     { return s.open(path) }

func TestInspectTaskFileAtomicReplacementIsRecoverable(t *testing.T) {
	dir := t.TempDir()
	oldPath := filepath.Join(dir, "old.txt")
	newPath := filepath.Join(dir, "new.txt")
	if err := os.WriteFile(oldPath, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldInfo, err := os.Stat(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	newInfo, err := os.Stat(newPath)
	if err != nil {
		t.Fatal(err)
	}
	oldFile, err := os.Open(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := taskFileDigest(oldFile)
	_ = oldFile.Close()
	if err != nil {
		t.Fatal(err)
	}
	newFile, err := os.Open(newPath)
	if err != nil {
		t.Fatal(err)
	}
	expectedNew, err := taskFileDigest(newFile)
	_ = newFile.Close()
	if err != nil {
		t.Fatal(err)
	}
	lstatCalls := 0
	stub := taskFileFSStub{
		lstat: func(string) (os.FileInfo, error) {
			lstatCalls++
			if lstatCalls == 1 {
				return oldInfo, nil
			}
			return newInfo, nil
		},
		open: func(string) (*os.File, error) { return os.Open(newPath) },
	}
	change, matched, err := inspectTaskFileWithFS(context.Background(), stub, "receipt.txt", expected)
	if err != nil || matched {
		t.Fatalf("atomic replacement = %+v, matched=%v, err=%v", change, matched, err)
	}
	if change.Kind != "file_modified" || change.Path != "receipt.txt" || change.AfterHash != expectedNew {
		t.Fatalf("atomic replacement change = %+v", change)
	}
}

func TestInspectTaskFileOpenOldLstatNewUsesCurrentHash(t *testing.T) {
	dir := t.TempDir()
	oldPath := filepath.Join(dir, "old.txt")
	newPath := filepath.Join(dir, "new.txt")
	if err := os.WriteFile(oldPath, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldInfo, err := os.Stat(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	newInfo, err := os.Stat(newPath)
	if err != nil {
		t.Fatal(err)
	}
	expected := taskFilePathDigest(t, oldPath)
	expectedNew := taskFilePathDigest(t, newPath)
	lstatCalls, openCalls := 0, 0
	stub := taskFileFSStub{
		lstat: func(string) (os.FileInfo, error) {
			lstatCalls++
			if lstatCalls == 1 {
				return oldInfo, nil
			}
			return newInfo, nil
		},
		open: func(string) (*os.File, error) {
			openCalls++
			if openCalls == 1 {
				return os.Open(oldPath)
			}
			return os.Open(newPath)
		},
	}
	change, matched, err := inspectTaskFileWithFS(context.Background(), stub, "receipt.txt", expected)
	if err != nil || matched {
		t.Fatalf("Open(old)/Lstat(new) = %+v, matched=%v, err=%v", change, matched, err)
	}
	if change.Kind != "file_modified" || change.AfterHash != expectedNew {
		t.Fatalf("Open(old)/Lstat(new) hashed the stale inode: %+v", change)
	}
}

func TestInspectTaskFilePostDigestReplacementUsesCurrentHash(t *testing.T) {
	dir := t.TempDir()
	oldPath := filepath.Join(dir, "old.txt")
	newPath := filepath.Join(dir, "new.txt")
	if err := os.WriteFile(oldPath, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldInfo, err := os.Stat(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	newInfo, err := os.Stat(newPath)
	if err != nil {
		t.Fatal(err)
	}
	expected := taskFilePathDigest(t, oldPath)
	expectedNew := taskFilePathDigest(t, newPath)
	lstatCalls, openCalls := 0, 0
	stub := taskFileFSStub{
		lstat: func(string) (os.FileInfo, error) {
			lstatCalls++
			if lstatCalls <= 2 {
				return oldInfo, nil
			}
			return newInfo, nil
		},
		open: func(string) (*os.File, error) {
			openCalls++
			if openCalls == 1 {
				return os.Open(oldPath)
			}
			return os.Open(newPath)
		},
	}
	change, matched, err := inspectTaskFileWithFS(context.Background(), stub, "receipt.txt", expected)
	if err != nil || matched {
		t.Fatalf("post-digest replacement = %+v, matched=%v, err=%v", change, matched, err)
	}
	if change.Kind != "file_modified" || change.AfterHash != expectedNew {
		t.Fatalf("post-digest replacement hashed the stale inode: %+v", change)
	}
}

func taskFilePathDigest(t *testing.T, path string) string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := taskFileDigest(file)
	_ = file.Close()
	if err != nil {
		t.Fatal(err)
	}
	return digest
}

func TestInspectTaskFileTransientLstatFailureIsTemporary(t *testing.T) {
	stub := taskFileFSStub{lstat: func(string) (os.FileInfo, error) { return nil, errors.New("transient lstat failure") }}
	_, _, err := inspectTaskFileWithFS(context.Background(), stub, "receipt.txt", strings.Repeat("a", 64))
	if !errors.Is(err, errTaskWorkspaceInspection) {
		t.Fatalf("transient lstat error = %v", err)
	}
}

func TestInspectTaskWorkspaceParentTypeChangeIsRecoverable(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	parent := filepath.Join(workspace, "parent")
	if err := os.Mkdir(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, "receipt.txt")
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
	evidence, err := json.Marshal(tools.EffectEvidence{Path: "parent/receipt.txt", SHA256: digest})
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
	if err := os.RemoveAll(parent); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(parent, []byte("parent is a file"), 0o644); err != nil {
		t.Fatal(err)
	}
	inspection, err := (&Engine{}).inspectTaskWorkspace(ctx, "", workspace, facts)
	if err != nil {
		t.Fatalf("parent type change must be recoverable: %v", err)
	}
	if len(inspection.Changes) == 0 || (inspection.Changes[0].Kind != "file_type_changed" && inspection.Changes[0].Kind != "file_deleted") || inspection.Changes[0].Path != "parent/receipt.txt" {
		t.Fatalf("parent type change = %+v", inspection.Changes)
	}
	if len(inspection.StaleOperationIDs) != 1 || inspection.StaleOperationIDs[0] != operation.ID {
		t.Fatalf("parent type change stale operations = %+v", inspection.StaleOperationIDs)
	}
}

func TestInspectTaskWorkspaceCorruptBaselineIsTemporary(t *testing.T) {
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
	identity, err := TaskWorkspaceIdentity(workspace)
	if err != nil {
		t.Fatal(err)
	}
	facts := &storage.TaskResumeFacts{
		Task: &storage.ConversationTask{WorkspaceIdentity: identity},
		Checkpoint: &storage.TaskCheckpoint{
			OperationIDs: []string{"operation"}, BaselineDigest: strings.Repeat("0", 64), BaselineJSON: "{not-json",
		},
		Operations: []storage.TaskOperation{{ID: "operation", Status: storage.TaskOperationSucceeded, Evidence: string(evidence)}},
	}
	_, err = (&Engine{}).inspectTaskWorkspace(ctx, "", workspace, facts)
	if !errors.Is(err, errTaskWorkspaceInspection) {
		t.Fatalf("corrupt baseline error = %v", err)
	}
}

func TestInspectTaskFilePreservesFilesystemErrorChain(t *testing.T) {
	workspace := t.TempDir()
	root, err := os.OpenRoot(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	_, _, err = inspectTaskFile(context.Background(), root, "receipt\x00.txt", strings.Repeat("a", 64))
	if !errors.Is(err, errTaskScopeChanged) {
		t.Fatalf("filesystem error lost scope classification: %v", err)
	}
	var pathErr *os.PathError
	if !errors.As(err, &pathErr) {
		t.Fatalf("filesystem error chain was not preserved: %v", err)
	}
}
