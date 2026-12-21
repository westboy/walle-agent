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
// SessionID 非空表示会话授权；旧调用可保留 ExpiresAt 作为兼容回执。
type FullAccessAuthorization struct {
	ID                string
	PreparationDigest string
	SnapshotJSON      string
	SessionID         string
	ScopeDigest       string
	CreateSession     bool
	ExpiresAt         *time.Time
}

// FullAccessSession 是当前进程内可复用的会话授权持久事实；重启后只保留历史，不恢复权限。
type FullAccessSession struct {
	ID, ConversationID, ProjectID, FirstRunID, ScopeDigest string
	ConfirmedAt                                            time.Time
	State, Reason                                          string
	FinishedAt                                             *time.Time
	Revision                                               int64
}

// FullAccessReceipt records authorization decisions independently of diagnostics.
type FullAccessReceipt struct {
	ID, RunID, ConversationID, ProjectID, SnapshotJSON string
	UserMessageID, AssistantMessageID                  string
	SessionID                                          string
	State, Reason, Outcome                             string
	ConfirmedAt                                        time.Time
	ExpiresAt                                          *time.Time
	RevokedAt, FinishedAt                              *time.Time
	Revision                                           int64
}

func insertFullAccess(ctx context.Context, tx *sql.Tx, run *Run, userID, assistantID string, input FullAccessAuthorization) error {
	if run.Source != RunSourceChat || run.Status != RunRunning || run.ParentRunID != "" || run.PlanID != "" ||
		input.ID == "" || input.PreparationDigest == "" || !json.Valid([]byte(input.SnapshotJSON)) {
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
		return errors.New("对话、项目或计划状态已变化，请重新确认完全访问")
	}

	if input.SessionID != "" {
		if input.ScopeDigest == "" || input.ExpiresAt != nil {
			return errors.New("invalid full access session receipt")
		}
		var session FullAccessSession
		var finishedAt sql.NullTime
		err := tx.QueryRowContext(ctx, `SELECT id, conversation_id, COALESCE(project_id, ''), first_run_id,
			scope_digest, confirmed_at, state, reason, finished_at, revision
			FROM full_access_sessions WHERE id = ?`, input.SessionID).Scan(
			&session.ID, &session.ConversationID, &session.ProjectID, &session.FirstRunID, &session.ScopeDigest,
			&session.ConfirmedAt, &session.State, &session.Reason, &finishedAt, &session.Revision)
		if errors.Is(err, sql.ErrNoRows) {
			if !input.CreateSession {
				return ErrNotFound
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO full_access_sessions
				(id, conversation_id, project_id, first_run_id, scope_digest, confirmed_at, state, reason, revision)
				VALUES (?, ?, ?, ?, ?, ?, 'active', '', 1)`, input.SessionID, run.ConversationID,
				nullIfEmpty(run.ProjectID), run.ID, input.ScopeDigest, run.CreatedAt); err != nil {
				return fmt.Errorf("create full access session: %w", err)
			}
		} else if err != nil {
			return err
		} else {
			if input.CreateSession || session.State != "active" || session.ConversationID != run.ConversationID ||
				session.ProjectID != run.ProjectID || session.ScopeDigest != input.ScopeDigest {
				return errors.New("完全访问会话授权已失效，请重新确认")
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO run_full_access
			(run_id, id, preparation_digest, snapshot_json, user_message_id, assistant_message_id,
			 confirmed_at, session_id, expires_at, state)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL, 'active')`, run.ID, input.ID, input.PreparationDigest,
			input.SnapshotJSON, userID, assistantID, run.CreatedAt, input.SessionID)
		if err != nil {
			return fmt.Errorf("record consumed full access confirmation: %w", err)
		}
		return nil
	}

	if input.CreateSession || input.ExpiresAt == nil || !input.ExpiresAt.After(run.CreatedAt) ||
		input.ExpiresAt.After(run.CreatedAt.Add(30*time.Minute)) {
		return errors.New("invalid full access receipt")
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO run_full_access
		(run_id, id, preparation_digest, snapshot_json, user_message_id, assistant_message_id,
		 confirmed_at, session_id, expires_at, state)
		VALUES (?, ?, ?, ?, ?, ?, ?, NULL, ?, 'active')`, run.ID, input.ID, input.PreparationDigest,
		input.SnapshotJSON, userID, assistantID, run.CreatedAt, *input.ExpiresAt)
	if err != nil {
		return fmt.Errorf("record consumed full access confirmation: %w", err)
	}
	return nil
}

// GetFullAccess returns the receipt for a Run owned by the given conversation.
func (r *RunRepo) GetFullAccess(ctx context.Context, conversationID, runID string) (*FullAccessReceipt, error) {
	var receipt FullAccessReceipt
	var sessionID string
	var expiry, revoked, finished sql.NullTime
	err := r.db.QueryRowContext(ctx, `SELECT a.id, a.run_id, r.conversation_id, COALESCE(r.project_id, ''), a.snapshot_json,
		a.user_message_id, a.assistant_message_id, COALESCE(a.session_id, ''), a.state, a.reason, a.outcome,
		a.confirmed_at, a.expires_at, a.revoked_at, a.finished_at, a.revision
		FROM run_full_access a JOIN runs r ON r.id = a.run_id WHERE a.run_id = ? AND r.conversation_id = ?`, runID, conversationID).Scan(
		&receipt.ID, &receipt.RunID, &receipt.ConversationID, &receipt.ProjectID, &receipt.SnapshotJSON,
		&receipt.UserMessageID, &receipt.AssistantMessageID, &sessionID, &receipt.State, &receipt.Reason, &receipt.Outcome,
		&receipt.ConfirmedAt, &expiry, &revoked, &finished, &receipt.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	receipt.SessionID = sessionID
	if expiry.Valid {
		value := expiry.Time
		receipt.ExpiresAt = &value
	}
	if revoked.Valid {
		value := revoked.Time
		receipt.RevokedAt = &value
	}
	if finished.Valid {
		value := finished.Time
		receipt.FinishedAt = &value
	}
	return &receipt, nil
}

// GetFullAccessSession 返回当前会话可见的授权记录。
func (r *RunRepo) GetFullAccessSession(ctx context.Context, conversationID, sessionID string) (*FullAccessSession, error) {
	var session FullAccessSession
	var finishedAt sql.NullTime
	err := r.db.QueryRowContext(ctx, `SELECT id, conversation_id, COALESCE(project_id, ''), first_run_id,
		scope_digest, confirmed_at, state, reason, finished_at, revision
		FROM full_access_sessions WHERE id = ? AND conversation_id = ?`, sessionID, conversationID).Scan(
		&session.ID, &session.ConversationID, &session.ProjectID, &session.FirstRunID, &session.ScopeDigest,
		&session.ConfirmedAt, &session.State, &session.Reason, &finishedAt, &session.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if finishedAt.Valid {
		value := finishedAt.Time
		session.FinishedAt = &value
	}
	return &session, nil
}

// ListActiveFullAccessSessions 返回会话当前有效的授权；历史授权不恢复权限。
func (r *RunRepo) ListActiveFullAccessSessions(ctx context.Context, conversationID string) ([]FullAccessSession, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, conversation_id, COALESCE(project_id, ''), first_run_id,
		scope_digest, confirmed_at, state, reason, finished_at, revision
		FROM full_access_sessions WHERE conversation_id = ? AND state = 'active'`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FullAccessSession
	for rows.Next() {
		var session FullAccessSession
		var finishedAt sql.NullTime
		if err := rows.Scan(&session.ID, &session.ConversationID, &session.ProjectID, &session.FirstRunID,
			&session.ScopeDigest, &session.ConfirmedAt, &session.State, &session.Reason, &finishedAt, &session.Revision); err != nil {
			return nil, err
		}
		if finishedAt.Valid {
			value := finishedAt.Time
			session.FinishedAt = &value
		}
		out = append(out, session)
	}
	return out, rows.Err()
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

// RevokeFullAccessSession 先使用会话记录终止签发，再撤销该会话所有在途 Run 回执。
func (r *RunRepo) RevokeFullAccessSession(ctx context.Context, conversationID, sessionID, state, reason string) (bool, error) {
	if state != "revoked" && state != "interrupted" {
		return false, errors.New("invalid full access session state")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	result, err := tx.ExecContext(ctx, `UPDATE full_access_sessions SET state = ?, reason = ?, finished_at = ?,
		revision = revision + 1 WHERE id = ? AND conversation_id = ? AND state = 'active'`, state, reason, now, sessionID, conversationID)
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if changed == 0 {
		return false, tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `UPDATE run_full_access SET state = ?, reason = ?, revoked_at = ?,
		outcome = 'needs_review', revision = revision + 1
		WHERE session_id = ? AND state = 'active'`, state, reason, now, sessionID); err != nil {
		return false, err
	}
	return true, tx.Commit()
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

func recoverFullAccessSessions(ctx context.Context, tx *sql.Tx, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `UPDATE full_access_sessions SET state = 'interrupted', reason = 'app_restart',
		finished_at = ?, revision = revision + 1 WHERE state = 'active'`, now); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE run_full_access SET
		state = CASE WHEN state = 'active' THEN 'ended' ELSE state END,
		reason = CASE WHEN state = 'active' THEN 'interrupted' ELSE reason END,
		outcome = 'needs_review', finished_at = ?, revision = revision + 1 WHERE finished_at IS NULL`, now)
	return err
}
