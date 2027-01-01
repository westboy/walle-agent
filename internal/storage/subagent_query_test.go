package storage

import (
	"context"
	"encoding/json"
	"testing"
)

func TestListSubagentEventsProjectsOnlySafeFields(t *testing.T) {
	ctx := context.Background()
	repo := NewTrajectoryRepo(newTestDB(t))
	appendEvent := func(runID, kind string, seq int64, payload any) {
		t.Helper()
		var raw json.RawMessage
		switch value := payload.(type) {
		case json.RawMessage:
			raw = value
		default:
			encoded, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			raw = encoded
		}
		if err := repo.Append(ctx, &RunEvent{RunID: runID, Type: kind, Seq: seq, Payload: raw}); err != nil {
			t.Fatal(err)
		}
	}

	appendEvent("run-a", "subagent_start", 0, map[string]any{
		"childRunId": "child-a", "childConversationId": "child-conversation-a", "brief": "任务A",
		"progressBatchId": "batch-a", "progressCallId": "call-a", "batchIndex": 0,
		"secret": "must-not-leave-storage",
	})
	appendEvent("run-a", "subagent_end", 0, map[string]any{
		"childRunId": "child-a", "status": "done", "summary": "完成A", "failureCode": "",
	})
	appendEvent("run-a", "tool_result", 1, map[string]any{"output": "not-a-subagent"})
	appendEvent("run-b", "subagent_start", 0, json.RawMessage(`{"broken":`))
	appendEvent("run-b", "subagent_end", 0, map[string]any{
		"childRunId": "child-b", "status": "failed", "summary": "未完成B", "failureCode": "provider_timeout",
	})
	appendEvent("run-outside", "subagent_start", 0, map[string]any{"childRunId": "outside"})

	events, err := repo.ListSubagentEvents(ctx, []string{"run-a", "run-b"})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 {
		t.Fatalf("events = %+v, want 3 projected subagent events", events)
	}
	start := events[0]
	if start.RunID != "run-a" || start.Type != "subagent_start" || start.ChildRunID != "child-a" ||
		start.ChildConversationID != "child-conversation-a" || start.Brief != "任务A" ||
		start.ProgressBatchID != "batch-a" || start.ProgressCallID != "call-a" ||
		start.BatchIndex == nil || *start.BatchIndex != 0 {
		t.Fatalf("unexpected start projection: %+v", start)
	}
	if events[1].Type != "subagent_end" || events[1].Summary != "完成A" {
		t.Fatalf("unexpected end projection: %+v", events[1])
	}
	if events[2].ChildRunID != "child-b" || events[2].Status != "failed" || events[2].FailureCode != "provider_timeout" {
		t.Fatalf("unexpected second run projection: %+v", events[2])
	}
}

func TestRunRepoListsAuthorizedParentsAndChildRunsInBulk(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversations := NewConversationRepo(db)
	runs := NewRunRepo(db, testTaskPolicy())
	parentConversation := &Conversation{Title: "父会话"}
	otherConversation := &Conversation{Title: "其他会话"}
	childConversation := &Conversation{Title: "子会话"}
	for _, conversation := range []*Conversation{parentConversation, otherConversation, childConversation} {
		if err := conversations.Create(ctx, conversation); err != nil {
			t.Fatal(err)
		}
	}
	parent, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: parentConversation.ID, Content: "父任务"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: otherConversation.ID, Content: "其他任务"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := runs.Prepare(ctx, PrepareRunInput{
		ConversationID: childConversation.ID, ParentRunID: parent.Run.ID, Source: RunSourceSubagent, Content: "子任务",
	})
	if err != nil {
		t.Fatal(err)
	}

	ids, err := runs.ListIDsByConversation(ctx, parentConversation.ID, []string{parent.Run.ID, other.Run.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != parent.Run.ID {
		t.Fatalf("authorized ids = %v", ids)
	}
	children, err := runs.ListSubagentRuns(ctx, []string{parent.Run.ID, other.Run.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(children) != 1 || children[0].ID != child.Run.ID || children[0].ParentRunID != parent.Run.ID || children[0].ConversationID != childConversation.ID {
		t.Fatalf("children = %+v", children)
	}
}
