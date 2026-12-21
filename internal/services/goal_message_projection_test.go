package services

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/schema"
)

func TestGoalMessageProjectionUsesPersistentRunOrder(t *testing.T) {
	f := newPlanServiceFixture(t, &planServiceModel{})
	ctx := context.Background()
	goal := &storage.Goal{ConversationID: f.conversation.ID, Objective: "整理项目并验证", RequestID: "goal-message-projection", Criterion: "验证通过", Status: storage.GoalActive}
	if err := storage.NewGoalRepo(f.db).CreateV2(ctx, goal); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"【目标】整理项目并验证\n【完成标准】验证通过", "【当前进度】已完成 1 轮。"} {
		if _, err := f.runRepo.Prepare(ctx, storage.PrepareRunInput{
			ConversationID: f.conversation.ID, Source: storage.RunSourceGoal, GoalID: goal.ID,
			Content: content, WorkspaceMode: f.conversation.WorkspaceMode, WorkspacePath: f.conversation.WorkspacePath,
		}); err != nil {
			t.Fatal(err)
		}
	}
	chat := NewChatService(f.engine, storage.NewConversationRepo(f.db), f.msgRepo)
	messages, err := chat.ListMessages(f.conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 4 {
		t.Fatalf("messages = %+v", messages)
	}
	first, second := messages[0], messages[2]
	if first.Role != storage.RoleUser || first.GoalTurn != 1 || first.GoalSystemTurn || first.GoalID != goal.ID {
		t.Fatalf("first goal message = %+v", first)
	}
	if len(first.Parts) != 1 || first.Parts[0].Content != goal.Objective {
		t.Fatalf("first goal input leaked internal instructions: %+v", first.Parts)
	}
	if second.Role != storage.RoleUser || second.GoalTurn != 2 || !second.GoalSystemTurn || second.GoalID != goal.ID {
		t.Fatalf("second goal message = %+v", second)
	}
	if messages[1].GoalTurn != 1 || messages[3].GoalTurn != 2 {
		t.Fatalf("assistant goal turns = %d, %d", messages[1].GoalTurn, messages[3].GoalTurn)
	}
}

func TestGoalCriteriaRunHiddenFromMessageProjection(t *testing.T) {
	f := newGoalServiceFixture(t)
	f.service.goalEngine.SetCriterionPlanner(nil)
	f.model.respond = func(_ context.Context, in []*schema.Message) (*schema.Message, error) {
		last := in[len(in)-1].Content
		if strings.HasPrefix(last, "请为以下目标推导") {
			return schema.AssistantMessage(`{"source":"agent","decision":"clarify","reason":"需要补充范围","items":[{"id":"criterion-1","text":"补充目标范围","required":true,"verification":"manual"}]}`, nil), nil
		}
		return nil, fmt.Errorf("unexpected model input: %s", last)
	}
	goal := f.createGoal(f.conversation.ID, "request-hidden-criteria")
	if goal.Status != storage.GoalBlocked || goal.StopReason != "objective_required" {
		t.Fatalf("goal state = %s / %s", goal.Status, goal.StopReason)
	}
	chat := NewChatService(f.engine, storage.NewConversationRepo(f.db), f.msgRepo)
	messages, err := chat.ListMessages(f.conversation.ID)
	if err != nil || len(messages) != 0 {
		t.Fatalf("internal criteria protocol leaked into messages: %+v, %v", messages, err)
	}
	goals, err := f.service.List(f.conversation.ID)
	if err != nil || len(goals) != 1 || goals[0].Objective != "修复测试并验证" || len(goals[0].Criteria) != 1 {
		t.Fatalf("goal projection lost objective or criteria: %+v, %v", goals, err)
	}
}
