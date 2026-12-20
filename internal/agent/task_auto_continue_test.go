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
