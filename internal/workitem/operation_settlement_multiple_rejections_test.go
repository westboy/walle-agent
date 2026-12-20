package workitem

import (
	"context"
	"testing"

	"walle-agent/internal/storage"
)

func TestAutomaticSupersessionAllowsMultipleRejectionsPerSuccess(t *testing.T) {
	ctx := context.Background()
	f := newSettlementIntegrationFixture(t)
	item := f.createItem(t)

	finishRejected := func(key string) *storage.TaskOperation {
		t.Helper()
		rejected := f.beginWrite(t, item, key)
		if err := f.items.FinishOperation(ctx, storage.FinishTaskOperationInput{
			ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationID: rejected.ID, AttemptID: rejected.AttemptID,
			Status: storage.TaskOperationFailed, Evidence: `{"reason":"old_text_not_found"}`, NotStarted: true, TargetPath: "a.txt",
		}); err != nil {
			t.Fatal(err)
		}
		return rejected
	}
	first := finishRejected("reject-1")
	second := finishRejected("reject-2")

	success := f.beginWrite(t, item, "success")
	var committed int64
	if err := f.items.FinishOperation(ctx, storage.FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationID: success.ID, AttemptID: success.AttemptID,
		Status: storage.TaskOperationSucceeded, Evidence: `{"path":"a.txt"}`, TargetPath: "a.txt", CommittedRevision: &committed,
	}); err != nil {
		t.Fatal(err)
	}

	view, err := f.tasks.GetView(ctx, f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	settled := make(map[string]bool)
	for _, operation := range view.Operations {
		if operation.Superseded {
			settled[operation.ID] = true
		}
	}
	if !settled[first.ID] || !settled[second.ID] {
		t.Fatalf("one success did not settle both rejections: %+v", settled)
	}
	var count int
	if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_operation_supersessions`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("supersession count=%d err=%v", count, err)
	}
}
