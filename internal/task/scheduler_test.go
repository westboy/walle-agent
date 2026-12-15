package task

import (
	"context"
	"errors"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"go.uber.org/zap"
)

// schedModel 调度测试用模型。
type schedModel struct{}

func (m *schedModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	return &schema.Message{Role: schema.Assistant, Content: "定时任务执行完毕"}, nil
}

func (m *schedModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, _ := m.Generate(ctx, in, opts...)
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func (m *schedModel) WithTools(tls []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

// setupScheduler 搭建调度器测试环境。
func setupScheduler(t *testing.T) (*Scheduler, *Manager, *storage.TaskRepo, *storage.ConversationRepo, *eventbus.Bus, *storage.Conversation) {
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
	taskRepo := storage.NewTaskRepo(db)

	toolReg := tools.NewRegistry()
	engine := agent.NewEngine(agent.EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo,
		ToolReg:  toolReg,
		Approval: tools.NewApprovalManager(bus),
		ModelFactory: func(providerID, modelID string) (model.ToolCallingChatModel, error) {
			return &schedModel{}, nil
		},
	})
	mgr := NewManager(engine, taskRepo, convRepo, msgRepo, bus, zap.NewNop(), nil)
	sched := NewScheduler(mgr, taskRepo, convRepo)
	// 启动调度器（cron 开始计时 + 恢复 pending 任务）
	if err := sched.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sched.Stop)

	conv := &storage.Conversation{Title: "t", ModelID: agent.MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	return sched, mgr, taskRepo, convRepo, bus, conv
}

// TestCronTaskFires 验证：@every 1s 的 cron 任务到点执行并落库。
func TestCronTaskFires(t *testing.T) {
	sched, _, taskRepo, _, bus, conv := setupScheduler(t)
	defer sched.Stop()

	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()

	tk, err := sched.AddCronTask(context.Background(), conv.ID, "定时巡检", "@every 1s", "standard")
	if err != nil {
		t.Fatal(err)
	}
	if tk.ScheduleCron != "@every 1s" || !tk.ScheduleActive || tk.Status != storage.TaskPending {
		t.Fatalf("unexpected task: %+v", tk)
	}

	var priorRunID string
	for range 2 {
		if notify := waitTaskNotify(t, ch, tk.ID); notify.Status != storage.TaskDone {
			t.Fatalf("unexpected run status: %+v", notify)
		}
		final, err := taskRepo.Get(context.Background(), tk.ID)
		if err != nil || final.ResultSummary == "" || final.RunID == "" || final.RunID == priorRunID || !final.ScheduleActive {
			t.Fatalf("cron attempt did not persist: %+v, %v", final, err)
		}
		priorRunID = final.RunID
	}
}

// TestCronTaskInvalidExpr 验证：非法 cron 表达式被拒绝。
func TestCronTaskInvalidExpr(t *testing.T) {
	sched, _, _, _, _, conv := setupScheduler(t)
	defer sched.Stop()

	if _, err := sched.AddCronTask(context.Background(), conv.ID, "x", "not-a-cron", "standard"); err == nil {
		t.Fatal("expected invalid cron error")
	}
}

// TestOnceTaskFires 验证：一次性任务到点触发一次。
func TestOnceTaskFires(t *testing.T) {
	sched, _, taskRepo, _, bus, conv := setupScheduler(t)
	defer sched.Stop()

	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()

	tk, err := sched.AddOnceTask(context.Background(), conv.ID, "提醒我", time.Now().Add(200*time.Millisecond), "standard")
	if err != nil {
		t.Fatal(err)
	}

	deadline := time.After(10 * time.Second)
	for {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.Type == events.EventTaskNotify && ev.Payload.(TaskNotify).TaskID == tk.ID {
				// 一次性任务：再等一会儿确认不会二次触发
				time.Sleep(500 * time.Millisecond)
				select {
				case v2 := <-ch:
					ev2 := v2.(events.StreamEvent)
					if ev2.Type == events.EventTaskNotify && ev2.Payload.(TaskNotify).TaskID == tk.ID {
						t.Fatal("once task fired twice")
					}
				default:
				}
				final, _ := taskRepo.Get(context.Background(), tk.ID)
				if final.Status != storage.TaskDone {
					t.Fatalf("once task status = %s", final.Status)
				}
				return
			}
		case <-deadline:
			t.Fatal("once task did not fire")
		}
	}
}

// TestSchedulerRestore 验证：周期计划按启用状态恢复，最近一次结果可保持终态。
func TestSchedulerRestore(t *testing.T) {
	sched, mgr, taskRepo, convRepo, _, conv := setupScheduler(t)
	sched.Stop()
	ctx := context.Background()
	completed := &storage.Task{
		Type: storage.TaskCron, Status: storage.TaskDone,
		ConversationID: conv.ID, Prompt: "恢复的任务", ScheduleCron: "@every 1h", ResultSummary: "上次成功",
	}
	if err := taskRepo.Create(ctx, completed); err != nil {
		t.Fatal(err)
	}
	deactivated := &storage.Task{
		Type: storage.TaskCron, Status: storage.TaskError,
		ConversationID: conv.ID, Prompt: "不应恢复的任务", ScheduleCron: "@every 1h", ResultSummary: "上次失败",
	}
	if err := taskRepo.Create(ctx, deactivated); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Cancel(ctx, deactivated.ID); err != nil {
		t.Fatal(err)
	}

	sched2 := NewScheduler(mgr, taskRepo, convRepo)
	if err := sched2.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer sched2.Stop()
	if _, ok := sched2.entries[completed.ID]; !ok {
		t.Fatal("cron task not restored after restart")
	}
	if _, ok := sched2.entries[deactivated.ID]; ok {
		t.Fatal("deactivated cron task was restored")
	}
	final, err := taskRepo.Get(ctx, deactivated.ID)
	if err != nil || final.ScheduleActive || final.Status != storage.TaskError || final.ResultSummary != "上次失败" {
		t.Fatalf("deactivation changed the last run result: %+v, %v", final, err)
	}
}

func TestOnceTaskKeepsError(t *testing.T) {
	scheduler, _, taskRepo, convRepo, bus, conv := setupScheduler(t)
	ctx := context.Background()
	ch, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	if err := convRepo.SetModel(ctx, conv.ID, "invalid-ref"); err != nil {
		t.Fatal(err)
	}
	task, err := scheduler.AddOnceTask(ctx, conv.ID, "执行失败", time.Now(), "standard")
	if err != nil {
		t.Fatal(err)
	}
	if notify := waitTaskNotify(t, ch, task.ID); notify.Status != storage.TaskError {
		t.Fatalf("unexpected notification: %+v", notify)
	}
	scheduler.Stop()
	final, err := taskRepo.Get(ctx, task.ID)
	if err != nil || final.Status != storage.TaskError || final.ResultSummary == "" {
		t.Fatalf("one-time failure was overwritten: %+v, %v", final, err)
	}
}

func TestCancelledAndDeletedCallbacksDoNotRun(t *testing.T) {
	scheduler, manager, taskRepo, _, _, conv := setupScheduler(t)
	ctx := context.Background()
	cronPlan, err := scheduler.AddCronTask(ctx, conv.ID, "已取消的周期任务", "@every 1h", "standard")
	if err != nil {
		t.Fatal(err)
	}
	once, err := scheduler.AddOnceTask(ctx, conv.ID, "已删除的单次任务", time.Now().Add(time.Hour), "standard")
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Cancel(ctx, cronPlan.ID); err != nil {
		t.Fatal(err)
	}
	if err := manager.Delete(ctx, once.ID); err != nil {
		t.Fatal(err)
	}
	// 模拟已经被调度线程派发、来不及注销的回调。
	scheduler.fire(cronPlan.ID, nil)
	scheduler.fire(once.ID, nil)
	final, err := taskRepo.Get(ctx, cronPlan.ID)
	if err != nil || final.Status != storage.TaskCancelled || final.ScheduleActive || final.RunID != "" {
		t.Fatalf("cancelled cron was reclaimed: %+v, %v", final, err)
	}
	if _, err := taskRepo.Get(ctx, once.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("deleted task reappeared: %v", err)
	}
	messages, err := manager.msgRepo.ListByConversation(ctx, conv.ID)
	if err != nil || len(messages) != 0 {
		t.Fatalf("stale callback generated messages: %d, %v", len(messages), err)
	}
}

// TestIdleDuration 验证闲时检测接口可用（Windows 返回 ≥0）。
func TestIdleDuration(t *testing.T) {
	d := IdleDuration()
	if d < 0 {
		t.Fatal("idle duration should not be negative")
	}
}
