package services

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"walle-agent/internal/storage"
)

func TestConversationProgressShowsOnlyAuthorizedBatchDiagnostics(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	runs := storage.NewRunRepo(db, testTaskPolicy())
	traces := storage.NewTrajectoryRepo(db)
	conversation, other := &storage.Conversation{Title: "批次"}, &storage.Conversation{Title: "另一会话"}
	for _, item := range []*storage.Conversation{conversation, other} {
		if err := conversations.Create(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	record, err := runs.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: conversation.ID, Content: "测试正文与工具", ProgressVersion: storage.ProgressVersionOrdered,
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := storage.ProgressOwner{ConversationID: conversation.ID, RunID: record.Run.ID, MessageID: record.AssistantMessage.ID}
	if _, err := messages.RegisterProgressBatch(ctx, owner, storage.RegisterProgressBatchInput{
		BatchID:  "batch-in",
		TextTail: &storage.ProgressTextInput{PartID: "segment-one", Text: "正在核对。"},
		Calls: []storage.ProgressCallInput{
			{ID: "stable-one", UpstreamID: "provider-one", Name: "file_read"},
			{ID: "unavailable", UpstreamID: "provider-unknown", Name: "unknown_tool", State: storage.ProgressCallNotExecuted, Reason: storage.ProgressReasonInvalidRequest},
			{ID: "stable-ambiguous", UpstreamID: "provider-ambiguous", Name: "file_read"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := messages.RegisterProgressBatch(ctx, owner, storage.RegisterProgressBatchInput{
		BatchID: "batch-out",
		Calls: []storage.ProgressCallInput{
			{ID: "stable-two", UpstreamID: "provider-two", Name: "dir_list"},
			{ID: "stable-ambiguous-two", UpstreamID: "provider-ambiguous", Name: "dir_list"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	for index, upstream := range []string{"provider-one", "provider-two", "provider-ambiguous", "provider-unknown"} {
		payload, err := json.Marshal(map[string]string{"toolCallId": upstream, "output": "仅诊断可见-" + upstream})
		if err != nil {
			t.Fatal(err)
		}
		if err := traces.Append(ctx, &storage.RunEvent{
			RunID: owner.RunID, Seq: int64(index + 1), Type: "tool_result", Payload: payload,
		}); err != nil {
			t.Fatal(err)
		}
	}
	chat := NewChatService(nil, conversations, messages)
	list, err := chat.ListMessages(conversation.ID)
	if err != nil || len(list) != 2 || list[1].Progress == nil || len(list[1].Progress.Parts) != 3 {
		t.Fatalf("conversation progress list = %+v, %v", list, err)
	}
	snapshot, err := chat.GetMessageProgress(conversation.ID, owner.RunID, owner.MessageID)
	if err != nil || snapshot.Parts[0].Text != "正在核对。" || snapshot.Parts[1].Kind != "tools" || snapshot.Revision != list[1].Progress.Revision {
		t.Fatalf("progress snapshot = %+v, %v", snapshot, err)
	}
	payload, err := json.Marshal(snapshot)
	if err != nil || strings.Contains(string(payload), "provider-one") || strings.Contains(string(payload), "仅诊断可见") {
		t.Fatalf("safe snapshot exposed diagnostic-only fields: %s, %v", payload, err)
	}
	results := NewRunResultService(runs, nil, nil, messages, traces, nil, nil)
	details, err := results.GetProgressToolDetails(conversation.ID, owner.RunID, owner.MessageID, "batch-in")
	if err != nil || len(details) != 1 || details[0].CallID != "stable-one" || details[0].Output != "仅诊断可见-provider-one" {
		t.Fatalf("batch detail = %+v, %v", details, err)
	}
	if _, err := results.GetProgressToolDetails(other.ID, owner.RunID, owner.MessageID, "batch-in"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("cross-conversation detail returned %v", err)
	}
	if _, err := chat.GetMessageProgress(conversation.ID, owner.RunID, record.UserMessage.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("non-assistant progress query returned %v", err)
	}
}

func TestConversationProgressDetailsUseInternalCallIdentity(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	runs := storage.NewRunRepo(db, testTaskPolicy())
	traces := storage.NewTrajectoryRepo(db)
	conversation := &storage.Conversation{Title: "内部调用身份"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	record, err := runs.Prepare(ctx, storage.PrepareRunInput{ConversationID: conversation.ID, Content: "复用供应商 ID", ProgressVersion: storage.ProgressVersionOrdered})
	if err != nil {
		t.Fatal(err)
	}
	owner := storage.ProgressOwner{ConversationID: conversation.ID, RunID: record.Run.ID, MessageID: record.AssistantMessage.ID}
	for index, id := range []string{"internal-a", "internal-b"} {
		if _, err := messages.RegisterProgressBatch(ctx, owner, storage.RegisterProgressBatchInput{
			BatchID: "batch-" + id,
			Calls:   []storage.ProgressCallInput{{ID: id, UpstreamID: "same-upstream", Name: "file_read"}},
		}); err != nil {
			t.Fatal(err)
		}
		payload, err := json.Marshal(map[string]string{"toolCallId": "same-upstream", "internalCallId": id, "output": "output-" + id})
		if err != nil {
			t.Fatal(err)
		}
		if err := traces.Append(ctx, &storage.RunEvent{RunID: owner.RunID, Seq: int64(index + 1), Type: "tool_result", Payload: payload}); err != nil {
			t.Fatal(err)
		}
	}
	results := NewRunResultService(runs, nil, nil, messages, traces, nil, nil)
	for _, id := range []string{"internal-a", "internal-b"} {
		details, err := results.GetProgressToolDetails(conversation.ID, owner.RunID, owner.MessageID, "batch-"+id)
		if err != nil || len(details) != 1 || details[0].CallID != id || details[0].Output != "output-"+id {
			t.Fatalf("details for %s = %+v, %v", id, details, err)
		}
	}
}
