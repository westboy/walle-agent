package storage

import (
	"context"
	"errors"
	"testing"
)

func TestGoalEvidenceRepoPersistsCriteriaAndEvidence(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversation := &Conversation{Title: "evidence-conversation"}
	if err := NewConversationRepo(db).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	goal := &Goal{ConversationID: conversation.ID, Objective: "证据目标", Status: GoalActive, RequestID: "request-evidence"}
	if err := NewGoalRepo(db).CreateV2(ctx, goal); err != nil {
		t.Fatal(err)
	}
	repo := NewGoalEvidenceRepo(db)
	set := GoalCriterionSet{
		GoalID: goal.ID, Revision: 1, Source: "user", ConfirmedByUser: true,
		Items: []GoalCriterionItem{{ID: "criterion-1", Text: "测试通过", Required: true, Status: "pending"}},
	}
	if err := repo.SaveCriterionSet(ctx, set); err != nil {
		t.Fatal(err)
	}
	items, err := repo.ListCriteria(ctx, goal.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Text != "测试通过" || !items[0].Required || items[0].Status != "pending" {
		t.Fatalf("criteria = %+v", items)
	}
	evidence := GoalEvidence{
		ID: "evidence-1", GoalID: goal.ID, CriterionID: "criterion-1", CriterionRevision: 1,
		Kind: "run_verification", RefID: "validation-1", RunID: "run-1", Revision: 1, Summary: "测试套件通过",
	}
	if err := repo.AppendEvidence(ctx, evidence); err != nil {
		t.Fatal(err)
	}
	if err := repo.AppendEvidence(ctx, evidence); err != nil {
		t.Fatalf("duplicate evidence should be idempotent: %v", err)
	}
	evidenceList, err := repo.ListEvidence(ctx, goal.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(evidenceList) != 1 || evidenceList[0].ID != evidence.ID || evidenceList[0].RunID != "run-1" {
		t.Fatalf("evidence = %+v", evidenceList)
	}
	judgment := GoalJudgment{GoalID: goal.ID, CriterionRevision: 1, RunID: "run-1", Decision: "continue", Reason: "等待更多证据"}
	if err := repo.SaveJudgment(ctx, judgment); err != nil {
		t.Fatal(err)
	}
	judgment.Decision = "awaiting_review"
	judgment.Reason = "需要人工确认"
	if err := repo.SaveJudgment(ctx, judgment); err != nil {
		t.Fatalf("save updated judgment: %v", err)
	}
}

func TestGoalEvidenceRepoOrdersEvidenceAndRejectsUnknownCriterion(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversation := &Conversation{Title: "evidence-order-conversation"}
	if err := NewConversationRepo(db).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	goal := &Goal{ConversationID: conversation.ID, Objective: "证据顺序", Status: GoalActive, RequestID: "request-order"}
	if err := NewGoalRepo(db).CreateV2(ctx, goal); err != nil {
		t.Fatal(err)
	}
	repo := NewGoalEvidenceRepo(db)
	if err := repo.SaveCriterionSet(ctx, GoalCriterionSet{GoalID: goal.ID, Revision: 1, Source: "agent", Items: []GoalCriterionItem{
		{ID: "criterion-b", Text: "B", Required: true, Status: "pending"},
		{ID: "criterion-a", Text: "A", Required: true, Status: "pending"},
	}}); err != nil {
		t.Fatal(err)
	}
	for _, evidence := range []GoalEvidence{
		{ID: "evidence-b", GoalID: goal.ID, CriterionID: "criterion-b", CriterionRevision: 1, Kind: "file", RefID: "file-b"},
		{ID: "evidence-a", GoalID: goal.ID, CriterionID: "criterion-a", CriterionRevision: 1, Kind: "file", RefID: "file-a"},
	} {
		if err := repo.AppendEvidence(ctx, evidence); err != nil {
			t.Fatal(err)
		}
	}
	items, err := repo.ListCriteria(ctx, goal.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID != "criterion-a" || items[1].ID != "criterion-b" {
		t.Fatalf("criteria order = %+v", items)
	}
	evidenceList, err := repo.ListEvidence(ctx, goal.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(evidenceList) != 2 || evidenceList[0].CriterionID != "criterion-a" || evidenceList[1].CriterionID != "criterion-b" {
		t.Fatalf("evidence order = %+v", evidenceList)
	}
	err = repo.AppendEvidence(ctx, GoalEvidence{ID: "orphan", GoalID: goal.ID, CriterionID: "missing", CriterionRevision: 1, Kind: "file", RefID: "file"})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown criterion error = %v", err)
	}
}
