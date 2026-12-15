package services

import (
	"context"
	"testing"
	"walle-agent/internal/agent"
	"walle-agent/internal/storage"
)

func TestGoalRequiresDecisionBeforeAnotherRun(t *testing.T) {
	for _, decision := range []agent.CriterionDecision{agent.CriterionDecisionClarify, agent.CriterionDecisionConfirm} {
		t.Run(string(decision), func(t *testing.T) {
			f := newGoalServiceFixture(t)
			f.service.goalEngine.SetCriterionPlanner(agent.CriterionPlannerFunc(func(context.Context, string) (agent.CriterionPlan, error) {
				return agent.CriterionPlan{Decision: decision, Source: "agent", Reason: "请确认范围", Items: []storage.GoalCriterionItem{{ID: "preview", Text: "交付预览", Required: true}}}, nil
			}))
			conv := f.conversation.ID
			g := f.createGoal(conv, "decision")
			reject := func() {
				t.Helper()
				if err := f.service.Resume(conv, g.ID); err == nil {
					_ = f.service.Cancel(conv, g.ID)
					waitGoalLoopStopped(t, f, g.ID)
					t.Fatal("未完成澄清或确认就能恢复")
				}
				if f.model.callCount() != 0 {
					t.Fatal("等待期间产生了模型调用")
				}
			}
			reject()
			if err := f.service.UpdateBudget(conv, g.ID, g.Revision, GoalBudgetInput{MaxTurns: 4, MaxTokens: 9000, MaxActiveDurationMin: 8}); err == nil {
				g.Revision = f.loadGoal(g.ID).Revision
				reject()
			}
			if decision == agent.CriterionDecisionClarify {
				if err := f.service.ConfirmCriteria(conv, g.ID, g.Revision); err == nil {
					t.Fatal("澄清前不能直接确认")
				}
				if err := f.service.UpdateObjective(conv, g.ID, g.Revision, g.Objective); err == nil {
					t.Fatal("原文不构成澄清")
				}
				if err := f.service.UpdateObjective(conv, g.ID, g.Revision, "交付可预览的 Markdown 文档"); err != nil {
					t.Fatal(err)
				}
				g.Revision = f.loadGoal(g.ID).Revision
				reject()
			}
			if err := f.service.ConfirmCriteria(conv, g.ID, g.Revision); err != nil {
				t.Fatal(err)
			}
			if f.model.callCount() != 0 {
				t.Fatal("确认标准不自动执行")
			}
			if err := f.service.Resume(conv, g.ID); err != nil {
				t.Fatal(err)
			}
			waitGoalRun(t, f, g.ID)
			if err := f.service.Cancel(conv, g.ID); err != nil {
				t.Fatal(err)
			}
			waitGoalLoopStopped(t, f, g.ID)
		})
	}
}

func TestGoalDecisionIncludesOnlyReferencedGeneralEvidence(t *testing.T) {
	items := []storage.GoalCriterionItem{{ID: "a", Text: "报告", Required: true, Verification: "artifact", Status: "satisfied"}}
	judgment := storage.GoalJudgment{Items: []storage.GoalJudgedItem{{ID: "a", Status: "satisfied", EvidenceRefs: []string{"selected"}, Reason: "已保存报告"}}}
	evidence := []storage.GoalEvidence{{ID: "other", Kind: "file"}, {ID: "selected", Kind: "artifact", Summary: "artifact-1", Revision: 3}, {ID: "user", Kind: "user_confirmation", CriterionID: "a"}}
	got := projectGoalCriteria(nil, items, evidence, &judgment)
	if len(got) != 1 || got[0].Reason != "已保存报告" || len(got[0].Evidence) != 2 || got[0].Evidence[0].Summary != "artifact-1" || got[0].Evidence[0].Revision != 3 {
		t.Fatal(got)
	}
}

func TestGoalEditStopsActiveWorkerAndPreservesBudget(t *testing.T) {
	f := newGoalServiceFixture(t)
	g := f.createGoal(f.conversation.ID, "active-edit")
	waitGoalRun(t, f, g.ID)
	in := GoalBudgetInput{MaxTurns: 4, MaxTokens: 8500, MaxActiveDurationMin: 15}
	if err := f.service.UpdateBudget(g.ConversationID, g.ID, g.Revision, in); err != nil {
		t.Fatal(err)
	}
	waitGoalLoopStopped(t, f, g.ID)
	stopped := f.loadGoal(g.ID)
	if stopped.Status != storage.GoalPaused || stopped.ActiveStartedAt != nil {
		t.Fatalf("修改后仍在计时: %+v", stopped)
	}
	if err := f.service.UpdateCriteria(g.ConversationID, g.ID, stopped.Revision, []GoalCriterionDTO{{ID: "a", Text: "任选"}}); err == nil {
		t.Fatal("至少需要一个必需标准")
	}
}

func TestGoalReviewCannotFinishBeforeRequiredItem(t *testing.T) {
	f := newGoalServiceFixture(t)
	conv := f.conversation.ID
	goal := f.createGoal(conv, "review")
	if err := f.service.Pause(conv, goal.ID); err != nil {
		t.Fatal(err)
	}
	waitGoalLoopStopped(t, f, goal.ID)
	repo := f.goalRepo.EvidenceRepo()
	if err := f.goalRepo.UpdateStatus(t.Context(), goal.ID, storage.GoalAwaitingReview); err != nil {
		t.Fatal(err)
	}
	rev := f.loadGoal(goal.ID).Revision
	if err := f.service.Confirm(conv, goal.ID, rev); err == nil {
		t.Fatal("待完成必需项被整体确认")
	}
	set, err := repo.GetCriterionSet(t.Context(), goal.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	set.Items[0].Status = "unknown"
	set.Items[0].Verification = "manual"
	if err := repo.SaveCriterionSet(t.Context(), *set); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Confirm(conv, goal.ID, rev); err == nil {
		t.Fatal("未核验必需项被整体确认")
	}
	if err := f.service.ConfirmCriterion(conv, goal.ID, "criterion-1", rev); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Confirm(conv, goal.ID, rev); err == nil {
		t.Fatal("旧修订不能确认")
	}
	if err := f.service.Confirm(conv, goal.ID, rev+1); err != nil {
		t.Fatal(err)
	}
	if f.loadGoal(goal.ID).Status != storage.GoalCompleted {
		t.Fatal("确认后未完成")
	}
}

func TestGoalBudgetDefaultsToUnlimitedAndCanBeCleared(t *testing.T) {
	f := newGoalServiceFixture(t)
	start := f.startInput(f.conversation.ID, "optional-budget")
	start.MaxTurns, start.MaxTokens, start.MaxActiveDurationMin = 0, 0, 0
	g := f.start(start)
	if g.MaxTurns != 0 || g.MaxTokens != 0 || g.MaxActiveDurationMin != 0 {
		t.Fatalf("unexpected default budget: %+v", g)
	}
	for _, in := range []GoalBudgetInput{{MaxTurns: 5}, {MaxTokens: 15000}, {MaxActiveDurationMin: 12}, {}} {
		current := f.loadGoal(g.ID)
		if err := f.service.UpdateBudget(g.ConversationID, g.ID, current.Revision, in); err != nil {
			t.Fatal(err)
		}
		waitGoalLoopStopped(t, f, g.ID)
		saved := f.loadGoal(g.ID)
		b := agent.DecodeGoalBudget(saved.BudgetJSON)
		if saved.Status != storage.GoalPaused || b.MaxTurns != in.MaxTurns || b.MaxTokens != in.MaxTokens || b.MaxActiveDurationMs != int64(in.MaxActiveDurationMin)*60000 {
			t.Fatalf("budget round trip: %+v -> %+v", in, b)
		}
	}
	for _, in := range []GoalBudgetInput{{MaxTurns: -1}, {MaxTokens: -1}, {MaxActiveDurationMin: -1}} {
		if err := f.service.UpdateBudget(g.ConversationID, g.ID, f.loadGoal(g.ID).Revision, in); err == nil {
			t.Fatalf("accepted negative budget: %+v", in)
		}
	}
}
