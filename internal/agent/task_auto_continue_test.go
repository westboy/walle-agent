package agent

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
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
	conversation *storage.Conversation
	taskRepo     *storage.ConversationTaskRepo
	runRepo      *storage.RunRepo
	bus          *eventbus.Bus
	preset       *Preset
}

func newAutoTaskHarness(t *testing.T, factory func() func(string, string) (model.ToolCallingChatModel, error)) *autoTaskHarness {
	t.Helper()
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "自动续作", ModelID: MakeModelRef("p", "m"), WorkspaceMode: storage.WorkspaceUnbound}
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
	if err := registry.Register(tools.Entry{Name: "danger", Tool: danger, Risk: tools.RiskLow, Effect: tools.EffectReported}); err != nil {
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
		conversation: conversation, taskRepo: storage.NewConversationTaskRepo(db, testTaskPolicy()), runRepo: storage.NewRunRepo(db, testTaskPolicy()), bus: bus,
		preset: &Preset{ID: "auto-task", Tools: []string{"TaskCreate", "TaskList", "TaskUpdate", "TaskComplete"}, PermissionMode: tools.PermAuto, MaxIterations: 3},
	}
	h.engine = NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: h.runRepo,
		WorkTasks: manager, TaskRepo: h.taskRepo, ToolReg: registry, Approval: tools.NewApprovalManager(bus), ModelFactory: factory(),
	})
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

func TestTaskAutoContinueCompletesUnfinishedTask(t *testing.T) {
	var h *autoTaskHarness
	var factories atomic.Int32
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			if factories.Add(1) == 1 {
				return &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
					switch turn {
					case 1:
						return autoTaskToolCall("create", "TaskCreate", `{"subject":"整理试题"}`), nil
					case 2:
						return schema.AssistantMessage("正在整理现有试题。", nil), nil
					default:
						return autoTaskToolCall("list", "TaskList", `{}`), nil
					}
				}}, nil
			}
			tasks, err := h.taskRepo.List(context.Background(), h.conversation.ID)
			if err != nil {
				return nil, err
			}
			if len(tasks) != 1 {
				return nil, errors.New("automatic continuation lost its task")
			}
			view, err := h.taskRepo.GetView(context.Background(), h.conversation.ID, tasks[0].ID)
			if err != nil {
				return nil, err
			}
			if len(view.Items) != 1 {
				return nil, errors.New("automatic continuation lost its work item")
			}
			itemID := view.Items[0].ID
			return &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
				switch turn {
				case 1:
					return autoTaskToolCall("update", "TaskUpdate", `{"taskId":"`+itemID+`","status":"completed"}`), nil
				case 2:
					return autoTaskToolCall("complete", "TaskComplete", `{"summary":"试题整理完成","evidence":"工作项已全部完成"}`), nil
				default:
					return schema.AssistantMessage("整理完成。", nil), nil
				}
			}}, nil
		}
	})
	_, assistant, done, err := h.engine.RunWithPresetAndOptions(context.Background(), h.conversation.ID, "整理试题", MakeModelRef("p", "m"), h.preset, RunOptions{TaskAutoContinue: true})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("final result = %+v", result)
	}
	runs, err := h.runRepo.ListByConversation(context.Background(), h.conversation.ID)
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	first, second := runs[1], runs[0]
	if first.ID != assistant.RunID || first.Status != storage.RunDone || second.ContinuationOfRunID != first.ID {
		t.Fatalf("automatic continuation chain = %+v, %+v", first, second)
	}
	if task := onlyAutoTask(t, h); task.State != storage.ConversationTaskCompleted {
		t.Fatalf("task = %+v", task)
	}
}

func TestTaskAutoContinueStopsAtBudget(t *testing.T) {
	var factories atomic.Int32
	h := newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			call := factories.Add(1)
			return &autoTaskModel{script: func(context.Context, int) (*schema.Message, error) {
				if call == 1 {
					return autoTaskToolCall("create", "TaskCreate", `{"subject":"有预算边界的工作"}`), nil
				}
				return autoTaskToolCall("list", "TaskList", `{}`), nil
			}}, nil
		}
	})
	h.preset.MaxIterations = 1
	_, _, done, err := h.engine.RunWithPresetAndOptions(context.Background(), h.conversation.ID, "持续整理", MakeModelRef("p", "m"), h.preset, RunOptions{TaskAutoContinue: true})
	if err != nil {
		t.Fatal(err)
	}
	waitAutoTaskResult(t, done)
	task := onlyAutoTask(t, h)
	if task.State != storage.ConversationTaskEnded || task.StopReason != storage.RunStopBudgetExhausted {
		t.Fatalf("task after budget = %+v", task)
	}
	runs, err := h.runRepo.ListByConversation(context.Background(), h.conversation.ID)
	if err != nil || len(runs) != storage.DefaultTaskMaxTurns || factories.Load() != int32(storage.DefaultTaskMaxTurns) {
		t.Fatalf("budget runs = %d, factories = %d, err = %v", len(runs), factories.Load(), err)
	}
}

func TestTaskAutoContinueDoesNotResumeAfterUserStop(t *testing.T) {
	started := make(chan struct{})
	var once sync.Once
	var factories atomic.Int32
	h := newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			factories.Add(1)
			return &autoTaskModel{script: func(ctx context.Context, turn int) (*schema.Message, error) {
				if turn == 1 {
					return autoTaskToolCall("create", "TaskCreate", `{"subject":"用户可停止的工作"}`), nil
				}
				once.Do(func() { close(started) })
				<-ctx.Done()
				return nil, ctx.Err()
			}}, nil
		}
	})
	_, assistant, done, err := h.engine.RunWithPresetAndOptions(context.Background(), h.conversation.ID, "开始整理", MakeModelRef("p", "m"), h.preset, RunOptions{TaskAutoContinue: true})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("model did not reach the cancellable step")
	}
	h.engine.Cancel(assistant.RunID)
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusCancelled {
		t.Fatalf("result = %+v", result)
	}
	if task := onlyAutoTask(t, h); task.State != storage.ConversationTaskReady || task.StopReason != storage.RunStopUserCancelled {
		t.Fatalf("task after stop = %+v", task)
	}
	runs, err := h.runRepo.ListByConversation(context.Background(), h.conversation.ID)
	if err != nil || len(runs) != 1 || factories.Load() != 1 {
		t.Fatalf("runs after stop = %+v, factories = %d, err = %v", runs, factories.Load(), err)
	}
}

func TestTaskAutoContinueRetriesTemporaryProviderFailure(t *testing.T) {
	var h *autoTaskHarness
	var factories atomic.Int32
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			if factories.Add(1) == 1 {
				return nil, errors.New("HTTP 503 Service Unavailable")
			}
			tasks, err := h.taskRepo.List(context.Background(), h.conversation.ID)
			if err != nil {
				return nil, err
			}
			if len(tasks) != 1 {
				return nil, errors.New("temporary failure retry lost its task")
			}
			return &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
				switch turn {
				case 1:
					return autoTaskToolCall("create", "TaskCreate", `{"subject":"临时故障后的工作"}`), nil
				case 2:
					tasks, err := h.taskRepo.List(context.Background(), h.conversation.ID)
					if err != nil {
						return nil, err
					}
					if len(tasks) != 1 {
						return nil, errors.New("temporary failure retry lost its task")
					}
					view, err := h.taskRepo.GetView(context.Background(), h.conversation.ID, tasks[0].ID)
					if err != nil {
						return nil, err
					}
					if len(view.Items) != 1 {
						return nil, errors.New("temporary failure retry lost its work item")
					}
					return autoTaskToolCall("update", "TaskUpdate", `{"taskId":"`+view.Items[0].ID+`","status":"completed"}`), nil
				case 3:
					return autoTaskToolCall("complete", "TaskComplete", `{"summary":"临时故障后已完成","evidence":"工作项已完成"}`), nil
				default:
					return schema.AssistantMessage("已完成。", nil), nil
				}
			}}, nil
		}
	})
	// The retry needs one extra model turn to return final text after TaskComplete.
	h.preset.MaxIterations = 4
	_, _, done, err := h.engine.RunWithPresetAndOptions(context.Background(), h.conversation.ID, "执行任务", MakeModelRef("p", "m"), h.preset, RunOptions{TaskAutoContinue: true})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusDone {
		t.Fatalf("result = %+v", result)
	}
	runs, err := h.runRepo.ListByConversation(context.Background(), h.conversation.ID)
	if err != nil || len(runs) != 2 || factories.Load() != 2 {
		t.Fatalf("temporary failure runs = %+v, factories = %d, err = %v", runs, factories.Load(), err)
	}
	if runs[1].FailureCode != string(storage.RunFailureProviderServer) || runs[0].ContinuationOfRunID != runs[1].ID {
		t.Fatalf("temporary failure chain = %+v, %+v", runs[1], runs[0])
	}
	if task := onlyAutoTask(t, h); task.State != storage.ConversationTaskCompleted {
		t.Fatalf("task = %+v", task)
	}
}

func TestTaskAutoContinueStopsOnConfigurationFailure(t *testing.T) {
	var factories atomic.Int32
	h := newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			factories.Add(1)
			return nil, errors.New("HTTP 401 Unauthorized")
		}
	})
	_, _, done, err := h.engine.RunWithPresetAndOptions(context.Background(), h.conversation.ID, "执行任务", MakeModelRef("p", "m"), h.preset, RunOptions{TaskAutoContinue: true})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.FailureCode != storage.RunFailureProviderAuth {
		t.Fatalf("result = %+v", result)
	}
	if task := onlyAutoTask(t, h); task.State != storage.ConversationTaskReady {
		t.Fatalf("task after configuration failure = %+v", task)
	}
	runs, err := h.runRepo.ListByConversation(context.Background(), h.conversation.ID)
	if err != nil || len(runs) != 1 || factories.Load() != 1 {
		t.Fatalf("configuration failure dispatched another Run: %+v, factories = %d, err = %v", runs, factories.Load(), err)
	}
}

func TestTaskAutoContinueStopsOnUnknownEffect(t *testing.T) {
	var factories atomic.Int32
	h := newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			factories.Add(1)
			return &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
				if turn == 1 {
					return autoTaskToolCall("danger", "danger", `{}`), nil
				}
				return schema.AssistantMessage("不应继续执行。", nil), nil
			}}, nil
		}
	})
	h.preset.Tools = append(h.preset.Tools, "danger")
	_, _, done, err := h.engine.RunWithPresetAndOptions(context.Background(), h.conversation.ID, "执行有副作用的操作", MakeModelRef("p", "m"), h.preset, RunOptions{TaskAutoContinue: true})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.StopReason != storage.RunStopUnknownEffect {
		t.Fatalf("result = %+v", result)
	}
	if task := onlyAutoTask(t, h); task.State != storage.ConversationTaskNeedsReview || task.StopReason != storage.RunStopUnknownEffect {
		t.Fatalf("task after unknown effect = %+v", task)
	}
	runs, err := h.runRepo.ListByConversation(context.Background(), h.conversation.ID)
	if err != nil || len(runs) != 1 || factories.Load() != 1 {
		t.Fatalf("unknown effect dispatched another Run: %+v, factories = %d, err = %v", runs, factories.Load(), err)
	}
}

func TestTaskAutoContinueWaitsForApproval(t *testing.T) {
	var factories atomic.Int32
	h := newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			factories.Add(1)
			return &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
				switch turn {
				case 1:
					return autoTaskToolCall("create", "TaskCreate", `{"subject":"需要批准的工作"}`), nil
				case 2:
					return autoTaskToolCall("approval", "approval_probe", `{}`), nil
				default:
					return schema.AssistantMessage("已处理。", nil), nil
				}
			}}, nil
		}
	})
	h.preset.Tools = append(h.preset.Tools, "approval_probe")
	h.preset.PermissionMode = tools.PermStrict
	changes, unsubscribe := h.bus.Subscribe("chat:event")
	defer unsubscribe()
	_, assistant, done, err := h.engine.RunWithPresetAndOptions(context.Background(), h.conversation.ID, "执行需要批准的操作", MakeModelRef("p", "m"), h.preset, RunOptions{TaskAutoContinue: true})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case value := <-changes:
			event := value.(events.StreamEvent)
			if event.Type != events.EventInterrupt || event.RunID != assistant.RunID {
				continue
			}
			if task := onlyAutoTask(t, h); task.State != storage.ConversationTaskWaitingApproval {
				t.Fatalf("approval task = %+v", task)
			}
			runs, err := h.runRepo.ListByConversation(context.Background(), h.conversation.ID)
			if err != nil || len(runs) != 1 || factories.Load() != 1 {
				t.Fatalf("approval started another Run: %+v, factories = %d, err = %v", runs, factories.Load(), err)
			}
			h.engine.Cancel(assistant.RunID)
			waitAutoTaskResult(t, done)
			return
		case <-deadline:
			t.Fatal("approval request did not arrive")
		}
	}
}
