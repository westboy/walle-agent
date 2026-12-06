package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type lifecycleBlockingModel struct {
	started chan struct{}
	release chan struct{}
}

func (m *lifecycleBlockingModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	close(m.started)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-m.release:
		return &schema.Message{Role: schema.Assistant, Content: "done"}, nil
	}
}

func (m *lifecycleBlockingModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	message, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{message}), nil
}

func (m *lifecycleBlockingModel) WithTools(tools []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func TestGoalLoopPausedByApplicationShutdown(t *testing.T) {
	bus, db := newTestEnv(t)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	conv := &storage.Conversation{Title: "停机目标", ModelID: MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	manager := lifecycle.New()
	blocking := &lifecycleBlockingModel{started: make(chan struct{}), release: make(chan struct{})}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo,
		ToolReg: tools.NewRegistry(), Approval: tools.NewApprovalManager(bus),
		ModelFactory: func(providerID, modelID string) (model.ToolCallingChatModel, error) { return blocking, nil },
		Lifecycle:    manager,
	})
	goalRepo := storage.NewGoalRepo(db)
	goalEngine := NewGoalEngine(engine, goalRepo, nil, manager)
	goal, err := goalEngine.Start(context.Background(), conv.ID, "完成目标", "", DefaultGoalBudget())
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-blocking.started:
	case <-time.After(5 * time.Second):
		t.Fatal("goal model did not start")
	}
	manager.BeginStop(context.Background())
	if err := manager.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := goalRepo.Get(context.Background(), goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != storage.GoalPaused {
		t.Fatalf("goal status = %q, want paused", got.Status)
	}
}

func TestEngineRunCancelledByApplicationShutdown(t *testing.T) {
	bus, db := newTestEnv(t)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	conv := &storage.Conversation{Title: "停机", ModelID: MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	manager := lifecycle.New()
	blocking := &lifecycleBlockingModel{started: make(chan struct{}), release: make(chan struct{})}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo,
		ToolReg: tools.NewRegistry(), Approval: tools.NewApprovalManager(bus),
		ModelFactory: func(providerID, modelID string) (model.ToolCallingChatModel, error) { return blocking, nil },
		Lifecycle:    manager,
	})
	_, assistant, done, err := engine.Run(context.Background(), conv.ID, "hello", MakeModelRef("p", "m"), "standard")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-blocking.started:
	case <-time.After(5 * time.Second):
		t.Fatal("model did not start")
	}

	manager.BeginStop(context.Background())
	select {
	case result := <-done:
		if result.Status != storage.StatusCancelled {
			t.Fatalf("run status = %q, want cancelled", result.Status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not stop")
	}
	if err := manager.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := msgRepo.Get(context.Background(), assistant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != storage.StatusCancelled {
		t.Fatalf("message status = %q, want cancelled", got.Status)
	}
	if _, _, _, err := engine.Run(context.Background(), conv.ID, "again", MakeModelRef("p", "m"), "standard"); !errors.Is(err, lifecycle.ErrStopping) {
		t.Fatalf("Run after shutdown = %v, want ErrStopping", err)
	}
}
