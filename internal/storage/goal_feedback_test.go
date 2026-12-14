package storage

import (
	"context"
	"errors"
	"testing"
)

func TestGoalJudgmentIsAtomicAndRestoresEvidenceRefs(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	c := &Conversation{Title: "review"}
	if err := NewConversationRepo(db).Create(ctx, c); err != nil {
		t.Fatal(err)
	}
	g := &Goal{ConversationID: c.ID, RequestID: "review", Objective: "导出", Status: GoalActive}
	repo := NewGoalRepo(db)
	if err := repo.CreateV2WithCriteria(ctx, g, GoalCriterionSet{Revision: 1, Source: "agent", Items: []GoalCriterionItem{{ID: "a", Text: "报告", Verification: "artifact", Required: true}}}); err != nil {
		t.Fatal(err)
	}
	r := repo.EvidenceRepo()
	e := GoalEvidence{ID: "proof", GoalID: g.ID, CriterionRevision: 1, Kind: "artifact", RefID: "report", RunID: "r"}
	if err := r.AppendEvidence(ctx, e); err != nil {
		t.Fatal(err)
	}
	item := GoalJudgedItem{ID: "a", Status: "satisfied", Reason: "报告已经保存", EvidenceRefs: []string{e.ID}}
	j := GoalJudgment{GoalID: g.ID, CriterionRevision: 1, RunID: "r", Reason: "核对", Decision: "awaiting_review", Items: []GoalJudgedItem{item, {ID: "missing", Status: "pending"}}}
	if err := r.SaveJudgment(ctx, j); !errors.Is(err, ErrNotFound) {
		t.Fatalf("未知标准未回滚: %v", err)
	}
	current, err := r.GetCriterionSet(ctx, g.ID, 1)
	if err != nil || current.Items[0].Status != "pending" || current.Items[0].Verification != "artifact" {
		t.Fatal(current, err)
	}
	got, err := r.LatestJudgment(ctx, g.ID, 1)
	if err != nil || got != nil {
		t.Fatal("判断残留", err)
	}
	j.Items = j.Items[:1]
	if err := r.SaveJudgment(ctx, j); err != nil {
		t.Fatal(err)
	}
	got, err = repo.EvidenceRepo().LatestJudgment(ctx, g.ID, 1)
	if err != nil || len(got.Items) != 1 || got.Items[0].Reason != item.Reason || len(got.Items[0].EvidenceRefs) != 1 || got.Items[0].EvidenceRefs[0] != e.ID {
		t.Fatal(got, err)
	}
	newer, err := r.LatestJudgment(ctx, g.ID, 2)
	if err != nil || newer != nil {
		t.Fatal("跨修订混入", err)
	}
}

func TestGoalManualConfirmationOnlyAdvancesCurrentRevisionOnce(t *testing.T) {
	ctx := t.Context()
	db := newTestDB(t)
	c := &Conversation{Title: "核验"}
	if err := NewConversationRepo(db).Create(ctx, c); err != nil {
		t.Fatal(err)
	}
	g := &Goal{ConversationID: c.ID, RequestID: "manual", Objective: "确认摘要", Status: GoalAwaitingReview}
	goals := NewGoalRepo(db)
	if err := goals.CreateV2WithCriteria(ctx, g, GoalCriterionSet{Revision: 1, Source: "user", Items: []GoalCriterionItem{{ID: "item", Text: "认可", Verification: "manual", Required: true, Status: "unknown"}}}); err != nil {
		t.Fatal(err)
	}
	r := goals.EvidenceRepo()
	if err := r.ConfirmCriterion(ctx, g.ID, 1, "", g.Revision); err == nil {
		t.Fatal("缺少标准标识")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := r.ConfirmCriterion(cancelled, g.ID, 1, "item", g.Revision); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := r.ConfirmCriterion(ctx, g.ID, 1, "other", g.Revision); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- r.ConfirmCriterion(ctx, g.ID, 1, "item", g.Revision) }()
	}
	wins := 0
	for range 2 {
		if err := <-results; err == nil {
			wins++
		} else if !errors.Is(err, ErrGoalConflict) {
			t.Fatal(err)
		}
	}
	got, err := goals.Get(ctx, g.ID)
	if err != nil || wins != 1 || got.Revision != g.Revision+1 {
		t.Fatalf("提交次数 %d，目标 %+v，错误 %v", wins, got, err)
	}
	records, err := r.ListEvidence(ctx, g.ID, 1)
	if err != nil || len(records) != 1 || records[0].Kind != "user_confirmation" {
		t.Fatal(records, err)
	}
}
