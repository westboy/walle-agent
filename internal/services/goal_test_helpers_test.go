package services

import (
	"context"
	"testing"

	"walle-agent/internal/agent"
	"walle-agent/internal/storage"
)

type goalServiceFixture struct {
	*planServiceFixture
	t          *testing.T
	service    *GoalService
	goalRepo   *storage.GoalRepo
	blockModel chan struct{}
}

func newGoalServiceFixture(t *testing.T, judges ...agent.JudgeFunc) *goalServiceFixture {
	t.Helper()
	blockModel := make(chan struct{})
	base := newPlanServiceFixture(t, &planServiceModel{planText: validPlanJSON, blockImplementation: blockModel})
	repo := storage.NewGoalRepo(base.db)
	judge := agent.JudgeFunc(func(context.Context, string, string, string) (bool, string, error) {
		return false, "continue", nil
	})
	if len(judges) == 1 {
		judge = judges[0]
	}
	engine := agent.NewGoalEngine(base.engine, repo, judge)
	engine.SetCriterionPlanner(agent.CriterionPlannerFunc(func(context.Context, string) (agent.CriterionPlan, error) {
		return agent.CriterionPlan{
			Decision: agent.CriterionDecisionStart, Source: "agent", Reason: "test criteria",
			Items: []storage.GoalCriterionItem{{ID: "criterion-1", Text: "测试通过", Required: true, Status: "pending"}},
		}, nil
	}))
	fixture := &goalServiceFixture{planServiceFixture: base, t: t, service: NewGoalServiceWithAdmission(base.engine, engine, repo, storage.NewProjectRepo(base.db), storage.NewConversationRepo(base.db), base.resolver, base.toolReg, base.providerRepo), goalRepo: repo, blockModel: blockModel}
	t.Cleanup(func() {
		goals, _ := repo.ListByConversation(context.Background(), base.conversation.ID)
		for _, goal := range goals {
			_ = fixture.service.Cancel(base.conversation.ID, goal.ID)
		}
		close(blockModel)
	})
	return fixture
}

func (f *goalServiceFixture) startInput(conversationID, requestID string) StartGoalInput {
	return StartGoalInput{
		ConversationID: conversationID, RequestID: requestID, Objective: "修复测试并验证",
		PresetID: "standard", ModelRef: agent.MakeModelRef("p", "m"),
		MaxTurns: 10, MaxTokens: 200_000, MaxActiveDurationMin: 30,
	}
}

func (f *goalServiceFixture) start(input StartGoalInput) *GoalDTO {
	f.t.Helper()
	goal, err := f.service.Start(input)
	if err != nil {
		f.t.Fatal(err)
	}
	return goal
}

func (f *goalServiceFixture) createGoal(conversationID, requestID string) *GoalDTO {
	f.t.Helper()
	if conversationID != f.conversation.ID {
		conversation := &storage.Conversation{Title: conversationID, ModelID: agent.MakeModelRef("p", "m"), PresetID: "standard"}
		if err := storage.NewConversationRepo(f.db).Create(context.Background(), conversation); err != nil {
			f.t.Fatal(err)
		}
		conversationID = conversation.ID
	}
	return f.start(f.startInput(conversationID, requestID))
}

func (f *goalServiceFixture) goalCount(conversationID string) int {
	f.t.Helper()
	goals, err := f.goalRepo.ListByConversation(context.Background(), conversationID)
	if err != nil {
		f.t.Fatal(err)
	}
	return len(goals)
}

func (f *goalServiceFixture) loadGoal(goalID string) *storage.Goal {
	f.t.Helper()
	goal, err := f.goalRepo.Get(context.Background(), goalID)
	if err != nil {
		f.t.Fatal(err)
	}
	return goal
}
