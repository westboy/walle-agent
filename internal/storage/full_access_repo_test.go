package storage

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestFullAccessReceiptConsumesConfirmationInPrepareTransaction(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	runs := NewRunRepo(db, testTaskPolicy())
	conversation := &Conversation{Title: "会话", WorkspaceMode: WorkspaceBound, WorkspacePath: t.TempDir()}
	if err := NewConversationRepo(db).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	input := PrepareRunInput{ConversationID: conversation.ID, Content: "确认的消息", FullAccess: &FullAccessAuthorization{
		ID: "grant-1", PreparationDigest: "consumed-confirmation", SnapshotJSON: `{}`, ExpiresAt: time.Now().Add(time.Minute),
	}}
	prepared, err := runs.Prepare(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	input.FullAccess.ID = "grant-duplicate"
	if _, err := runs.Prepare(ctx, input); err == nil {
		t.Fatal("a consumed confirmation established a second grant")
	}
	all, err := runs.ListByConversation(ctx, conversation.ID)
	if err != nil || len(all) != 1 {
		t.Fatalf("duplicate transaction left Runs: %+v, %v", all, err)
	}
	messages, err := NewMessageRepo(db).ListByConversation(ctx, conversation.ID)
	if err != nil || len(messages) != 2 {
		t.Fatalf("duplicate transaction left messages: %+v, %v", messages, err)
	}
	replayed, err := runs.GetFullAccessRunByPreparation(ctx, input.FullAccess.PreparationDigest)
	if err != nil || replayed.RunID != prepared.Run.ID || replayed.UserMessageID != prepared.UserMessage.ID ||
		replayed.AssistantMessageID != prepared.AssistantMessage.ID {
		t.Fatalf("consumed reference resolved to %+v, %v", replayed, err)
	}
	if err := runs.MarkFullAccessUnverified(ctx, prepared.Run.ID); err != nil {
		t.Fatal(err)
	}
	if err := runs.Finish(ctx, FinishRunInput{RunID: prepared.Run.ID, ConversationID: conversation.ID,
		AssistantMessageID: prepared.AssistantMessage.ID, MessageStatus: StatusDone}); err != nil {
		t.Fatal(err)
	}
	receipt, err := runs.GetFullAccess(ctx, conversation.ID, prepared.Run.ID)
	if err != nil || receipt.State != "ended" || receipt.Outcome != "needs_review" || receipt.FinishedAt == nil {
		t.Fatalf("routine Run completion overwrote uncertain external operation: %+v, %v", receipt, err)
	}
	if _, err := runs.GetFullAccess(ctx, "other-conversation", prepared.Run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unrelated conversation read receipt: %v", err)
	}
}

func TestFullAccessRecoveryKeepsRevocationAndEndsOrphanedAuthority(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	runs := NewRunRepo(db, testTaskPolicy())
	conversation := &Conversation{Title: "会话", WorkspaceMode: WorkspaceBound, WorkspacePath: t.TempDir()}
	if err := NewConversationRepo(db).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	ids := []string{"first", "second"}
	for _, id := range ids {
		if _, err := runs.Prepare(ctx, PrepareRunInput{RunID: id, ConversationID: conversation.ID, FullAccess: &FullAccessAuthorization{
			ID: id, PreparationDigest: id, SnapshotJSON: `{}`, ExpiresAt: time.Now().Add(time.Minute),
		}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := runs.RevokeFullAccess(ctx, "second", "revoked", "user_revoked"); err != nil {
		t.Fatal(err)
	}
	if n, err := runs.RecoverInterrupted(ctx); err != nil || n != 2 {
		t.Fatalf("recovery = %d, %v", n, err)
	}
	orphan, err := runs.GetFullAccess(ctx, conversation.ID, "first")
	if err != nil || orphan.State != "ended" || orphan.Reason != "interrupted" || orphan.Outcome != "needs_review" || orphan.FinishedAt == nil {
		t.Fatalf("orphan receipt = %+v, %v", orphan, err)
	}
	revoked, err := runs.GetFullAccess(ctx, conversation.ID, "second")
	if err != nil || revoked.State != "revoked" || revoked.Reason != "user_revoked" || revoked.RevokedAt == nil || revoked.FinishedAt == nil {
		t.Fatalf("revoked receipt = %+v, %v", revoked, err)
	}
}
