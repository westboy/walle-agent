package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/cloudwego/eino/schema"
	"slices"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/storage"
)

func TestGoalV2EndToEndEvidenceReview(t *testing.T) {
	f := newGoalServiceFixture(t)
	f.service.goalEngine.SetCriterionPlanner(nil)
	f.service.goalEngine.SetEvidenceCollector(agent.NewStorageEvidenceCollector(f.db))
	conv := f.conversation.ID
	f.model.respond = func(ctx context.Context, in []*schema.Message) (*schema.Message, error) {
		reply := func(text string) (*schema.Message, error) { return schema.AssistantMessage(text, nil), nil }
		last := in[len(in)-1].Content
		if strings.HasPrefix(last, "请为以下目标推导") {
			return reply(`{"source":"agent","decision":"start","items":[{"id":"a","text":"测试通过","verification":"auto"},{"id":"b","text":"用户认可","verification":"manual"}]}`)
		}
		if strings.HasPrefix(last, "你是目标验收") {
			_, data, _ := strings.Cut(last, "输入：\n")
			var payload struct {
				Evidence []storage.GoalEvidence `json:"evidence"`
			}
			if err := json.Unmarshal([]byte(data), &payload); err != nil {
				return nil, err
			}
			if len(payload.Evidence) != 1 {
				return nil, fmt.Errorf("收到 %d 项证据", len(payload.Evidence))
			}
			return reply(fmt.Sprintf(`{"decision":"awaiting_review","reason":"请核对","items":[{"id":"a","status":"satisfied","reason":"已验证","evidenceRefs":[%q]},{"id":"b","status":"unknown","reason":"等待人工确认"}]}`, payload.Evidence[0].ID))
		}
		runs, err := f.runRepo.ListByConversation(ctx, conv)
		if err != nil {
			return nil, err
		}
		for _, run := range runs {
			if run.Source != storage.RunSourceGoal {
				continue
			}
			results := storage.NewRunResultRepo(f.db)
			validation := &storage.RunValidation{RunID: run.ID, ItemID: "a", Action: "goal_evidence"}
			if err := results.StartValidation(ctx, validation); err != nil {
				return nil, err
			}
			if err := results.FinishValidation(ctx, validation.ID, storage.ValidationPassed, nil, "checkout suite passed"); err != nil {
				return nil, err
			}
			return reply("交付报告")
		}
		return nil, fmt.Errorf("没有目标 Run")
	}
	goal := f.createGoal(conv, "request-e2e")
	current := waitGoalStatus(t, f, goal.ID, storage.GoalAwaitingReview)
	waitGoalLoopStopped(t, f, goal.ID)
	items, err := f.service.List(conv)
	if err != nil || len(items) != 1 || len(items[0].Criteria) != 2 {
		t.Fatalf("%+v %v", items, err)
	}
	first := items[0].Criteria[0]
	if !slices.Equal(items[0].AllowedActions, []string{"review", "resume"}) || first.Reason != "已验证" || len(first.Evidence) != 1 || first.Evidence[0].Kind != "run_verification" || items[0].Criteria[1].Verification != "manual" {
		t.Fatalf("验收明细错误: %+v", items)
	}
	if err := f.service.Confirm(conv, goal.ID, current.Revision); err == nil {
		t.Fatal("未核验就完成")
	}
	if err := f.service.ConfirmCriterion(conv, goal.ID, "b", current.Revision); err != nil {
		t.Fatal(err)
	}
	items, err = f.service.List(conv)
	if err != nil || !slices.Equal(items[0].AllowedActions, []string{"confirm", "resume"}) {
		t.Fatalf("核验后未开放确认: %+v %v", items, err)
	}
	if err := f.service.Confirm(conv, goal.ID, items[0].Revision); err != nil {
		t.Fatal(err)
	}
	completed := waitGoalStatus(t, f, goal.ID, storage.GoalCompleted)
	if completed.StopReason != "" || f.model.callCount() != 3 {
		t.Fatalf("验收后又调用模型或保留停因: %s %d", completed.StopReason, f.model.callCount())
	}
}

func TestGoalV1RemainsReadableAlongsideV2(t *testing.T) {
	ctx := context.Background()
	fixture := newGoalServiceFixture(t)
	legacy := &storage.Goal{ConversationID: fixture.conversation.ID, Objective: "旧目标", Criterion: "旧标准", Status: storage.GoalPaused}
	if err := fixture.goalRepo.Create(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	goals, err := fixture.service.List(fixture.conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(goals) != 1 || goals[0].SchemaVersion != 1 || goals[0].Criterion != "旧标准" || len(goals[0].Criteria) != 1 || goals[0].Criteria[0].Text != "旧标准" {
		t.Fatalf("legacy goal projection = %+v", goals)
	}
}

func TestGoalDuplicateRequestCreatesOneRun(t *testing.T) {
	ctx := context.Background()
	fixture := newGoalServiceFixture(t)
	input := fixture.startInput(fixture.conversation.ID, "request-duplicate")
	first := fixture.start(input)
	second := fixture.start(input)
	if first.ID != second.ID {
		t.Fatalf("duplicate request ids = %s / %s", first.ID, second.ID)
	}
	runID := waitGoalRun(t, fixture, first.ID)
	var count int
	if err := fixture.db.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE goal_id = ?`, first.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 || runID == "" {
		t.Fatalf("duplicate request runs = %d, run id = %s", count, runID)
	}
}

func waitGoalRun(t *testing.T, fixture *goalServiceFixture, goalID string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var runID string
		err := fixture.db.SQL.QueryRowContext(context.Background(), `SELECT id FROM runs WHERE goal_id = ? ORDER BY created_at DESC LIMIT 1`, goalID).Scan(&runID)
		if err == nil && runID != "" {
			return runID
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goal %s did not create a run", goalID)
	return ""
}

func waitGoalStatus(t *testing.T, fixture *goalServiceFixture, goalID, status string) *storage.Goal {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		goal, err := fixture.goalRepo.Get(context.Background(), goalID)
		if err == nil && goal.Status == status {
			return goal
		}
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goal %s did not reach %s", goalID, status)
	return nil
}
