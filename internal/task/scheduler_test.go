package task

import (
	"context"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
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
	mgr := NewManager(engine, taskRepo, convRepo, msgRepo, bus, nil)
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
	if tk.ScheduleCron != "@every 1s" || tk.Status != storage.TaskPending {
		t.Fatalf("unexpected task: %+v", tk)
	}

	// 等待 task_notify（任务执行完成）
	deadline := time.After(10 * time.Second)
	for {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.Type == events.EventTaskNotify {
				p := ev.Payload.(TaskNotify)
				if p.TaskID == tk.ID && p.Status == storage.TaskDone {
					final, _ := taskRepo.Get(context.Background(), tk.ID)
					if final.ResultSummary == "" {
						t.Fatal("result summary should be persisted")
					}
					return
				}
			}
		case <-deadline:
			t.Fatal("cron task did not fire in time")
		}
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

// TestSchedulerRestore 验证：重启后 pending 的 cron 任务被恢复注册。
func TestSchedulerRestore(t *testing.T) {
	sched, _, taskRepo, _, _, conv := setupScheduler(t)
	defer sched.Stop()

	// 手动造一个 pending cron 任务（不经过 AddCronTask 的注册）
	tk := &storage.Task{
		Type: storage.TaskCron, Status: storage.TaskPending,
		ConversationID: conv.ID, PresetID: "standard",
		Prompt: "恢复的任务", ScheduleCron: "@every 1h",
	}
	if err := taskRepo.Create(context.Background(), tk); err != nil {
		t.Fatal(err)
	}

	// 模拟重启：新调度器 Start 应恢复它
	sched2 := NewScheduler(sched.manager, taskRepo, sched.convRepo)
	if err := sched2.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer sched2.Stop()
	if _, ok := sched2.entries[tk.ID]; !ok {
		t.Fatal("cron task not restored after restart")
	}
}

// TestIdleDuration 验证闲时检测接口可用（Windows 返回 ≥0）。
func TestIdleDuration(t *testing.T) {
	d := IdleDuration()
	if d < 0 {
		t.Fatal("idle duration should not be negative")
	}
}
