package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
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
	expires := time.Now().Add(time.Minute)
	input := PrepareRunInput{ConversationID: conversation.ID, Content: "确认的消息", FullAccess: &FullAccessAuthorization{
		ID: "grant-1", PreparationDigest: "consumed-confirmation", SnapshotJSON: `{}`, ExpiresAt: &expires,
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
		expires := time.Now().Add(time.Minute)
		if _, err := runs.Prepare(ctx, PrepareRunInput{RunID: id, ConversationID: conversation.ID, FullAccess: &FullAccessAuthorization{
			ID: id, PreparationDigest: id, SnapshotJSON: `{}`, ExpiresAt: &expires,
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

func TestFullAccessSessionReceiptAndRecovery(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	runs := NewRunRepo(db, testTaskPolicy())
	conversation := &Conversation{Title: "会话", WorkspaceMode: WorkspaceBound, WorkspacePath: t.TempDir()}
	if err := NewConversationRepo(db).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	first, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: conversation.ID, Content: "首次", FullAccess: &FullAccessAuthorization{
		ID: "session-receipt-1", PreparationDigest: "session-prepare-1", SnapshotJSON: `{}`,
		SessionID: "session-1", ScopeDigest: "scope-1", CreateSession: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	second, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: conversation.ID, Content: "后续", FullAccess: &FullAccessAuthorization{
		ID: "session-receipt-2", PreparationDigest: "session-prepare-2", SnapshotJSON: `{}`,
		SessionID: "session-1", ScopeDigest: "scope-1",
	}})
	if err != nil {
		t.Fatal(err)
	}
	session, err := runs.GetFullAccessSession(ctx, conversation.ID, "session-1")
	if err != nil || session.State != "active" || session.FirstRunID != first.Run.ID || session.Revision != 1 {
		t.Fatalf("session = %+v, %v", session, err)
	}
	receipt, err := runs.GetFullAccess(ctx, conversation.ID, second.Run.ID)
	if err != nil || receipt.SessionID != "session-1" || receipt.ExpiresAt != nil {
		t.Fatalf("session receipt = %+v, %v", receipt, err)
	}
	if n, err := runs.RecoverInterrupted(ctx); err != nil || n != 2 {
		t.Fatalf("recovery = %d, %v", n, err)
	}
	session, err = runs.GetFullAccessSession(ctx, conversation.ID, "session-1")
	if err != nil || session.State != "interrupted" || session.FinishedAt == nil || session.Revision != 2 {
		t.Fatalf("recovered session = %+v, %v", session, err)
	}
}

func TestFullAccessSessionRevocationIsIdempotent(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	runs := NewRunRepo(db, testTaskPolicy())
	conversation := &Conversation{Title: "会话", WorkspaceMode: WorkspaceBound, WorkspacePath: t.TempDir()}
	if err := NewConversationRepo(db).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	if _, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: conversation.ID, Content: "首次", FullAccess: &FullAccessAuthorization{
		ID: "session-receipt", PreparationDigest: "session-prepare", SnapshotJSON: `{}`,
		SessionID: "session", ScopeDigest: "scope", CreateSession: true,
	}}); err != nil {
		t.Fatal(err)
	}
	changed, err := runs.RevokeFullAccessSession(ctx, conversation.ID, "session", "revoked", "user_revoked")
	if err != nil || !changed {
		t.Fatalf("revoke = %v, %v", changed, err)
	}
	changed, err = runs.RevokeFullAccessSession(ctx, conversation.ID, "session", "revoked", "user_revoked")
	if err != nil || changed {
		t.Fatalf("repeat revoke = %v, %v", changed, err)
	}
}

func TestFullAccessSessionMigrationPreservesLegacyReceipt(t *testing.T) {
	dir := t.TempDir()
	legacyDB, err := sql.Open("sqlite", filepath.Join(dir, "walle.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacyDB.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at DATETIME NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	entries, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		var version int
		if _, err := fmt.Sscanf(filepath.Base(entry), "%d_", &version); err != nil {
			t.Fatal(err)
		}
		if version >= 45 {
			continue
		}
		content, err := migrationsFS.ReadFile(entry)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := legacyDB.Exec(string(content)); err != nil {
			t.Fatalf("apply legacy migration %s: %v", entry, err)
		}
		if _, err := legacyDB.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (?, CURRENT_TIMESTAMP)`, version); err != nil {
			t.Fatal(err)
		}
	}
	applyWorkspaceIdentityMigrationForTest(t, legacyDB)
	legacy := &DB{SQL: legacyDB}
	conversation := &Conversation{Title: "旧完全访问", WorkspaceMode: WorkspaceBound, WorkspacePath: t.TempDir()}
	if err := NewConversationRepo(legacy).Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(time.Minute)
	prepared, err := NewRunRepo(legacy, testTaskPolicy()).Prepare(context.Background(), PrepareRunInput{
		ConversationID: conversation.ID, Content: "旧消息",
	})
	if err != nil {
		_ = legacyDB.Close()
		t.Fatal(err)
	}
	if _, err := legacyDB.Exec(`INSERT INTO run_full_access
		(run_id, id, preparation_digest, snapshot_json, user_message_id, assistant_message_id, confirmed_at, expires_at, state, reason, outcome, revision)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'active', '', 'pending', 1)`, prepared.Run.ID, "legacy-receipt", "legacy-digest", `{}`,
		prepared.UserMessage.ID, prepared.AssistantMessage.ID, time.Now().UTC(), expires); err != nil {
		_ = legacyDB.Close()
		t.Fatal(err)
	}
	if err := legacyDB.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WALLE_DATA_DIR", dir)
	db, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	receipt, err := NewRunRepo(db, testTaskPolicy()).GetFullAccess(context.Background(), conversation.ID, prepared.Run.ID)
	if err != nil || receipt.ID != "legacy-receipt" || receipt.SessionID != "" || receipt.ExpiresAt == nil || !receipt.ExpiresAt.Equal(expires) {
		t.Fatalf("migrated legacy receipt = %+v, %v", receipt, err)
	}
}
