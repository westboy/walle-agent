package services

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"walle-agent/internal/storage"
)

func TestRunResultServiceGetRunSubagentsUsesBatchSnapshot(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	runs := storage.NewRunRepo(db, testTaskPolicy())
	traces := storage.NewTrajectoryRepo(db)
	parentConversation := &storage.Conversation{Title: "父会话"}
	otherConversation := &storage.Conversation{Title: "其他会话"}
	childConversation := &storage.Conversation{Title: "子会话"}
	for _, conversation := range []*storage.Conversation{parentConversation, otherConversation, childConversation} {
		if err := conversations.Create(ctx, conversation); err != nil {
			t.Fatal(err)
		}
	}
	firstParent, err := runs.Prepare(ctx, storage.PrepareRunInput{ConversationID: parentConversation.ID, Content: "第一轮"})
	if err != nil {
		t.Fatal(err)
	}
	secondParent, err := runs.Prepare(ctx, storage.PrepareRunInput{ConversationID: parentConversation.ID, Content: "第二轮"})
	if err != nil {
		t.Fatal(err)
	}
	otherParent, err := runs.Prepare(ctx, storage.PrepareRunInput{ConversationID: otherConversation.ID, Content: "其他会话"})
	if err != nil {
		t.Fatal(err)
	}
	prepareChild := func(parentRunID, content string) *storage.PreparedRunRecord {
		t.Helper()
		prepared, err := runs.Prepare(ctx, storage.PrepareRunInput{
			ConversationID: childConversation.ID, ParentRunID: parentRunID, Source: storage.RunSourceSubagent, Content: content,
		})
		if err != nil {
			t.Fatal(err)
		}
		return prepared
	}
	doneChild := prepareChild(firstParent.Run.ID, "成功子任务")
	failedChild := prepareChild(firstParent.Run.ID, "失败子任务")
	runningChild := prepareChild(secondParent.Run.ID, "运行中子任务")
	outsideChild := prepareChild(otherParent.Run.ID, "越界子任务")
	if err := runs.Finish(ctx, storage.FinishRunInput{
		RunID: doneChild.Run.ID, ConversationID: doneChild.Run.ConversationID,
		AssistantMessageID: doneChild.AssistantMessage.ID, MessageStatus: storage.StatusDone,
	}); err != nil {
		t.Fatal(err)
	}
	if err := runs.Finish(ctx, storage.FinishRunInput{
		RunID: failedChild.Run.ID, ConversationID: failedChild.Run.ConversationID,
		AssistantMessageID: failedChild.AssistantMessage.ID, MessageStatus: storage.StatusError,
		FailurePhase: "model.stream.recv", FailureCode: string(storage.RunFailureProviderTimeout),
	}); err != nil {
		t.Fatal(err)
	}
	appendEvent := func(runID, kind string, payload map[string]any) {
		t.Helper()
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		if err := traces.Append(ctx, &storage.RunEvent{RunID: runID, Type: kind, Seq: 0, Payload: raw}); err != nil {
			t.Fatal(err)
		}
	}
	appendEvent(firstParent.Run.ID, "subagent_start", map[string]any{
		"childRunId": doneChild.Run.ID, "childConversationId": childConversation.ID, "brief": "读取文件",
		"progressBatchId": "batch-1", "progressCallId": "call-task", "batchIndex": 0,
	})
	appendEvent(firstParent.Run.ID, "subagent_end", map[string]any{
		"childRunId": doneChild.Run.ID, "status": "done", "summary": "完成摘要 token=legacy-secret",
	})
	appendEvent(secondParent.Run.ID, "subagent_start", map[string]any{
		"childRunId": runningChild.Run.ID, "childConversationId": childConversation.ID, "brief": "运行测试",
		"progressBatchId": "batch-2", "progressCallId": "call-batch", "batchIndex": 1,
	})
	appendEvent(secondParent.Run.ID, "subagent_end", map[string]any{
		"childRunId": "end-only-child", "childConversationId": childConversation.ID, "brief": "仅结束事件",
		"status": "done", "summary": "结束事件也可恢复",
	})
	appendEvent(otherParent.Run.ID, "subagent_start", map[string]any{
		"childRunId": outsideChild.Run.ID, "childConversationId": childConversation.ID, "brief": "不应返回",
	})
	appendEvent(firstParent.Run.ID, "tool_result", map[string]any{"output": "secret diagnostic output"})
	legacyRunID := "legacy-parent-run"
	if err := messages.Create(ctx, &storage.Message{
		ConversationID: parentConversation.ID, Role: storage.RoleAssistant, Status: storage.StatusDone, RunID: legacyRunID,
	}); err != nil {
		t.Fatal(err)
	}
	appendEvent(legacyRunID, "subagent_end", map[string]any{
		"childRunId": "legacy-child", "childConversationId": childConversation.ID, "brief": "旧版子任务",
		"status": "done", "summary": "旧版结束事件",
	})

	service := NewRunResultService(runs, storage.NewRunResultRepo(db), storage.NewArtifactRepo(db), messages, traces, nil, nil)
	items, err := service.GetRunSubagents(parentConversation.ID, []string{firstParent.Run.ID, secondParent.Run.ID, otherParent.Run.ID, legacyRunID})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 5 {
		t.Fatalf("items = %+v, want 5", items)
	}
	byChild := make(map[string]RunSubagentDTO, len(items))
	for _, item := range items {
		byChild[item.ChildRunID] = item
	}
	if got := byChild[doneChild.Run.ID]; got.Status != "done" || got.Summary != "完成摘要 token=[redacted]" ||
		got.ProgressBatchID != "batch-1" || got.ProgressCallID != "call-task" || got.BatchIndex == nil || *got.BatchIndex != 0 {
		t.Fatalf("done child = %+v", got)
	}
	if got := byChild[failedChild.Run.ID]; got.Status != "failed" || got.FailureCode != string(storage.RunFailureProviderTimeout) {
		t.Fatalf("failed child without end event = %+v", got)
	}
	if got := byChild[runningChild.Run.ID]; got.Status != "running" || got.Brief != "运行测试" {
		t.Fatalf("running child = %+v", got)
	}
	if got := byChild["end-only-child"]; got.Status != "done" || got.Summary != "结束事件也可恢复" {
		t.Fatalf("end-only child = %+v", got)
	}
	if got := byChild["legacy-child"]; got.Status != "done" || got.Summary != "旧版结束事件" {
		t.Fatalf("legacy child = %+v", got)
	}
	if _, exists := byChild[outsideChild.Run.ID]; exists {
		t.Fatalf("cross-conversation child leaked: %+v", byChild[outsideChild.Run.ID])
	}
	for _, item := range items {
		if strings.Contains(item.Summary, "legacy-secret") || strings.Contains(item.Summary, "secret diagnostic") {
			t.Fatalf("diagnostic secret leaked: %+v", item)
		}
	}
}

func TestRunResultServiceGetRunSubagentsKeepsRunStatusWithoutTrajectory(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	conversations := storage.NewConversationRepo(db)
	runs := storage.NewRunRepo(db, testTaskPolicy())
	parentConversation := &storage.Conversation{Title: "父会话"}
	childConversation := &storage.Conversation{Title: "子会话"}
	for _, conversation := range []*storage.Conversation{parentConversation, childConversation} {
		if err := conversations.Create(ctx, conversation); err != nil {
			t.Fatal(err)
		}
	}
	parent, err := runs.Prepare(ctx, storage.PrepareRunInput{ConversationID: parentConversation.ID, Content: "父任务"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := runs.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: childConversation.ID, ParentRunID: parent.Run.ID, Source: storage.RunSourceSubagent, Content: "子任务",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := runs.Finish(ctx, storage.FinishRunInput{
		RunID: child.Run.ID, ConversationID: child.Run.ConversationID,
		AssistantMessageID: child.AssistantMessage.ID, MessageStatus: storage.StatusDone,
	}); err != nil {
		t.Fatal(err)
	}
	service := NewRunResultService(runs, nil, nil, storage.NewMessageRepo(db), nil, nil, nil)
	items, err := service.GetRunSubagents(parentConversation.ID, []string{parent.Run.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ChildRunID != child.Run.ID || items[0].Status != "done" {
		t.Fatalf("items without trajectory = %+v", items)
	}
}
