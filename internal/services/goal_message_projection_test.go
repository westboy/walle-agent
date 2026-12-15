package services

import (
	"context"
	"testing"

	"walle-agent/internal/storage"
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
