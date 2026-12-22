package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"
	"walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type fakeCriterionPlanner struct {
	plan  CriterionPlan
	err   error
	calls int
}

func (f *fakeCriterionPlanner) Plan(context.Context, string) (CriterionPlan, error) {
	f.calls++
	return f.plan, f.err
}

type criterionBlockingModel struct {
	calls atomic.Int32
	block chan struct{}
}

func (m *criterionBlockingModel) Generate(ctx context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.calls.Add(1)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-m.block:
		return &schema.Message{Role: schema.Assistant, Content: "done"}, nil
	}
}

func (m *criterionBlockingModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	message, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{message}), nil
}

func (m *criterionBlockingModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func setupCriterionGoalEngine(t *testing.T) (*GoalEngine, *storage.GoalRepo, *storage.Conversation, *criterionBlockingModel) {
	t.Helper()
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	runs := storage.NewRunRepo(db, testTaskPolicy())
	block := make(chan struct{})
	shared := &criterionBlockingModel{block: block}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: messages, RunRepo: runs,
		ToolReg: tools.NewRegistry(), Approval: tools.NewApprovalManager(bus),
		Resolver: workspace.NewResolver(conversations, t.TempDir()),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			return shared, nil
		},
	})
	goalRepo := storage.NewGoalRepo(db)
	goalEngine := NewGoalEngine(engine, goalRepo, func(context.Context, string, string, string) (bool, string, error) {
		return false, "continue", nil
	})
	conversation := &storage.Conversation{
		Title: "criteria", ModelID: MakeModelRef("p", "m"), PresetID: "standard",
		WorkspaceMode: storage.WorkspaceBound, WorkspacePath: t.TempDir(),
	}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		goals, _ := goalRepo.ListByConversation(context.Background(), conversation.ID)
		for _, goal := range goals {
			_ = goalEngine.Cancel(context.Background(), goal.ID)
		}
		close(block)
	})
	return goalEngine, goalRepo, conversation, shared
}

func TestCriterionPlannerDecisions(t *testing.T) {
	tests := []struct {
		name      string
		plan      CriterionPlan
		want      CriterionDecision
		wantStart bool
	}{
		{name: "explicit finish line", plan: CriterionPlan{Decision: CriterionDecisionStart, Source: "user", Items: []storage.GoalCriterionItem{{ID: "criterion-1", Text: "done"}}}, want: CriterionDecisionStart, wantStart: true},
		{name: "safe inference", plan: CriterionPlan{Decision: CriterionDecisionStart, Source: "agent", Items: []storage.GoalCriterionItem{{ID: "criterion-1", Text: "done"}}}, want: CriterionDecisionStart, wantStart: true},
		{name: "high risk confirmation", plan: CriterionPlan{Decision: CriterionDecisionConfirm, Source: "agent"}, want: CriterionDecisionConfirm, wantStart: false},
		{name: "ambiguous objective", plan: CriterionPlan{Decision: CriterionDecisionClarify, Source: "agent"}, want: CriterionDecisionClarify, wantStart: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := canStartGoal(tt.plan); got != tt.wantStart {
				t.Fatalf("canStartGoal() = %v, want %v", got, tt.wantStart)
			}
		})
	}
}

func TestParseCriterionPlanValidatesDecisionAndAssignsIDs(t *testing.T) {
	planned, err := parseCriterionPlan(`{"items":[{"text":"测试通过"}],"source":"agent","decision":"start","reason":"safe"}`)
	if err != nil {
		t.Fatal(err)
	}
	if planned.Decision != CriterionDecisionStart || planned.Source != "agent" || len(planned.Items) != 1 || planned.Items[0].ID != "criterion-1" || !planned.Items[0].Required {
		t.Fatalf("parsed plan = %+v", planned)
	}
	if _, err := parseCriterionPlan(`{"items":[{"id":"criterion-1","text":"测试通过"}],"source":"agent","decision":"execute","reason":"bad"}`); err == nil {
		t.Fatal("expected invalid decision to fail")
	}
}

func TestCriterionPlanDefaultsMissingVerificationToManual(t *testing.T) {
	planned, err := parseCriterionPlan(`{"source":"agent","decision":"start","items":[{"id":"response","text":"回答完整介绍目标模式","required":true}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(planned.Items) != 1 || planned.Items[0].Verification != "manual" {
		t.Fatalf("response-only criterion default = %+v", planned.Items)
	}
	if !strings.Contains(criterionOutputInstruction, "以最终回答为交付的目标") ||
		!strings.Contains(criterionOutputInstruction, "未指定 verification 时默认 manual") {
		t.Fatal("criterion prompt lost response-only manual review guidance")
	}
}

func TestGoalStartExplicitCriterionBypassesPlanner(t *testing.T) {
	goalEngine, goalRepo, conversation, _ := setupCriterionGoalEngine(t)
	planner := &fakeCriterionPlanner{err: errors.New("planner must not run")}
	goalEngine.SetCriterionPlanner(planner)
	goal, err := goalEngine.StartWithOptions(context.Background(), conversation.ID, "完成明确任务", "输出包含完成", DefaultGoalBudget(), GoalOptions{RequestID: "request-explicit"})
	if err != nil {
		t.Fatal(err)
	}
	if planner.calls != 0 {
		t.Fatalf("planner calls = %d, want 0", planner.calls)
	}
	set, err := goalRepo.EvidenceRepo().GetCriterionSet(context.Background(), goal.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if set.Source != "user" || !set.ConfirmedByUser || len(set.Items) != 1 || set.Items[0].Text != "输出包含完成" {
		t.Fatalf("explicit criterion set = %+v", set)
	}
}

func TestGoalStartEmptyCriterionUsesPlannerDecision(t *testing.T) {
	tests := []struct {
		name       string
		decision   CriterionDecision
		wantStatus string
		wantReason string
		wantCalls  int32
	}{
		{name: "start", decision: CriterionDecisionStart, wantStatus: storage.GoalActive, wantCalls: 1},
		{name: "confirm", decision: CriterionDecisionConfirm, wantStatus: storage.GoalBlocked, wantReason: "confirmation_required"},
		{name: "clarify", decision: CriterionDecisionClarify, wantStatus: storage.GoalBlocked, wantReason: "objective_required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			goalEngine, goalRepo, conversation, shared := setupCriterionGoalEngine(t)
			planner := &fakeCriterionPlanner{plan: CriterionPlan{
				Decision: tt.decision, Source: "agent", Reason: "test reason",
				Items: []storage.GoalCriterionItem{{ID: "criterion-1", Text: "测试通过", Required: true, Status: "pending"}},
			}}
			goalEngine.SetCriterionPlanner(planner)
			goal, err := goalEngine.StartWithOptions(context.Background(), conversation.ID, "修复测试并验证", "", DefaultGoalBudget(), GoalOptions{RequestID: "request-" + tt.name})
			if err != nil {
				t.Fatal(err)
			}
			if planner.calls != 1 {
				t.Fatalf("planner calls = %d, want 1", planner.calls)
			}
			if goal.Status != tt.wantStatus || goal.StopReason != tt.wantReason {
				t.Fatalf("goal state = %s / %s, want %s / %s", goal.Status, goal.StopReason, tt.wantStatus, tt.wantReason)
			}
			if tt.wantCalls > 0 {
				deadline := time.Now().Add(time.Second)
				for shared.calls.Load() < tt.wantCalls && time.Now().Before(deadline) {
					time.Sleep(time.Millisecond)
				}
			}
			if got := shared.calls.Load(); got != tt.wantCalls {
				t.Fatalf("model calls = %d, want %d", got, tt.wantCalls)
			}
			set, err := goalRepo.EvidenceRepo().GetCriterionSet(context.Background(), goal.ID, 1)
			if err != nil {
				t.Fatal(err)
			}
			if set.Source != "agent" || set.ConfirmedByUser || len(set.Items) != 1 {
				t.Fatalf("derived criterion set = %+v", set)
			}
		})
	}
}

func TestCriterionPlannerCanUseReadOnlyToolBeforeFinalPlan(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	workspaceDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspaceDir, "input.txt"), []byte("objective evidence"), 0o600); err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	reader, err := builtin.NewFileRead(workspaceDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "file_read", Tool: reader, Risk: tools.RiskLow, Effect: tools.EffectNone}); err != nil {
		t.Fatal(err)
	}
	plannerModel := &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
		switch turn {
		case 1:
			return autoTaskToolCall("read-input", "file_read", `{"path":"input.txt"}`), nil
		default:
			return schema.AssistantMessage(`{"source":"agent","decision":"start","items":[{"text":"已读取目标证据并给出完成标准"}]}`, nil), nil
		}
	}}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: storage.NewRunRepo(db, testTaskPolicy()),
		ToolReg: registry, Approval: tools.NewApprovalManager(bus), Resolver: workspace.NewResolver(conversations, workspaceDir),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return plannerModel, nil },
	})
	conversation := &storage.Conversation{
		Title: "criteria tool", ModelID: MakeModelRef("p", "m"), PresetID: "standard",
		WorkspaceMode: storage.WorkspaceBound, WorkspacePath: workspaceDir,
	}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	goalEngine := NewGoalEngine(engine, storage.NewGoalRepo(db), nil)
	eventCh, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	planned, err := goalEngine.planCriteria(context.Background(), conversation.ID, "开始实施", goalExecution{
		ModelRef: MakeModelRef("p", "m"), Preset: &Preset{ID: "standard", Tools: []string{"file_read"}, PermissionMode: tools.PermAuto},
	})
	if err != nil {
		t.Fatalf("criterion planner with tool failed: %v", err)
	}
	if planned.Decision != CriterionDecisionStart || len(planned.Items) != 1 || plannerModel.turn != 2 {
		t.Fatalf("planned = %+v, model turns = %d", planned, plannerModel.turn)
	}
	for len(eventCh) > 0 {
		event, ok := (<-eventCh).(events.StreamEvent)
		if ok && event.Type != events.EventConversationObservabilityChanged {
			t.Fatalf("internal criterion run leaked stream event %s", event.Type)
		}
	}
	runList, err := storage.NewRunRepo(db, testTaskPolicy()).ListByConversation(context.Background(), conversation.ID)
	if err != nil || len(runList) != 1 || runList[0].Source != storage.RunSourceGoalCriteria {
		t.Fatalf("criterion runs = %+v, %v", runList, err)
	}
	messages := storage.NewMessageRepo(db)
	visible, err := messages.ListByConversation(context.Background(), conversation.ID)
	if err != nil || len(visible) != 0 {
		t.Fatalf("internal criterion messages entered visible history: %+v, %v", visible, err)
	}
	raw, err := messages.ListByConversationWithInternal(context.Background(), conversation.ID)
	if err != nil || len(raw) != 2 {
		t.Fatalf("internal criterion audit messages = %+v, %v", raw, err)
	}
	withProgress, err := messages.ListByConversationWithProgress(context.Background(), conversation.ID)
	if err != nil || len(withProgress) != 0 {
		t.Fatalf("internal criterion messages entered conversation projection: %+v, %v", withProgress, err)
	}
	contextPage, err := messages.ListConversationContextEntries(context.Background(), conversation.ID, "", 0, 10)
	if err != nil || contextPage.Total != 0 {
		t.Fatalf("internal criterion messages entered context panel: %+v, %v", contextPage, err)
	}
}

func TestInternalCriterionRunUsesItsPersistedUserMessage(t *testing.T) {
	goalEngine, _, conversation, _ := setupCriterionGoalEngine(t)
	ctx := context.Background()
	prepared, err := goalEngine.engine.runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: conversation.ID, Source: storage.RunSourceGoalCriteria, PresetID: "goal-criteria",
		Content: "当前目标推导输入",
	})
	if err != nil {
		t.Fatal(err)
	}
	later := &storage.Message{ConversationID: conversation.ID, Role: storage.RoleUser, Status: storage.StatusDone}
	if err := goalEngine.engine.msgRepo.Create(ctx, later); err != nil {
		t.Fatal(err)
	}
	if err := goalEngine.engine.msgRepo.AppendPart(ctx, &storage.MessagePart{MessageID: later.ID, Type: storage.PartText, Content: "无关的后续用户输入"}); err != nil {
		t.Fatal(err)
	}
	msgs, err := goalEngine.engine.messagesForInternalRun(ctx, conversation, prepared.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	last := msgs[len(msgs)-1]
	if last.Content != "当前目标推导输入" {
		t.Fatalf("internal run input = %q, want persisted user message", last.Content)
	}
}

type blockingCriterionPlanner struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *blockingCriterionPlanner) Plan(context.Context, string) (CriterionPlan, error) {
	p.once.Do(func() { close(p.started) })
	<-p.release
	return CriterionPlan{
		Decision: CriterionDecisionStart, Source: "agent",
		Items: []storage.GoalCriterionItem{{ID: "criterion-1", Text: "完成", Required: true, Status: "pending"}},
	}, nil
}

func TestGoalCreationRechecksPresetBeforePersisting(t *testing.T) {
	goalEngine, goalRepo, conversation, _ := setupCriterionGoalEngine(t)
	planner := &blockingCriterionPlanner{started: make(chan struct{}), release: make(chan struct{})}
	goalEngine.SetCriterionPlanner(planner)
	result := make(chan error, 1)
	go func() {
		_, err := goalEngine.StartWithOptions(context.Background(), conversation.ID, "修复测试", "", DefaultGoalBudget(), GoalOptions{RequestID: "preset-race"})
		result <- err
	}()
	select {
	case <-planner.started:
	case <-time.After(5 * time.Second):
		t.Fatal("criterion planner did not start")
	}
	if err := goalEngine.engine.convRepo.SetPreset(context.Background(), conversation.ID, "minimal"); err != nil {
		t.Fatal(err)
	}
	close(planner.release)
	if err := <-result; err == nil || !strings.Contains(err.Error(), "能力预设已变化") {
		t.Fatalf("StartWithOptions error = %v, want preset drift rejection", err)
	}
	goals, err := goalRepo.ListByConversation(context.Background(), conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(goals) != 0 {
		t.Fatalf("preset drift persisted %d goals", len(goals))
	}
}
