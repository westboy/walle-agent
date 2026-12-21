package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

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
	planned, err := goalEngine.planCriteria(context.Background(), conversation.ID, "开始实施", goalExecution{
		ModelRef: MakeModelRef("p", "m"), Preset: &Preset{ID: "standard", Tools: []string{"file_read"}, PermissionMode: tools.PermAuto},
	})
	if err != nil {
		t.Fatalf("criterion planner with tool failed: %v", err)
	}
	if planned.Decision != CriterionDecisionStart || len(planned.Items) != 1 || plannerModel.turn != 2 {
		t.Fatalf("planned = %+v, model turns = %d", planned, plannerModel.turn)
	}
}
