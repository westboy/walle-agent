package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// FullAccessAuthorization contains the immutable receipt data admitted with a Run.
type FullAccessAuthorization struct {
	ID                string
	PreparationDigest string
	SnapshotJSON      string
	ExpiresAt         time.Time
}

// FullAccessReceipt records authorization decisions independently of diagnostics.
type FullAccessReceipt struct {
	ID, RunID, ConversationID, ProjectID, SnapshotJSON string
	UserMessageID, AssistantMessageID                  string
	State, Reason, Outcome                             string
	ConfirmedAt, ExpiresAt                             time.Time
	RevokedAt, FinishedAt                              *time.Time
	Revision                                           int64
}

func insertFullAccess(ctx context.Context, tx *sql.Tx, run *Run, userID, assistantID string, input FullAccessAuthorization) error {
	if run.Source != RunSourceChat || run.Status != RunRunning || run.ParentRunID != "" || run.PlanID != "" ||
		input.ID == "" || input.PreparationDigest == "" || !json.Valid([]byte(input.SnapshotJSON)) ||
		!input.ExpiresAt.After(run.CreatedAt) || input.ExpiresAt.After(run.CreatedAt.Add(30*time.Minute)) {
		return errors.New("invalid full access receipt")
	}
	var eligible bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM conversations c LEFT JOIN projects p ON p.id = c.project_id
		WHERE c.id = ? AND COALESCE(c.project_id, '') = ? AND c.workspace_mode = 'bound' AND c.archived = 0
		AND c.compare_group_id = ''
		AND (c.project_id IS NULL OR p.closed = 0)
		AND NOT EXISTS (SELECT 1 FROM plans WHERE conversation_id = c.id AND status NOT IN ('done', 'cancelled'))
	)`, run.ConversationID, run.ProjectID).Scan(&eligible); err != nil {
		return err
	}
	if !eligible {
		return errors.New("会话、项目或计划状态已变化，请重新确认完全访问")
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO run_full_access
		(run_id, id, preparation_digest, snapshot_json, user_message_id, assistant_message_id, confirmed_at, expires_at, state)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'active')`, run.ID, input.ID, input.PreparationDigest, input.SnapshotJSON,
		userID, assistantID, run.CreatedAt, input.ExpiresAt)
	if err != nil {
		return fmt.Errorf("record consumed full access confirmation: %w", err)
	}
	return nil
}

// GetFullAccess returns the receipt for a Run owned by the given conversation.
func (r *RunRepo) GetFullAccess(ctx context.Context, conversationID, runID string) (*FullAccessReceipt, error) {
	var receipt FullAccessReceipt
	var revokedAt, finishedAt sql.NullTime
	err := r.db.QueryRowContext(ctx, `SELECT a.id, a.run_id, r.conversation_id, COALESCE(r.project_id, ''), a.snapshot_json,
		a.user_message_id, a.assistant_message_id, a.state, a.reason, a.outcome,
		a.confirmed_at, a.expires_at, a.revoked_at, a.finished_at, a.revision
		FROM run_full_access a JOIN runs r ON r.id = a.run_id WHERE a.run_id = ? AND r.conversation_id = ?`, runID, conversationID).Scan(
		&receipt.ID, &receipt.RunID, &receipt.ConversationID, &receipt.ProjectID, &receipt.SnapshotJSON,
		&receipt.UserMessageID, &receipt.AssistantMessageID, &receipt.State, &receipt.Reason, &receipt.Outcome,
		&receipt.ConfirmedAt, &receipt.ExpiresAt, &revokedAt, &finishedAt, &receipt.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if revokedAt.Valid {
		receipt.RevokedAt = &revokedAt.Time
	}
	if finishedAt.Valid {
		receipt.FinishedAt = &finishedAt.Time
	}
	return &receipt, nil
}

// RevokeFullAccess records the first reason the Run's authority was removed.
func (r *RunRepo) RevokeFullAccess(ctx context.Context, runID, state, reason string) error {
	if state != "revoked" && state != "expired" {
		return errors.New("invalid full access revocation state")
	}
	_, err := r.db.ExecContext(ctx, `UPDATE run_full_access SET state = ?, reason = ?, revoked_at = ?,
		outcome = 'needs_review', revision = revision + 1 WHERE run_id = ? AND state IN ('active', 'ended')`, state, reason, time.Now().UTC(), runID)
	return err
}

// MarkFullAccessUnverified records that an operation may affect resources beyond verifiable evidence.
func (r *RunRepo) MarkFullAccessUnverified(ctx context.Context, runID string) error {
	result, err := r.db.ExecContext(ctx, `UPDATE run_full_access SET
		outcome = 'needs_review', revision = revision + CASE WHEN outcome = 'pending' THEN 1 ELSE 0 END
		WHERE run_id = ? AND state = 'active'`, runID)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return ErrNotFound
	}
	return nil
}

// GetFullAccessRunByPreparation supports readback of an already consumed confirmation reference.
func (r *RunRepo) GetFullAccessRunByPreparation(ctx context.Context, digest string) (*FullAccessReceipt, error) {
	var receipt FullAccessReceipt
	err := r.db.QueryRowContext(ctx, `SELECT run_id, user_message_id, assistant_message_id FROM run_full_access WHERE preparation_digest = ?`, digest).
		Scan(&receipt.RunID, &receipt.UserMessageID, &receipt.AssistantMessageID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &receipt, err
}
