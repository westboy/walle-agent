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
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// slowModel 后台任务模型：直接返回结果（多轮由调用方驱动）。
type slowModel struct {
	mu    sync.Mutex
	turn  int
	delay time.Duration
}

func (m *slowModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	m.mu.Lock()
	m.turn++
	turn := m.turn
	m.mu.Unlock()
	if m.delay > 0 {
		time.Sleep(m.delay)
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
func setupTaskMgr(t *testing.T, delay time.Duration) (*Manager, *storage.TaskRepo, *storage.ConversationRepo, *eventbus.Bus, *storage.Conversation, *agent.Engine) {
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
	shared := &slowModel{delay: delay}

	toolReg := tools.NewRegistry()
	engine := agent.NewEngine(agent.EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo,
		ToolReg:  toolReg,
		Approval: tools.NewApprovalManager(bus),
		ModelFactory: func(providerID, modelID string) (model.ToolCallingChatModel, error) {
			return shared, nil
		},
	})
	mgr := NewManager(engine, storage.NewTaskRepo(db), convRepo, msgRepo, bus, nil)

	conv := &storage.Conversation{Title: "t", ModelID: agent.MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	return mgr, storage.NewTaskRepo(db), convRepo, bus, conv, engine
}

// TestBackgroundTaskCompletes 验证：后台任务执行 → 落库 → 通知事件。
func TestBackgroundTaskCompletes(t *testing.T) {
	mgr, taskRepo, _, bus, conv, _ := setupTaskMgr(t, 0)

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
	mgr, _, _, _, conv, engine := setupTaskMgr(t, 300*time.Millisecond)

	modelRef := agent.MakeModelRef("p", "m")
	// 后台任务（慢模型，300ms）
	if _, err := mgr.RunBackground(context.Background(), conv.ID, "后台任务", modelRef, "standard"); err != nil {
		t.Fatal(err)
	}
	// 前台 Run 应立即成功（不被后台占用阻塞）
	_, _, _, err := engine.Run(context.Background(), conv.ID, "前台消息", modelRef, "")
	if err != nil {
		t.Fatalf("foreground run blocked by background: %v", err)
	}
}

// TestTaskCancel 验证：取消运行中任务。
func TestTaskCancel(t *testing.T) {
	mgr, taskRepo, _, _, conv, _ := setupTaskMgr(t, 2*time.Second)

	tk, err := mgr.RunBackground(context.Background(), conv.ID, "长任务", agent.MakeModelRef("p", "m"), "standard")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := mgr.Cancel(context.Background(), tk.ID); err != nil {
		t.Fatal(err)
	}
	// 等待终态
	deadline := time.After(10 * time.Second)
	for {
		final, _ := taskRepo.Get(context.Background(), tk.ID)
		if final.Status == storage.TaskCancelled || final.Status == storage.TaskDone {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("task not cancelled, status=%s", final.Status)
		default:
			time.Sleep(50 * time.Millisecond)
		}
	}
}
