package agent

import (
	"context"
	"strings"
	"testing"
	"walle-agent/internal/plan"
	"walle-agent/internal/storage"
)

func TestReviewManualAndAutomaticCriteria(t *testing.T) {
	p, err := parseCriterionPlan(`{"source":"agent","decision":"start","items":[{"id":"auto","text":"生成报告","verification":"artifact"},{"id":"manual","text":"用户满意","verification":"manual"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	report := storage.GoalEvidence{ID: "report", Kind: "artifact", RefID: "artifact-1"}
	input := JudgeInput{Criteria: p.Items, Evidence: EvidenceSnapshot{Evidence: []storage.GoalEvidence{report}}}
	for _, test := range []struct{ name, autoRef, manualStatus, decision, manualResult string }{
		{"人工核验", "report", "unknown", "awaiting_review", "unknown"},
		{"模型不能代签", "report", "satisfied", "awaiting_review", "unknown"},
		{"缺少自动证据", "missing", "unknown", "continue", "unknown"},
		{"还有工作", "report", "pending", "continue", "pending"},
	} {
		t.Run(test.name, func(t *testing.T) {
			judge := EvidenceJudge{model: fakeJudgeModel{result: JudgeResult{Decision: "awaiting_review", Items: []JudgedCriterion{
				{ID: "auto", Status: "satisfied", EvidenceRefs: []string{test.autoRef}},
				{ID: "manual", Status: test.manualStatus, EvidenceRefs: []string{"report"}},
			}}}}
			got, err := judge.Judge(context.Background(), input)
			if err != nil || got.Decision != test.decision || got.Items[1].Status != test.manualResult {
				t.Fatalf("decision=%+v, err=%v", got, err)
			}
		})
	}
}

func TestJudgePromotesReadyCriteriaToReview(t *testing.T) {
	for _, test := range []struct {
		name         string
		verification string
		status       string
	}{
		{name: "manual unknown", verification: "manual", status: "unknown"},
		{name: "automatic satisfied", verification: "auto", status: "satisfied"},
	} {
		t.Run(test.name, func(t *testing.T) {
			evidence := []storage.GoalEvidence{{ID: "proof", Kind: "run_verification", RefID: "validation:passed"}}
			judge := EvidenceJudge{
				collector: fakeCollector{snapshot: EvidenceSnapshot{Evidence: evidence}},
				model: fakeJudgeModel{result: JudgeResult{Decision: "continue", Items: []JudgedCriterion{{
					ID: "criterion-1", Status: test.status, EvidenceRefs: []string{"proof"},
				}}}},
			}
			got, err := judge.Judge(context.Background(), JudgeInput{
				Criteria: []storage.GoalCriterionItem{{ID: "criterion-1", Required: true, Verification: test.verification}},
				Evidence: EvidenceSnapshot{Evidence: evidence},
			})
			if err != nil || got.Decision != "awaiting_review" {
				t.Fatalf("ready criteria kept running: %+v, %v", got, err)
			}
		})
	}
}

func TestGoalDecisionAfterExecution(t *testing.T) {
	for _, tc := range []struct {
		status string
		reason storage.RunStopReason
		want   string
	}{
		{storage.StatusDone, "", ""},
		{storage.StatusCancelled, "", storage.GoalPaused},
		{storage.StatusError, storage.RunStopTemporaryFailure, storage.GoalPaused},
		{storage.StatusError, storage.RunStopIterationLimit, storage.GoalPaused},
		{storage.StatusError, storage.RunStopNoProgress, storage.GoalPaused},
		{storage.StatusError, storage.RunStopUnknownEffect, storage.GoalBlocked},
		{storage.StatusError, storage.RunStopScopeChanged, storage.GoalBlocked},
		{storage.StatusError, "", storage.GoalFailed},
	} {
		status, _ := goalStopAfterExecution(RunResult{Status: tc.status, StopReason: tc.reason}, true)
		if status != tc.want {
			t.Errorf("result=%+v got %s", tc, status)
		}
	}
}

func TestCriterionInputChecks(t *testing.T) {
	for _, invalid := range []string{
		`{"source":"agent","decision":"start","items":[{"text":"x","required":false}]}`,
		`{"source":"agent","decision":"start","items":[{"text":"x","verification":"other"}]}`,
		`{"source":"agent","decision":"start","items":[{"id":"a","text":"x"},{"id":" a ","text":"y"}]}`,
		`{"source":"agent","decision":"start","items":[{"text":" "}]}`,
		`{"source":"agent","decision":"start","items":[]}`,
		`{"source":"wrong","decision":"start","items":[{"text":"x"}]}`,
	} {
		if _, err := parseCriterionPlan(invalid); err == nil {
			t.Errorf("非法标准通过 %s", invalid)
		}
	}
	for _, mode := range []string{"auto", "semantic", "manual", "artifact"} {
		draft := []storage.GoalCriterionItem{{ID: "a", Text: "可验收", Verification: mode, Required: true}}
		if _, err := normalizeStorageCriteria(draft); err != nil {
			t.Fatal(err)
		}
	}
}

func TestJudgeWillNotCountAFailedCheckAsSuccess(t *testing.T) {
	for _, status := range []string{"failed", "cancelled", "unknown", "not_run"} {
		t.Run(status, func(t *testing.T) {
			judge := EvidenceJudge{model: fakeJudgeModel{result: JudgeResult{Decision: "awaiting_review", Items: []JudgedCriterion{{ID: "a", Status: "satisfied", EvidenceRefs: []string{"v"}}}}}}
			result, err := judge.Judge(t.Context(), JudgeInput{Criteria: []storage.GoalCriterionItem{{ID: "a", Required: true, Verification: "auto"}}, Evidence: EvidenceSnapshot{Evidence: []storage.GoalEvidence{{ID: "v", Kind: "run_verification", RefID: "validation:" + status}}}})
			if err != nil || result.Decision != "continue" || result.Items[0].Status == "satisfied" {
				t.Fatalf("不应视为成功: %+v (%v)", result, err)
			}
		})
	}
}

func TestGoalActionsGuardAllRequiredCriteria(t *testing.T) {
	goal := storage.Goal{SchemaVersion: 2, Status: storage.GoalAwaitingReview}
	for _, tc := range []struct {
		status   string
		required bool
		want     string
	}{
		{"unknown", true, "review"}, {"satisfied", true, "confirm"}, {"pending", true, "resume"}, {"unknown", false, "confirm"},
	} {
		items := []storage.GoalCriterionItem{{Status: "satisfied", Required: true}, {Status: tc.status, Required: tc.required}}
		if got := GoalActions(&goal, items); len(got) == 0 || got[0] != tc.want {
			t.Fatalf("%+v: %v", tc, got)
		}
	}
	goal.Status = storage.GoalBlocked
	goal.StopReason = "unknown_effect"
	if err := CheckGoalResume(&goal); err == nil {
		t.Fatal("未知操作不应直接继续")
	}
	goal.Status = storage.GoalCompleted
	if len(GoalActions(&goal, nil)) != 0 {
		t.Fatal("完成后不应继续")
	}
}

func TestGoalFeedbackUsesLatestCurrentRevision(t *testing.T) {
	g, repo, c, _ := setupCriterionGoalEngine(t)
	goal := &storage.Goal{ConversationID: c.ID, RequestID: "feedback", Objective: "完善报告", Criterion: "覆盖风险", Status: storage.GoalPaused}
	ctx := t.Context()
	if err := repo.CreateV2WithCriteria(ctx, goal, storage.GoalCriterionSet{Revision: 1, Source: "agent", Items: []storage.GoalCriterionItem{{ID: "item-1", Text: "覆盖风险", Required: true}}}); err != nil {
		t.Fatal(err)
	}
	j := storage.GoalJudgment{GoalID: goal.ID, CriterionRevision: 1, RunID: "r", Decision: "continue", Reason: "内容缺失", Items: []storage.GoalJudgedItem{{ID: "item-1", Status: "pending", Reason: "补充失败重试策略"}}}
	if err := repo.EvidenceRepo().SaveJudgment(ctx, j); err != nil {
		t.Fatal(err)
	}
	progress := map[string]any{"turn": 1}
	prompt, err := g.buildTurnInput(ctx, goal, progress)
	if err != nil || !strings.Contains(prompt, "补充失败重试策略") || !strings.Contains(prompt, "覆盖风险") {
		t.Fatalf("未说明差距 %q %v", prompt, err)
	}
	goal.CriterionRevision = 2
	prompt, err = g.buildTurnInput(ctx, goal, progress)
	if err != nil || strings.Contains(prompt, "补充失败重试策略") {
		t.Fatalf("混入旧标准 %q %v", prompt, err)
	}
}
func TestGoalPlannerUsesOnlyCriterionOutputFormat(t *testing.T) {
	engine := &Engine{}
	preset, err := engine.applyPlanMode(&Preset{ID: "goal-criteria", SystemPrompt: criterionOutputInstruction, Tools: []string{"*"}}, RunOptions{PlanMode: true, WorkspaceBound: true, Workspace: t.TempDir()})
	if err != nil || strings.Contains(preset.SystemPrompt, plan.StructuredOutputInstruction) || !strings.Contains(preset.SystemPrompt, criterionOutputInstruction) || len(preset.Tools) != 4 || !strings.Contains(strings.Join(preset.Tools, ","), "project_map") {
		t.Fatalf("混合了两种输出格式或超出只读范围: %+v %v", preset, err)
	}
}
