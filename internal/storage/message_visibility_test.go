package storage

import (
	"testing"
)

func TestInternalGoalCriteriaMessagesStayOutOfVisibleConversation(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	conversation := &Conversation{Title: "新会话", ModelID: "p::m", PresetID: "standard"}
	if err := NewConversationRepo(db).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	runs := NewRunRepo(db, testTaskPolicy())
	internal, err := runs.Prepare(ctx, PrepareRunInput{
		ConversationID: conversation.ID, Source: RunSourcePlanGeneration, PresetID: "goal-criteria",
		Content: "内部目标推导提示",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := NewMessageRepo(db).AppendPart(ctx, &MessagePart{MessageID: internal.AssistantMessage.ID, Type: PartText, Content: `{"items":[]}`}); err != nil {
		t.Fatal(err)
	}
	visibleRun, err := runs.Prepare(ctx, PrepareRunInput{
		ConversationID: conversation.ID, Source: RunSourceChat, PresetID: "standard", Content: "可见用户问题",
	})
	if err != nil {
		t.Fatal(err)
	}
	messages := NewMessageRepo(db)
	if err := messages.AppendPart(ctx, &MessagePart{MessageID: visibleRun.AssistantMessage.ID, Type: PartText, Content: "可见助手回答"}); err != nil {
		t.Fatal(err)
	}

	visible, err := messages.ListByConversation(ctx, conversation.ID)
	if err != nil || len(visible) != 2 || visible[0].Parts[0].Content != "可见用户问题" || visible[1].Parts[0].Content != "可见助手回答" {
		t.Fatalf("visible history = %+v, %v", visible, err)
	}
	raw, err := messages.ListByConversationWithInternal(ctx, conversation.ID)
	if err != nil || len(raw) != 4 {
		t.Fatalf("raw audit history = %+v, %v", raw, err)
	}
	projected, err := messages.ListByConversationWithProgress(ctx, conversation.ID)
	if err != nil || len(projected) != 2 || len(projected[0].Parts) != 1 || projected[0].Parts[0].Content != "可见用户问题" ||
		len(projected[1].Parts) != 1 || projected[1].Parts[0].Content != "可见助手回答" {
		t.Fatalf("visible progress history = %+v, %v", projected, err)
	}
	page, err := messages.ListConversationContextEntries(ctx, conversation.ID, "", 0, 10)
	if err != nil || page.Total != 2 || page.Users != 1 || page.Assistants != 1 {
		t.Fatalf("visible context page = %+v, %v", page, err)
	}
	current, err := NewConversationRepo(db).Get(ctx, conversation.ID)
	if err != nil || current.Title != "可见用户问题" {
		t.Fatalf("derived title = %q, %v", current.Title, err)
	}
	if err := runs.Finish(ctx, FinishRunInput{RunID: visibleRun.Run.ID, ConversationID: conversation.ID, AssistantMessageID: visibleRun.AssistantMessage.ID, MessageStatus: StatusDone}); err != nil {
		t.Fatal(err)
	}
	if err := NewSettingsRepo(db).Set(ctx, SettingAITitle, "true"); err != nil {
		t.Fatal(err)
	}
	prompt, ok, err := NewConversationRepo(db).TitleSummaryInput(ctx, conversation.ID, visibleRun.Run.ID)
	if err != nil || !ok || prompt != "可见用户问题" {
		t.Fatalf("title summary input = %q, %t, %v", prompt, ok, err)
	}
	conversations := NewConversationRepo(db)
	search, err := conversations.ListPage(ctx, ConversationPageFilter{Scope: ConversationPageSearch, Query: "内部目标推导提示", Limit: 10})
	if err != nil || len(search.Items) != 0 {
		t.Fatalf("internal prompt leaked into search: %+v, %v", search, err)
	}
	search, err = conversations.ListPage(ctx, ConversationPageFilter{Scope: ConversationPageSearch, Query: "可见用户问题", Limit: 10})
	if err != nil || len(search.Items) != 1 {
		t.Fatalf("visible prompt missing from search: %+v, %v", search, err)
	}
}
