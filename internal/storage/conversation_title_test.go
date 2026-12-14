package storage

import (
	"strings"
	"testing"
)

func TestTitleSummaryHandlesNonTextTurnAndConcurrentChanges(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	convs, settings := NewConversationRepo(db), NewSettingsRepo(db)
	runs := NewRunRepo(db, testTaskPolicy())
	c := &Conversation{Title: "新对话", ModelID: "p::m"}
	if err := convs.Create(ctx, c); err != nil {
		t.Fatal(err)
	}
	turn, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: c.ID, Source: RunSourceChat, Content: ""})
	if err != nil {
		t.Fatal(err)
	}
	if err := runs.Finish(ctx, FinishRunInput{ConversationID: c.ID, RunID: turn.Run.ID, AssistantMessageID: turn.AssistantMessage.ID, MessageStatus: StatusDone}); err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(ctx, "chat.aiTitle", "true"); err != nil {
		t.Fatal(err)
	}
	if prompt, ok, err := convs.TitleSummaryInput(ctx, c.ID, turn.Run.ID); err != nil || !ok || prompt != "" {
		t.Fatalf("non-text turn: %q %t %v", prompt, ok, err)
	}
	if err := settings.Set(ctx, "chat.aiTitle", "false"); err != nil {
		t.Fatal(err)
	}
	if ok, err := convs.SaveSummaryTitle(ctx, c.ID, "迟到标题"); err != nil || ok {
		t.Fatalf("disabled: %v %v", ok, err)
	}
	if err := settings.Set(ctx, "chat.aiTitle", "true"); err != nil {
		t.Fatal(err)
	}
	if err := convs.Rename(ctx, c.ID, "手动保留"); err != nil {
		t.Fatal(err)
	}
	if ok, err := convs.SaveSummaryTitle(ctx, c.ID, "迟到标题"); err != nil || ok {
		t.Fatalf("manual: %v %v", ok, err)
	}
	if got, err := convs.Get(ctx, c.ID); err != nil || got.Title != "手动保留" {
		t.Fatal(got, err)
	}
}

func TestConversationTitlesUseFirstRequestAndRespectRenames(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	convs, msgs := NewConversationRepo(db), NewMessageRepo(db)
	add := func(c *Conversation, role, status, content string) {
		t.Helper()
		msg := &Message{ConversationID: c.ID, Role: role, Status: status}
		if err := msgs.Create(ctx, msg); err != nil {
			t.Fatal(err)
		}
		if err := msgs.AppendPart(ctx, &MessagePart{MessageID: msg.ID, Type: PartText, Content: content}); err != nil {
			t.Fatal(err)
		}
	}
	title := func(c *Conversation, want string) {
		t.Helper()
		got, err := convs.Get(ctx, c.ID)
		if err != nil || got.Title != want {
			t.Fatalf("Get = %+v, %v; want %q", got, err, want)
		}
		all, err := convs.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range all {
			if row.ID == c.ID {
				if row.Title != want {
					t.Fatalf("List = %q, want %q", row.Title, want)
				}
				return
			}
		}
		t.Fatal("missing conversation")
	}
	for _, name := range []string{"新对话", "新会话", ""} {
		c := &Conversation{Title: name, ModelID: "p::m"}
		if err := convs.Create(ctx, c); err != nil {
			t.Fatal(err)
		}
		title(c, name)
		add(c, RoleAssistant, StatusDone, "欢迎")
		add(c, RoleUser, StatusDone, "  \r\n  梳理当前项目  \r\n更多细节")
		title(c, "梳理当前项目")
		add(c, RoleAssistant, StatusError, "执行失败")
		add(c, RoleUser, StatusDone, "换个标题")
		title(c, "梳理当前项目")
		if err := convs.Rename(ctx, c.ID, "我的项目笔记"); err != nil {
			t.Fatal(err)
		}
		title(c, "我的项目笔记")
	}
	c := &Conversation{Title: "新对话", ModelID: "p::m"}
	if err := convs.Create(ctx, c); err != nil {
		t.Fatal(err)
	}
	prefix := strings.Repeat("中", 29) + "🌏"
	add(c, RoleUser, StatusDone, prefix+"额外内容")
	title(c, prefix+"…")
	if err := NewGoalRepo(db).Create(ctx, &Goal{ConversationID: c.ID, Objective: "后来创建的目标"}); err != nil {
		t.Fatal(err)
	}
	title(c, prefix+"…")
	goal := &Conversation{Title: "新对话", ModelID: "p::m"}
	if err := convs.Create(ctx, goal); err != nil {
		t.Fatal(err)
	}
	if err := NewGoalRepo(db).Create(ctx, &Goal{ConversationID: goal.ID, Objective: "整理测试用例"}); err != nil {
		t.Fatal(err)
	}
	title(goal, "整理测试用例")
	add(goal, RoleUser, StatusDone, "【目标】整理测试用例\n【完成标准】...")
	title(goal, "整理测试用例")
}
