package services

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type presetSwitchBlockingModel struct {
	started chan struct{}
	once    sync.Once
}

func (m *presetSwitchBlockingModel) Generate(ctx context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.once.Do(func() { close(m.started) })
	<-ctx.Done()
	return nil, ctx.Err()
}

func (m *presetSwitchBlockingModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	message, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{message}), nil
}

func (m *presetSwitchBlockingModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

type presetSwitchFixture struct {
	chat         *ChatService
	engine       *agent.Engine
	conversation *storage.Conversation
	convRepo     *storage.ConversationRepo
	planRepo     *storage.PlanRepo
	goalRepo     *storage.GoalRepo
}

func newPresetSwitchFixture(t *testing.T, chatModel model.ToolCallingChatModel) presetSwitchFixture {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	bus := eventbus.New(64)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	planRepo := storage.NewPlanRepo(db, testTaskPolicy())
	goalRepo := storage.NewGoalRepo(db)
	if chatModel == nil {
		chatModel = &planServiceModel{planText: "done"}
	}
	engine := agent.NewEngine(agent.EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo, RunRepo: storage.NewRunRepo(db, testTaskPolicy()),
		ToolReg: tools.NewRegistry(), Approval: tools.NewApprovalManager(bus),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return chatModel, nil },
	})
	conversation := &storage.Conversation{Title: "预设切换", ModelID: agent.MakeModelRef("p", "m"), PresetID: "standard", WorkspaceMode: storage.WorkspaceUnbound}
	if err := convRepo.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	chat := NewChatServiceWithPlanGuard(engine, convRepo, msgRepo, nil, planRepo)
	ConfigureChatGoalGuard(chat, goalRepo)
	return presetSwitchFixture{chat: chat, engine: engine, conversation: conversation, convRepo: convRepo, planRepo: planRepo, goalRepo: goalRepo}
}

func assertPresetSwitchRejectedWithoutMutation(t *testing.T, fixture presetSwitchFixture, wantMessage string) {
	t.Helper()
	before, err := fixture.convRepo.Get(context.Background(), fixture.conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	err = fixture.chat.SetConversationPreset(fixture.conversation.ID, "minimal")
	if err == nil || !strings.Contains(err.Error(), wantMessage) {
		t.Fatalf("SetConversationPreset error = %v, want message containing %q", err, wantMessage)
	}
	after, err := fixture.convRepo.Get(context.Background(), fixture.conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.PresetID != before.PresetID || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("rejected switch mutated conversation: before=%+v after=%+v", before, after)
	}
}

func TestChatSetConversationPresetRejectsActivePlan(t *testing.T) {
	fixture := newPresetSwitchFixture(t, nil)
	if err := fixture.planRepo.Create(context.Background(), &storage.Plan{ConversationID: fixture.conversation.ID, Status: storage.PlanDraft}); err != nil {
		t.Fatal(err)
	}
	assertPresetSwitchRejectedWithoutMutation(t, fixture, "计划")
}

func TestChatSetConversationPresetRejectsUnfinishedGoals(t *testing.T) {
	for _, status := range []string{storage.GoalActive, storage.GoalPaused, storage.GoalBlocked, storage.GoalAwaitingReview} {
		t.Run(status, func(t *testing.T) {
			fixture := newPresetSwitchFixture(t, nil)
			if err := fixture.goalRepo.Create(context.Background(), &storage.Goal{ConversationID: fixture.conversation.ID, Objective: "测试", Status: status}); err != nil {
				t.Fatal(err)
			}
			assertPresetSwitchRejectedWithoutMutation(t, fixture, "目标")
		})
	}
}

func TestChatSetConversationPresetAllowsFinishedGoal(t *testing.T) {
	fixture := newPresetSwitchFixture(t, nil)
	if err := fixture.goalRepo.Create(context.Background(), &storage.Goal{ConversationID: fixture.conversation.ID, Objective: "测试", Status: storage.GoalCompleted}); err != nil {
		t.Fatal(err)
	}
	if err := fixture.chat.SetConversationPreset(fixture.conversation.ID, "minimal"); err != nil {
		t.Fatal(err)
	}
}

func TestChatSetConversationPresetRejectsBusyConversation(t *testing.T) {
	blocking := &presetSwitchBlockingModel{started: make(chan struct{})}
	fixture := newPresetSwitchFixture(t, blocking)
	result, err := fixture.chat.SendMessage(fixture.conversation.ID, "等待模型", fixture.conversation.ModelID, "standard", "")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-blocking.started:
	case <-time.After(5 * time.Second):
		t.Fatal("model did not start")
	}
	assertPresetSwitchRejectedWithoutMutation(t, fixture, "执行结束")
	if err := fixture.chat.CancelRun(result.RunID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for fixture.engine.IsBusy(fixture.conversation.ID) {
		if time.Now().After(deadline) {
			t.Fatal("run remained busy after cancellation")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestChatCreateConversationRejectsNonselectablePreset(t *testing.T) {
	fixture := newPresetSwitchFixture(t, nil)
	for _, presetID := range []string{"plan", "auto", "missing-preset"} {
		if _, err := fixture.chat.CreateConversation("p::m", presetID); err == nil {
			t.Fatalf("CreateConversation accepted %q", presetID)
		}
	}
	conversation, err := fixture.chat.CreateConversation("p::m", "chat")
	if err != nil {
		t.Fatal(err)
	}
	if conversation.PresetID != "chat" {
		t.Fatalf("created preset = %q, want chat", conversation.PresetID)
	}
	defaultConversation, err := fixture.chat.CreateConversation("p::m", "")
	if err != nil {
		t.Fatal(err)
	}
	if defaultConversation.PresetID != "standard" {
		t.Fatalf("default preset = %q, want standard", defaultConversation.PresetID)
	}
}

func TestChatSetConversationPresetRejectsNonselectablePreset(t *testing.T) {
	fixture := newPresetSwitchFixture(t, nil)
	for _, presetID := range []string{"plan", "auto", "missing-preset"} {
		err := fixture.chat.SetConversationPreset(fixture.conversation.ID, presetID)
		if !errors.Is(err, errPresetNotSelectable) {
			t.Fatalf("SetConversationPreset(%q) error = %v, want errPresetNotSelectable", presetID, err)
		}
	}
}
