package agent

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strconv"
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
	"walle-agent/internal/workspace"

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
		conversation: conversation, taskRepo: storage.NewConversationTaskRepo(db, testTaskPolicy()), runRepo: storage.NewRunRepo(db, testTaskPolicy()), bus: bus, usage: storage.NewUsageRepo(db),
		preset: &Preset{ID: "auto-task", Tools: []string{"TaskCreate", "TaskList", "TaskUpdate", "TaskComplete"}, PermissionMode: tools.PermAuto, MaxIterations: 3},
		db:     db, registry: registry,
	}
	h.engine = NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: h.runRepo,
		WorkTasks: manager, TaskRepo: h.taskRepo, ToolReg: registry, Approval: tools.NewApprovalManager(bus), ModelFactory: factory(),
		EnableConversationProgress: conversationProgress,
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

func TestEmptyOperationTaskEndsWithoutContinueDecision(t *testing.T) {
	var factories atomic.Int32
	h := newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			factories.Add(1)
			return &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
				if turn == 1 {
					return autoTaskToolCall("query", "query_probe", `{}`), nil
				}
				return schema.AssistantMessage("当前分支是 main。", nil), nil
			}}, nil
		}
	})
	h.preset.Tools = append(h.preset.Tools, "query_probe")
	_, assistant, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "你在哪个分支下呢？", "p::m", h.preset, RunOptions{TaskAutoContinue: true})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	task := onlyAutoTask(t, h)
	if task.State != storage.ConversationTaskEnded || task.LatestRunID != assistant.RunID {
		t.Fatalf("empty operation task = %+v", task)
	}
	view, err := h.taskRepo.GetView(t.Context(), h.conversation.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	run, err := h.runRepo.Get(t.Context(), assistant.RunID)
	if err != nil {
		t.Fatal(err)
	}
	projection := workitem.ProjectRecovery(view.Task, view.Items, view.Operations, run)
	if len(view.Items) != 0 || len(view.Operations) != 1 || view.Operations[0].Status != storage.TaskOperationSucceeded ||
		projection.Kind != workitem.RecoveryNone || projection.PrimaryAction != workitem.TaskActionViewRun {
		t.Fatalf("empty task view = %+v, projection = %+v", view, projection)
	}
	runs, err := h.runRepo.ListByConversation(t.Context(), h.conversation.ID)
	if err != nil || len(runs) != 1 || factories.Load() != 1 {
		t.Fatalf("empty task dispatched another run: runs=%+v factories=%d err=%v", runs, factories.Load(), err)
	}
}

func TestTaskAutoContinueCompletesUnfinishedTaskAfterHighUsage(t *testing.T) {
	var h *autoTaskHarness
	var factories atomic.Int32
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			if factories.Add(1) == 1 {
				return &autoTaskModel{script: func(ctx context.Context, turn int) (*schema.Message, error) {
					switch turn {
					case 1:
						return autoTaskToolCall("create", "TaskCreate", `{"subject":"整理试题"}`), nil
					case 2:
						// 已有用量超过原来的两档额度，普通任务仍应续作。
						run, ok := tools.RunContextFrom(ctx)
						if !ok {
							return nil, errors.New("missing run context")
						}
						if err := h.usage.Create(ctx, &storage.UsageRecord{
							RunID: run.RunID, ProviderID: "p", Model: "m", InputTokens: 2_100_000, OutputTokens: 500,
						}); err != nil {
							return nil, err
						}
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
	history, err := h.engine.msgRepo.ListByConversationWithProgress(t.Context(), h.conversation.ID)
	if err != nil || len(history) != 4 || history[0].AutoContinuation || !history[2].AutoContinuation || history[3].AutoContinuation {
		t.Fatalf("automatic instruction not distinguished from user input: %+v, %v", history, err)
	}
	in, out, err := h.usage.SumByRunIDs(t.Context(), []string{first.ID})
	if err != nil || in != 2_100_000 || out != 500 {
		t.Fatalf("metering lost after continuation: %d/%d, %v", in, out, err)
	}
	if first.ID != assistant.RunID || first.Status != storage.RunDone || second.ContinuationOfRunID != first.ID {
		t.Fatalf("automatic continuation chain = %+v, %+v", first, second)
	}
	if task := onlyAutoTask(t, h); task.State != storage.ConversationTaskCompleted {
		t.Fatalf("task = %+v", task)
	}
}

func TestTaskAutoContinueStopsAtEinoLimitAfterTransientFailure(t *testing.T) {
	var factories atomic.Int32
	h := newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			if factories.Add(1) == 1 {
				return nil, errors.New("HTTP 503 Service Unavailable")
			}
			return &autoTaskModel{script: func(context.Context, int) (*schema.Message, error) {
				return autoTaskToolCall("list", "TaskList", `{}`), nil
			}}, nil
		}
	})
	h.preset.MaxIterations = 1
	changes, unsubscribe := h.bus.Subscribe("chat:event")
	defer unsubscribe()
	_, first, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "检查工作项", "p::m", h.preset, RunOptions{TaskAutoContinue: true})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	task := onlyAutoTask(t, h)
	if factories.Load() != 2 || result.StopReason != storage.RunStopIterationLimit || task.State != storage.ConversationTaskReady || task.LatestRunID == first.RunID {
		t.Fatalf("factories = %d, result = %+v, task = %+v", factories.Load(), result, task)
	}
	unsubscribe()
	for value := range changes {
		event := value.(events.StreamEvent)
		if event.Type == events.EventError && event.RunID == task.LatestRunID {
			payload := event.Payload.(events.ErrorPayload)
			if payload.Retryable || payload.FailureCode != string(storage.RunFailureIterationLimit) {
				t.Fatalf("iteration stop must not advertise a retry: %+v", payload)
			}
			return
		}
	}
	t.Fatal("no terminal event for the second run")
}

func TestTaskAutoContinueStopsWhenChecklistIsDoneWithoutReceipt(t *testing.T) {
	t.Run("missing", func(t *testing.T) { checkTaskFinalization(t, false, false) })
	t.Run("rejected", func(t *testing.T) { checkTaskFinalization(t, true, false) })
	t.Run("explicit replacement", func(t *testing.T) { checkTaskFinalization(t, true, true) })
}

func checkTaskFinalization(t *testing.T, failedCommand, resolved bool) {
	t.Helper()
	var h *autoTaskHarness
	var factories atomic.Int32
	var failedID string
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			attempt := factories.Add(1)
			return &autoTaskModel{script: func(ctx context.Context, turn int) (*schema.Message, error) {
				if attempt == 1 {
					switch turn {
					case 1:
						return autoTaskToolCall("create", "TaskCreate", `{"subject":"生成 README.v2.md"}`), nil
					case 2:
						run, _ := tools.RunContextFrom(ctx)
						if failedCommand {
							for _, status := range []storage.TaskOperationStatus{storage.TaskOperationFailed, storage.TaskOperationSucceeded} {
								op, err := h.engine.workTasks.BeginOperation(ctx, storage.TaskOperationInput{
									ConversationID: run.ConversationID, RunID: run.RunID, OperationKey: string(status),
									ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec",
								})
								if err != nil {
									return nil, err
								}
								if status == storage.TaskOperationFailed {
									failedID = op.ID
								}
								err = h.engine.workTasks.FinishOperation(ctx, storage.FinishTaskOperationInput{
									ConversationID: run.ConversationID, RunID: run.RunID, OperationID: op.ID, AttemptID: op.AttemptID, Status: status, Evidence: string(status),
								})
								if err != nil {
									return nil, err
								}
							}
						}
						items, err := h.engine.workTasks.List(ctx, run.RunID)
						if err != nil || len(items) != 1 {
							return nil, errors.New("missing checklist")
						}
						return autoTaskToolCall("update", "TaskUpdate", `{"taskId":"`+items[0].ID+`","status":"completed"}`), nil
					case 3:
						if failedCommand {
							return autoTaskToolCall("finish", "TaskComplete", `{"summary":"文件已生成"}`), nil
						}
					case 4:
						if resolved {
							return autoTaskToolCall("resolve", "TaskComplete", `{"summary":"文件已生成","evidence":"改用本地检查确认链接有效","supersededOperationIds":["`+failedID+`"]}`), nil
						}
					}
				}
				return schema.AssistantMessage("文件已生成，工作项已完成。", nil), nil
			}}, nil
		}
	})
	h.preset.MaxIterations = 5
	_, first, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "生成文档", "p::m", h.preset, RunOptions{TaskAutoContinue: true})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	task := onlyAutoTask(t, h)
	want := storage.ConversationTaskReady
	if resolved {
		want = storage.ConversationTaskCompleted
	}
	if result.Status != storage.StatusDone || factories.Load() != 1 || task.State != want || task.LatestRunID != first.RunID {
		t.Fatalf("runs=%d state=%s result=%+v", factories.Load(), task.State, result)
	}
}

func TestTaskAutoContinueStopsAtBudget(t *testing.T) {
	var factories atomic.Int32
	h := newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			factories.Add(1)
			return &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
				if turn == 1 {
					return autoTaskToolCall("create", "TaskCreate", `{"subject":"有预算边界的工作"}`), nil
				}
				return schema.AssistantMessage("仍有待完成的工作。", nil), nil
			}}, nil
		}
	})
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

func TestShellTimeoutReturnsToModelWithoutTaskReview(t *testing.T) {
	workspace := t.TempDir()
	h := newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			return &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
				if turn == 1 {
					command := "sleep 2"
					if runtime.GOOS == "windows" {
						command = "ping -n 3 127.0.0.1"
					}
					return autoTaskToolCall("shell-timeout", "shell_exec", `{"command":`+strconv.Quote(command)+`,"timeout":1}`), nil
				}
				return schema.AssistantMessage("模型已处理命令超时。", nil), nil
			}}, nil
		}
	})
	shell, err := builtin.NewShellExec(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.engine.toolReg.Register(tools.Entry{Name: "shell_exec", Tool: shell, Risk: tools.RiskLow, Effect: tools.EffectReported}); err != nil {
		t.Fatal(err)
	}
	h.preset.Tools = append(h.preset.Tools, "shell_exec")
	h.preset.MaxIterations = 4
	conversation := &storage.Conversation{Title: "Shell 超时", ModelID: MakeModelRef("p", "m"), WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound}
	if err := h.engine.convRepo.Create(t.Context(), conversation); err != nil {
		t.Fatal(err)
	}
	_, assistant, done, err := h.engine.RunWithPresetAndOptions(t.Context(), conversation.ID, "运行超时命令", "p::m", h.preset, RunOptions{TaskAutoContinue: true, Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusDone || result.StopReason == storage.RunStopUnknownEffect {
		t.Fatalf("timeout result = %+v", result)
	}
	task, err := h.taskRepo.GetByRun(t.Context(), conversation.ID, assistant.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if task.State == storage.ConversationTaskNeedsReview {
		t.Fatalf("ordinary timeout entered review: %+v", task)
	}
	view, err := h.taskRepo.GetView(t.Context(), conversation.ID, task.ID)
	if err != nil || len(view.Operations) != 1 {
		t.Fatalf("timeout operations = %+v, %v", view, err)
	}
	if view.Operations[0].Status != storage.TaskOperationUnknown || view.Operations[0].ReviewRequired {
		t.Fatalf("timeout audit = %+v", view.Operations[0])
	}
}

func TestTaskAutoContinueStopsWhenWorkspaceToolUnavailable(t *testing.T) {
	var factories atomic.Int32
	m := &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
		switch turn {
		case 1:
			return autoTaskToolCall("create", "TaskCreate", `{"subject":"执行本地命令"}`), nil
		case 2:
			return autoTaskToolCall("shell", "shell_exec", `{}`), nil
		default:
			return schema.AssistantMessage("需要先绑定工作区才能执行本地命令。", nil), nil
		}
	}}
	h := newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			factories.Add(1)
			return m, nil
		}
	})
	h.engine.resolver = workspace.NewResolver(h.engine.convRepo, "")
	h.engine.conversationProgress = true
	shell, err := utils.InferTool("shell_exec", "workspace availability test", func(context.Context, struct{}) (string, error) {
		return "", errors.New("unavailable shell tool was invoked")
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.engine.toolReg.Register(tools.Entry{Name: "shell_exec", Tool: shell, Risk: tools.RiskHigh, Effect: tools.EffectReported}); err != nil {
		t.Fatal(err)
	}
	h.preset.Tools = append(h.preset.Tools, "shell_exec")

	_, assistant, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "执行本地命令", "p::m", h.preset, RunOptions{TaskAutoContinue: true})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Err != nil || result.Status != storage.StatusDone || result.StopReason != storage.RunStopWorkspaceUnbound {
		t.Fatalf("result = %+v", result)
	}
	if factories.Load() != 1 || m.turn != 3 {
		t.Fatalf("factories=%d turns=%d", factories.Load(), m.turn)
	}
	runs, err := h.runRepo.ListByConversation(t.Context(), h.conversation.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != assistant.RunID {
		t.Fatalf("runs=%+v err=%v", runs, err)
	}
	run, err := h.runRepo.Get(t.Context(), assistant.RunID)
	if err != nil || run.StopReason != storage.RunStopWorkspaceUnbound {
		t.Fatalf("run=%+v err=%v", run, err)
	}
	task := onlyAutoTask(t, h)
	if task.State != storage.ConversationTaskReady || task.StopReason != storage.RunStopWorkspaceUnbound {
		t.Fatalf("task = %+v", task)
	}
	view, err := h.taskRepo.GetView(t.Context(), h.conversation.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	projection := workitem.ProjectRecovery(view.Task, view.Items, view.Operations, run)
	wantActions := []workitem.TaskAction{workitem.TaskActionBindWorkspace, workitem.TaskActionSupplement, workitem.TaskActionViewRun, workitem.TaskActionEnd}
	if projection.Kind != workitem.RecoveryBindWorkspace || projection.PrimaryAction != workitem.TaskActionBindWorkspace || !slices.Equal(projection.AllowedActions, wantActions) {
		t.Fatalf("projection = %+v", projection)
	}
	progress, err := h.engine.msgRepo.GetMessageProgress(t.Context(), h.conversation.ID, assistant.RunID, assistant.ID)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, part := range progress.Parts {
		for _, call := range part.Calls {
			if call.UpstreamID == "shell" {
				found = true
				if call.State != storage.ProgressCallNotExecuted || call.Reason != storage.ProgressReasonUnavailable || call.Started {
					t.Fatalf("shell call = %+v", call)
				}
			}
		}
	}
	if !found {
		t.Fatal("shell call missing from progress")
	}
}

func TestTaskAutoContinueDoesNotRetryCompletedTaskAfterFinalModelFailure(t *testing.T) {
	var h *autoTaskHarness
	var factories atomic.Int32
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			attempt := factories.Add(1)
			return &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
				if attempt > 1 {
					return schema.AssistantMessage("已完成。", nil), nil
				}
				switch turn {
				case 1:
					return autoTaskToolCall("create", "TaskCreate", `{"subject":"完成后不再重试"}`), nil
				case 2:
					task := onlyAutoTask(t, h)
					view, err := h.taskRepo.GetView(context.Background(), h.conversation.ID, task.ID)
					if err != nil || len(view.Items) != 1 {
						t.Fatalf("items=%+v err=%v", view.Items, err)
					}
					return autoTaskToolCall("update", "TaskUpdate", `{"taskId":"`+view.Items[0].ID+`","status":"completed"}`), nil
				case 3:
					return autoTaskToolCall("complete", "TaskComplete", `{"summary":"工作已完成","evidence":"唯一工作项已完成"}`), nil
				default:
					return nil, errors.New("HTTP 503 Service Unavailable")
				}
			}}, nil
		}
	})
	h.preset.MaxIterations = 5
	_, assistant, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "完成工作", "p::m", h.preset, RunOptions{TaskAutoContinue: true})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusError || result.FailureCode != storage.RunFailureProviderServer {
		t.Fatalf("result = %+v", result)
	}
	if factories.Load() != 1 {
		t.Fatalf("completed task dispatched another model: %d", factories.Load())
	}
	runs, err := h.runRepo.ListByConversation(t.Context(), h.conversation.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != assistant.RunID {
		t.Fatalf("runs=%+v err=%v", runs, err)
	}
	task := onlyAutoTask(t, h)
	if task.State != storage.ConversationTaskCompleted || task.ActiveRunID != "" {
		t.Fatalf("task after final model failure = %+v", task)
	}
	view, err := h.taskRepo.GetView(t.Context(), h.conversation.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	run, err := h.runRepo.Get(t.Context(), assistant.RunID)
	if err != nil {
		t.Fatal(err)
	}
	projection := workitem.ProjectRecovery(view.Task, view.Items, view.Operations, run)
	if projection.Kind != workitem.RecoveryNone || projection.PrimaryAction != workitem.TaskActionViewRun {
		t.Fatalf("completed task recovery = %+v", projection)
	}
}
func TestTaskAutoContinueDoesNotRetryCompletedTaskAfterFinalToolFailure(t *testing.T) {
	var h *autoTaskHarness
	var factories atomic.Int32
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			attempt := factories.Add(1)
			return &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
				if attempt > 1 {
					return schema.AssistantMessage("已完成。", nil), nil
				}
				switch turn {
				case 1:
					return autoTaskToolCall("create", "TaskCreate", `{"subject":"完成后不再重试"}`), nil
				case 2:
					task := onlyAutoTask(t, h)
					view, err := h.taskRepo.GetView(context.Background(), h.conversation.ID, task.ID)
					if err != nil || len(view.Items) != 1 {
						t.Fatalf("items=%+v err=%v", view.Items, err)
					}
					return autoTaskToolCall("update", "TaskUpdate", `{"taskId":"`+view.Items[0].ID+`","status":"completed"}`), nil
				case 3:
					return autoTaskToolCall("complete", "TaskComplete", `{"summary":"工作已完成","evidence":"唯一工作项已完成"}`), nil
				case 4:
					return autoTaskToolCall("final-failure", "missing_final_tool", `{}`), nil
				default:
					return nil, errors.New("compose internal error")
				}
			}}, nil
		}
	})
	h.preset.MaxIterations = 6
	_, assistant, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "完成工作", "p::m", h.preset, RunOptions{TaskAutoContinue: true})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusError || result.Err == nil || result.FailureCode != storage.RunFailureInternal {
		t.Fatalf("result = %+v", result)
	}
	if factories.Load() != 1 {
		t.Fatalf("completed task dispatched another model: %d", factories.Load())
	}
	runs, err := h.runRepo.ListByConversation(t.Context(), h.conversation.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != assistant.RunID {
		t.Fatalf("runs=%+v err=%v", runs, err)
	}
	task := onlyAutoTask(t, h)
	if task.State != storage.ConversationTaskCompleted || task.ActiveRunID != "" || task.StopReason != "" {
		t.Fatalf("task after final tool failure = %+v", task)
	}
	view, err := h.taskRepo.GetView(t.Context(), h.conversation.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	run, err := h.runRepo.Get(t.Context(), assistant.RunID)
	if err != nil {
		t.Fatal(err)
	}
	projection := workitem.ProjectRecovery(view.Task, view.Items, view.Operations, run)
	if projection.Kind != workitem.RecoveryNone || projection.PrimaryAction != workitem.TaskActionViewRun {
		t.Fatalf("completed task recovery = %+v", projection)
	}
}
