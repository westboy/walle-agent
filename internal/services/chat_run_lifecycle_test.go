package services

import (
	"context"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

type sendAdmissionModel struct {
	started  chan context.Context
	finished chan struct{}
}

func (m *sendAdmissionModel) Generate(ctx context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	return nil, ctx.Err()
}

func (m *sendAdmissionModel) Stream(ctx context.Context, _ []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	m.started <- ctx
	<-ctx.Done()
	close(m.finished)
	return nil, ctx.Err()
}

func (m *sendAdmissionModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func TestSendMessageKeepsRunAliveAfterAdmissionReturns(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "发送生命周期", ModelID: "p::m", PresetID: "standard"}
	if err := conversations.Create(t.Context(), conversation); err != nil {
		t.Fatal(err)
	}
	manager := lifecycle.New()
	streamModel := &sendAdmissionModel{started: make(chan context.Context, 1), finished: make(chan struct{})}
	bus := eventbus.New(32)
	changes, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	engine := agent.NewEngine(agent.EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db),
		RunRepo: storage.NewRunRepo(db, testTaskPolicy()), ToolReg: tools.NewRegistry(), Lifecycle: manager,
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return streamModel, nil },
	})
	service := NewChatServiceWithPlanGuard(engine, conversations, storage.NewMessageRepo(db), nil, nil, manager)
	result, err := service.SendMessage(conversation.ID, "keep running", conversation.ModelID, "standard", "")
	if err != nil {
		t.Fatal(err)
	}
	var runCtx context.Context
	t.Cleanup(func() {
		_ = service.CancelRun(result.RunID)
		if runCtx != nil {
			select {
			case <-streamModel.finished:
			case <-time.After(2 * time.Second):
				t.Error("model did not stop during cleanup")
			}
		}
		manager.Stop(context.Background())
	})
	for runCtx == nil {
		select {
		case runCtx = <-streamModel.started:
		case raw := <-changes:
			event := raw.(events.StreamEvent)
			if event.Type == events.EventDone {
				t.Fatalf("send admission finished the run before the model started: %+v", event.Payload)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("model did not start")
		}
	}
	if err := runCtx.Err(); err != nil {
		t.Fatalf("send admission canceled the running model: %v", err)
	}
}
