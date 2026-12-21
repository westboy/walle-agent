package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"
	"walle-agent/internal/workitem"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
)

type autoTaskModel struct {
	mu     sync.Mutex
	turn   int
	script func(context.Context, int) (*schema.Message, error)
}

func (m *autoTaskModel) Generate(ctx context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.mu.Lock()
	m.turn++
	turn := m.turn
	m.mu.Unlock()
	return m.script(ctx, turn)
}

func (m *autoTaskModel) Stream(ctx context.Context, input []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	message, err := m.Generate(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{message}), nil
}

func (m *autoTaskModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

type autoTaskHarness struct {
	engine       *Engine
	usage        *storage.UsageRepo
	conversation *storage.Conversation
	tasks        *workitem.Manager
	taskRepo     *storage.ConversationTaskRepo
	runRepo      *storage.RunRepo
	bus          *eventbus.Bus
	preset       *Preset
	db           *storage.DB
	registry     *tools.Registry
}

func newAutoTaskHarness(t *testing.T, factory func() func(string, string) (model.ToolCallingChatModel, error)) *autoTaskHarness {
	t.Helper()
	return newAutoTaskHarnessWithProgress(t, factory, false)
}

func newAutoTaskHarnessWithProgress(t *testing.T, factory func() func(string, string) (model.ToolCallingChatModel, error), conversationProgress bool) *autoTaskHarness {
	t.Helper()
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "单 Run 任务", ModelID: MakeModelRef("p", "m"), WorkspaceMode: storage.WorkspaceUnbound}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	manager := workitem.NewManager(storage.NewWorkItemRepo(db, testTaskPolicy()), bus)
	registry := tools.NewRegistry()
	create, _ := builtin.NewTaskCreate(manager)
	list, _ := builtin.NewTaskList(manager)
	update, _ := builtin.NewTaskUpdate(manager)
	complete, _ := builtin.NewTaskComplete(manager)
	for name, implementation := range map[string]tool.InvokableTool{"TaskCreate": create, "TaskList": list, "TaskUpdate": update, "TaskComplete": complete} {
		if err := registry.Register(tools.Entry{Name: name, Tool: implementation, Risk: tools.RiskLow, Effect: tools.EffectNone}); err != nil {
			t.Fatal(err)
		}
	}
	danger, err := utils.InferTool("danger", "unknown effect test", func(context.Context, struct{}) (string, error) {
		return "", tools.ErrOperationOutcome
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "danger", Tool: danger, Risk: tools.RiskLow, Effect: tools.EffectReported, PostExecutionReview: tools.PostExecutionReviewRequired}); err != nil {
		t.Fatal(err)
	}
	queryProbe, err := utils.InferTool("query_probe", "successful effect test", func(ctx context.Context, _ struct{}) (string, error) {
		tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, tools.EffectEvidence{Summary: "查询成功"})
		return "main", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "query_probe", Tool: queryProbe, Risk: tools.RiskLow, Effect: tools.EffectReported}); err != nil {
		t.Fatal(err)
	}
	approvalProbe, err := utils.InferTool("approval_probe", "approval wait test", func(context.Context, struct{}) (string, error) {
		return "approved", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "approval_probe", Tool: approvalProbe, Risk: tools.RiskHigh, Effect: tools.EffectReported}); err != nil {
		t.Fatal(err)
	}
	h := &autoTaskHarness{
		conversation: conversation, tasks: manager, taskRepo: storage.NewConversationTaskRepo(db, testTaskPolicy()), runRepo: storage.NewRunRepo(db, testTaskPolicy()), bus: bus, usage: storage.NewUsageRepo(db),
		preset: &Preset{ID: "auto-task", Tools: []string{"TaskCreate", "TaskList", "TaskUpdate", "TaskComplete"}, PermissionMode: tools.PermAuto},
		db:     db, registry: registry,
	}
	h.engine = NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: h.runRepo,
		WorkTasks: manager, TaskRepo: h.taskRepo, ToolReg: registry, Approval: tools.NewApprovalManager(bus), ModelFactory: factory(),
		EnableConversationProgress: conversationProgress,
	})
	h.engine.presets[h.preset.ID] = h.preset
	return h
}

func autoTaskToolCall(id, name, arguments string) *schema.Message {
	return schema.AssistantMessage("", []schema.ToolCall{{ID: id, Type: "function", Function: schema.FunctionCall{Name: name, Arguments: arguments}}})
}

func waitAutoTaskResult(t *testing.T, done <-chan RunResult) RunResult {
	t.Helper()
	select {
	case result := <-done:
		return result
	case <-time.After(15 * time.Second):
		t.Fatal("task run did not finish")
		return RunResult{}
	}
}

func onlyAutoTask(t *testing.T, h *autoTaskHarness) *storage.ConversationTask {
	t.Helper()
	tasks, err := h.taskRepo.List(context.Background(), h.conversation.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %+v, err = %v", tasks, err)
	}
	return &tasks[0]
}

func TestDesktopRunnerContinuesUnfinishedTaskInSameRun(t *testing.T) {
	var h *autoTaskHarness
	var calls atomic.Int32
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			return &autoTaskModel{script: func(ctx context.Context, turn int) (*schema.Message, error) {
				calls.Add(1)
				switch turn {
				case 1:
					return autoTaskToolCall("create", "TaskCreate", `{"subject":"分段完成任务"}`), nil
				case 2:
					return schema.AssistantMessage("第一阶段已建立清单。", nil), nil
				case 3:
					view, err := h.taskRepo.GetView(ctx, h.conversation.ID, onlyAutoTask(t, h).ID)
					if err != nil {
						return nil, err
					}
					return autoTaskToolCall("finish-item", "TaskUpdate", fmt.Sprintf(`{"taskId":%q,"status":"completed"}`, view.Items[0].ID)), nil
				case 4:
					return autoTaskToolCall("complete", "TaskComplete", `{"summary":"分段任务完成","evidence":"唯一工作项已完成"}`), nil
				default:
					return schema.AssistantMessage("全部完成。", nil), nil
				}
			}}, nil
		}
	})
	runner := NewDesktopChatRunner(h.engine)
	_, assistant, done, err := runner.Run(t.Context(), h.conversation.ID, "完成任务", "p::m", h.preset.ID, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	runs, err := h.runRepo.ListByConversation(t.Context(), h.conversation.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != assistant.RunID || runs[0].ContinuationOfRunID != "" {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	task := onlyAutoTask(t, h)
	if task.State != storage.ConversationTaskCompleted || calls.Load() != 5 {
		t.Fatalf("task = %+v, calls = %d", task, calls.Load())
	}
}

func TestDesktopRunnerStopsWhenStageAnswerMakesNoProgress(t *testing.T) {
	var h *autoTaskHarness
	var calls atomic.Int32
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			return &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
				calls.Add(1)
				if turn == 1 {
					return autoTaskToolCall("create", "TaskCreate", `{"subject":"无进展停止"}`), nil
				}
				return schema.AssistantMessage("阶段答复。", nil), nil
			}}, nil
		}
	})
	runner := NewDesktopChatRunner(h.engine)
	_, assistant, done, err := runner.Run(t.Context(), h.conversation.ID, "完成任务", "p::m", h.preset.ID, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, done); result.Status != storage.StatusDone {
		t.Fatalf("result = %+v", result)
	}
	runs, err := h.runRepo.ListByConversation(t.Context(), h.conversation.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != assistant.RunID {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	if calls.Load() != 3 || onlyAutoTask(t, h).State == storage.ConversationTaskCompleted {
		t.Fatalf("calls = %d, task = %+v", calls.Load(), onlyAutoTask(t, h))
	}
}

func TestDesktopRunnerDoesNotRecountExistingChecklistOnManualContinue(t *testing.T) {
	var h *autoTaskHarness
	var calls atomic.Int32
	scriptModel := &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
		calls.Add(1)
		if turn == 1 {
			return autoTaskToolCall("create", "TaskCreate", `{"subject":"已有清单继续"}`), nil
		}
		return schema.AssistantMessage("阶段答复。", nil), nil
	}}
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) { return scriptModel, nil }
	})
	runner := NewDesktopChatRunner(h.engine)
	_, _, firstDone, err := runner.Run(t.Context(), h.conversation.ID, "开始任务", "p::m", h.preset.ID, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, firstDone); result.Status != storage.StatusDone {
		t.Fatalf("first result = %+v", result)
	}
	task := onlyAutoTask(t, h)
	continuation := &RunTaskContinuation{TaskID: task.ID, RequestID: "continue-existing-checklist", ExpectedRevision: task.Revision, Action: storage.TaskContinuationActionContinue}
	_, _, secondDone, err := runner.Run(t.Context(), h.conversation.ID, "继续", "p::m", h.preset.ID, RunOptions{TaskContinuation: continuation})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, secondDone); result.Status != storage.StatusDone {
		t.Fatalf("second result = %+v", result)
	}
	if calls.Load() != 4 {
		t.Fatalf("model calls = %d, want existing checklist to stop after one manual segment", calls.Load())
	}
	runs, err := h.runRepo.ListByConversation(t.Context(), h.conversation.ID)
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	if task = onlyAutoTask(t, h); task.State == storage.ConversationTaskCompleted {
		t.Fatalf("task completed without work: %+v", task)
	}
}

func TestManualContinueCreatesNewRunAndIgnoresLegacyBudget(t *testing.T) {
	var h *autoTaskHarness
	var calls atomic.Int32
	scriptModel := &autoTaskModel{script: func(ctx context.Context, turn int) (*schema.Message, error) {
		calls.Add(1)
		switch turn {
		case 1:
			return autoTaskToolCall("create", "TaskCreate", `{"subject":"手动继续"}`), nil
		case 2, 3:
			return schema.AssistantMessage("阶段答复。", nil), nil
		case 4:
			view, err := h.taskRepo.GetView(ctx, h.conversation.ID, onlyAutoTask(t, h).ID)
			if err != nil {
				return nil, err
			}
			return autoTaskToolCall("finish-item", "TaskUpdate", fmt.Sprintf(`{"taskId":%q,"status":"completed"}`, view.Items[0].ID)), nil
		case 5:
			return autoTaskToolCall("complete", "TaskComplete", `{"summary":"手动继续完成","evidence":"唯一工作项已完成"}`), nil
		default:
			return schema.AssistantMessage("全部完成。", nil), nil
		}
	}}
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) { return scriptModel, nil }
	})
	runner := NewDesktopChatRunner(h.engine)
	_, first, done, err := runner.Run(t.Context(), h.conversation.ID, "开始任务", "p::m", h.preset.ID, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, done); result.Status != storage.StatusDone {
		t.Fatalf("first result = %+v", result)
	}
	task := onlyAutoTask(t, h)
	continuation := &RunTaskContinuation{TaskID: task.ID, RequestID: "manual-continue", ExpectedRevision: task.Revision, Action: storage.TaskContinuationActionContinue}
	_, second, secondDone, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "继续", "p::m", h.preset, RunOptions{
		TaskContinuation: continuation, segmentController: h.engine.newDesktopSegmentController(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, secondDone); result.Status != storage.StatusDone {
		t.Fatalf("second result = %+v", result)
	}
	runs, err := h.runRepo.ListByConversation(t.Context(), h.conversation.ID)
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	var firstRun, secondRun *storage.Run
	for i := range runs {
		switch runs[i].ID {
		case first.RunID:
			firstRun = &runs[i]
		case second.RunID:
			secondRun = &runs[i]
		}
	}
	if firstRun == nil || secondRun == nil || secondRun.ContinuationOfRunID != firstRun.ID || secondRun.ID == firstRun.ID {
		t.Fatalf("manual continuation lineage = %+v / %+v", firstRun, secondRun)
	}
	if task = onlyAutoTask(t, h); task.State != storage.ConversationTaskCompleted || calls.Load() != 6 {
		view, viewErr := h.taskRepo.GetView(t.Context(), h.conversation.ID, task.ID)
		t.Fatalf("task = %+v, calls = %d, view = %+v, viewErr = %v", task, calls.Load(), view, viewErr)
	}
}

func TestSegmentRetryClassificationExcludesRateLimitAndPermanentFailures(t *testing.T) {
	for _, err := range []error{errors.New("HTTP 429 Too Many Requests"), errors.New("HTTP 401 Unauthorized"), errors.New("HTTP 402 Payment Required")} {
		if retryableSegmentFailure(err) {
			t.Fatalf("must not re-enter segment for %v", err)
		}
	}
	for _, err := range []error{errors.New("HTTP 503 Service Unavailable"), errors.New("connection reset by peer"), errors.New("request timeout")} {
		if !retryableSegmentFailure(err) {
			t.Fatalf("transient failure should allow safe re-entry: %v", err)
		}
	}
}

func TestSameKeyShellSuccessAutomaticallySettlesKnownFailure(t *testing.T) {
	var h *autoTaskHarness
	var shellCalls atomic.Int32
	exitCode := 1
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			return &autoTaskModel{script: func(ctx context.Context, turn int) (*schema.Message, error) {
				switch turn {
				case 1:
					return autoTaskToolCall("create", "TaskCreate", `{"subject":"验证命令失败后完成"}`), nil
				case 2:
					rc, ok := tools.RunContextFrom(ctx)
					if !ok {
						return nil, errors.New("missing run context")
					}
					items, err := h.tasks.List(ctx, rc.RunID)
					if err != nil || len(items) != 1 {
						return nil, fmt.Errorf("missing work item: %v", err)
					}
					return autoTaskToolCall("start", "TaskUpdate", fmt.Sprintf(`{"taskId":%q,"status":"in_progress"}`, items[0].ID)), nil
				case 3, 4:
					return autoTaskToolCall(fmt.Sprintf("shell-%d", turn), "shell_exec", `{"command":"check"}`), nil
				case 5:
					rc, ok := tools.RunContextFrom(ctx)
					if !ok {
						return nil, errors.New("missing run context")
					}
					items, err := h.tasks.List(ctx, rc.RunID)
					if err != nil || len(items) != 1 {
						return nil, fmt.Errorf("missing work item: %v", err)
					}
					return autoTaskToolCall("finish-item", "TaskUpdate", fmt.Sprintf(`{"taskId":%q,"status":"completed"}`, items[0].ID)), nil
				case 6:
					rc, ok := tools.RunContextFrom(ctx)
					if !ok {
						return nil, errors.New("missing run context")
					}
					task, err := h.taskRepo.GetByRun(ctx, rc.ConversationID, rc.RunID)
					if err != nil {
						return nil, err
					}
					view, err := h.taskRepo.GetView(ctx, rc.ConversationID, task.ID)
					if err != nil {
						return nil, err
					}
					var failedShellID string
					for _, operation := range view.Operations {
						if operation.ToolName == "shell_exec" && operation.Status == storage.TaskOperationFailed {
							failedShellID = operation.ID
							break
						}
					}
					if failedShellID == "" {
						return nil, errors.New("missing failed shell receipt")
					}
					return autoTaskToolCall("complete", "TaskComplete", fmt.Sprintf(`{"summary":"命令已修正并通过","evidence":"同键命令第二次成功","supersededOperationIds":[%q]}`, failedShellID)), nil
				default:
					return schema.AssistantMessage("已完成", nil), nil
				}
			}}, nil
		}
	})
	workspace := t.TempDir()
	if _, err := h.db.SQL.Exec(`UPDATE conversations SET workspace_mode=?,workspace_path=? WHERE id=?`,
		storage.WorkspaceBound, workspace, h.conversation.ID); err != nil {
		t.Fatal(err)
	}
	h.conversation.WorkspaceMode, h.conversation.WorkspacePath = storage.WorkspaceBound, workspace
	shell, err := utils.InferTool("shell_exec", "shell settlement fixture", func(ctx context.Context, _ struct{}) (string, error) {
		if shellCalls.Add(1) == 1 {
			tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "命令非零退出", ExitCode: &exitCode})
			return "exit 1", nil
		}
		tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, tools.EffectEvidence{Summary: "命令成功"})
		return "ok", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.registry.Register(tools.Entry{Name: "shell_exec", Identity: "builtin:shell_exec", Tool: shell, Risk: tools.RiskLow, Effect: tools.EffectReported}); err != nil {
		t.Fatal(err)
	}
	h.preset.Tools = append(h.preset.Tools, "shell_exec")
	_, assistant, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "执行命令并完成任务", "p::m", h.preset, RunOptions{Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, done); result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	task := onlyAutoTask(t, h)
	if task.State != storage.ConversationTaskCompleted || shellCalls.Load() != 2 {
		t.Fatalf("task = %+v, shell calls = %d", task, shellCalls.Load())
	}
	view, err := h.taskRepo.GetView(t.Context(), h.conversation.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	var failed, succeeded int
	for _, operation := range view.Operations {
		if operation.ToolName != "shell_exec" {
			continue
		}
		switch operation.Status {
		case storage.TaskOperationFailed:
			failed++
			if !operation.Superseded || operation.SupersessionReasonCode != "same_key_success" {
				t.Fatalf("known shell failure was not auto-settled: %+v", operation)
			}
		case storage.TaskOperationSucceeded:
			succeeded++
		}
	}
	if failed != 1 || succeeded != 1 || assistant.RunID == "" {
		t.Fatalf("shell receipts = failed:%d succeeded:%d", failed, succeeded)
	}
}
