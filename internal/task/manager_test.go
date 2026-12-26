package task

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// slowModel 后台任务模型：直接返回结果（多轮由调用方驱动）。
type slowModel struct {
	mu      sync.Mutex
	turn    int
	delay   time.Duration
	started chan struct{}
}

func (m *slowModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	m.mu.Lock()
	m.turn++
	turn := m.turn
	m.mu.Unlock()
	if m.started != nil {
		m.started <- struct{}{}
	}
	if m.delay > 0 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(m.delay):
		}
	}
	if turn == 1 {
		return &schema.Message{Role: schema.Assistant, Content: "后台任务第一批结果"}, nil
	}
	return &schema.Message{Role: schema.Assistant, Content: "后台任务第二批结果"}, nil
}

func (m *slowModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func (m *slowModel) WithTools(tls []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

// setupTaskMgr 搭建任务管理器测试环境。
func setupTaskMgr(t *testing.T, shared *slowModel) (*Manager, *storage.TaskRepo, *storage.ConversationRepo, *eventbus.Bus, *storage.Conversation, *agent.Engine) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	bus := eventbus.New(256)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)

	toolReg := tools.NewRegistry()
	engine := agent.NewEngine(agent.EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo,
		ToolReg:  toolReg,
		Approval: tools.NewApprovalManager(bus),
		ModelFactory: func(providerID, modelID string) (model.ToolCallingChatModel, error) {
			return shared, nil
		},
	})
	mgr := NewManager(engine, storage.NewTaskRepo(db), convRepo, msgRepo, bus, zap.NewNop(), nil)

	conv := &storage.Conversation{Title: "t", ModelID: agent.MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	return mgr, storage.NewTaskRepo(db), convRepo, bus, conv, engine
}

// TestBackgroundTaskCompletes 验证：后台任务执行 → 落库 → 通知事件。
func TestBackgroundTaskCompletes(t *testing.T) {
	mgr, taskRepo, _, bus, conv, _ := setupTaskMgr(t, &slowModel{})

	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()

	tk, err := mgr.RunBackground(context.Background(), conv.ID, "帮我干活", agent.MakeModelRef("p", "m"), "standard")
	if err != nil {
		t.Fatal(err)
	}
	if tk.Type != storage.TaskBackground || tk.Status != storage.TaskRunning {
		t.Fatalf("unexpected task: %+v", tk)
	}

	// 等待 task_notify 事件
	deadline := time.After(10 * time.Second)
	for {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.Type == events.EventTaskNotify {
				p := ev.Payload.(TaskNotify)
				if p.TaskID != tk.ID || p.Status != storage.TaskDone {
					t.Fatalf("unexpected notify: %+v", p)
				}
				if ev.ConversationID != conv.ID || ev.RunID == "" || p.ConversationID != conv.ID || p.RunID != ev.RunID {
					t.Fatalf("task notification source missing: event=%+v payload=%+v", ev, p)
				}
				if !strings.Contains(p.Summary, "后台任务第一批结果") {
					t.Fatalf("summary missing: %q", p.Summary)
				}
				goto finished
			}
		case <-deadline:
			t.Fatal("timed out waiting for task_notify")
		}
	}
finished:
	final, err := taskRepo.Get(context.Background(), tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != storage.TaskDone {
		t.Fatalf("task status = %s", final.Status)
	}
	if !strings.Contains(final.ResultSummary, "后台任务") {
		t.Fatalf("result summary not persisted: %q", final.ResultSummary)
	}
	if final.FinishedAt == nil {
		t.Fatal("finished_at should be set")
	}
}

// TestBackgroundDoesNotBlock 验证：后台 Run 不阻塞同会话前台 Run（互斥不冲突）。
func TestBackgroundDoesNotBlock(t *testing.T) {
	mgr, _, _, bus, conv, engine := setupTaskMgr(t, &slowModel{delay: 300 * time.Millisecond})
	ch, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()

	modelRef := agent.MakeModelRef("p", "m")
	// 后台任务（慢模型，300ms）
	task, err := mgr.RunBackground(context.Background(), conv.ID, "后台任务", modelRef, "standard")
	if err != nil {
		t.Fatal(err)
	}
	// 前台 Run 应立即成功（不被后台占用阻塞）
	_, _, done, err := engine.Run(context.Background(), conv.ID, "前台消息", modelRef, "")
	if err != nil {
		t.Fatalf("foreground run blocked by background: %v", err)
	}
	<-done
	notify := waitTaskNotify(t, ch, task.ID)
	if notify.Status != storage.TaskDone {
		t.Fatalf("background task did not finish: %+v", notify)
	}
}

// TestTaskCancel 验证：运行 ID 可追踪，取消终止实际 Run，且晚到结果不覆盖任务终态。
func TestTaskCancel(t *testing.T) {
	started := make(chan struct{}, 1)
	mgr, taskRepo, _, bus, conv, _ := setupTaskMgr(t, &slowModel{delay: 10 * time.Second, started: started})
	ch, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tk, err := mgr.RunBackground(ctx, conv.ID, "长任务", agent.MakeModelRef("p", "m"), "standard")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("background model never started")
	}
	for tk.RunID == "" {
		tk, err = taskRepo.Get(ctx, tk.ID)
		if err != nil {
			t.Fatal(err)
		}
		if tk.RunID == "" {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if err := mgr.Cancel(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	if notify := waitTaskNotify(t, ch, tk.ID); notify.Status != storage.TaskCancelled {
		t.Fatalf("unexpected task notification: %+v", notify)
	}
	for {
		messages, err := mgr.msgRepo.ListByConversation(ctx, conv.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, message := range messages {
			if message.Message.RunID == tk.RunID && message.Message.Status == storage.StatusCancelled {
				updated, err := taskRepo.CompleteRun(ctx, tk.ID, tk.RunID, storage.TaskDone, "晚到的成功结果")
				if err != nil || updated {
					t.Fatalf("late completion overwrote cancellation: %v, %v", updated, err)
				}
				final, err := taskRepo.Get(ctx, tk.ID)
				if err != nil || final.Status != storage.TaskCancelled || final.RunID != tk.RunID {
					t.Fatalf("unexpected task after Run cancellation: %+v, %v", final, err)
				}
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTaskShutdownWaitsForRunCompletion(t *testing.T) {
	started := make(chan struct{}, 1)
	mgr, taskRepo, _, _, conv, _ := setupTaskMgr(t, &slowModel{delay: 10 * time.Second, started: started})
	manager := lifecycle.New()
	mgr.lifecycle = manager
	task, err := mgr.RunBackground(context.Background(), conv.ID, "长任务", agent.MakeModelRef("p", "m"), "standard")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("background model did not start")
	}
	manager.BeginStop(context.Background())
	if err := manager.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	final, err := taskRepo.Get(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != storage.TaskError || final.ResultSummary != "应用关闭，任务执行中断" {
		t.Fatalf("task after shutdown = %+v", final)
	}
}

func waitTaskNotify(t *testing.T, ch <-chan any, taskID string) TaskNotify {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case payload := <-ch:
			event := payload.(events.StreamEvent)
			if event.Type == events.EventTaskNotify {
				notify := event.Payload.(TaskNotify)
				if notify.TaskID == taskID {
					return notify
				}
			}
		case <-timer.C:
			t.Fatalf("did not receive completion for task %s", taskID)
			return TaskNotify{}
		}
	}
}

func TestAssistantTextReturnsReadError(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	manager := &Manager{msgRepo: storage.NewMessageRepo(db)}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.assistantText(context.Background(), "message"); err == nil {
		t.Fatal("message read failure must be returned")
	}
}

func TestTaskResultReadFailureUsesSafeSummaryAndSanitizedLog(t *testing.T) {
	mgr, taskRepo, _, _, conv, _ := setupTaskMgr(t, &slowModel{})

	// 用独立的临时数据目录打开另一个库再关闭：只让 mgr.msgRepo 读取失败，不影响 engine 与 taskRepo 所在主库。
	mainDir := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", mainDir)
	brokenDB, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := brokenDB.Close(); err != nil {
		t.Fatal(err)
	}
	mgr.msgRepo = storage.NewMessageRepo(brokenDB)

	core, logs := observer.New(zap.DebugLevel)
	mgr.logger = zap.New(core)

	ctx := context.Background()
	task := &storage.Task{
		Type: storage.TaskBackground, Status: storage.TaskRunning,
		ConversationID: conv.ID, PresetID: "standard", Prompt: "触发结果读取失败",
	}
	if err := taskRepo.Create(ctx, task); err != nil {
		t.Fatal(err)
	}
	mgr.runTaskWithOperation(&lifecycle.Operation{Context: ctx, FinishContext: context.WithoutCancel(ctx)}, task.ID, agent.MakeModelRef("p", "m"), nil)

	final, err := taskRepo.Get(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != storage.TaskError || final.ResultSummary != "任务结果读取失败，请打开任务来源查看详情。" {
		t.Fatalf("task summary after read failure = %+v", final)
	}
	if strings.Contains(final.ResultSummary, "读取任务结果") || strings.Contains(final.ResultSummary, "closed") {
		t.Fatalf("raw DB error leaked into summary: %q", final.ResultSummary)
	}
	warns := logs.FilterMessage("task.result_read_failed").All()
	if len(warns) != 1 {
		t.Fatalf("expected one task.result_read_failed warning log, got %d (%v)", len(warns), logs.All())
	}
	fields := warns[0].ContextMap()
	if fields["task_id"] != task.ID || fields["error"] == "" {
		t.Fatalf("warning log missing diagnostic fields: %+v", fields)
	}
}
