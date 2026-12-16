package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

const (
	WorkspaceRootActive  = "active"
	WorkspaceRootRevoked = "revoked"
	WorkspaceRootInvalid = "invalid"
	WorkspaceRootManual  = "manual"
	WorkspaceRootSymlink = "symlink"
)

// WorkspaceRoot 是会话显式授权的真实目录，不改变主工作区身份。
type WorkspaceRoot struct {
	ID, ConversationID, Path, PathKey, DisplayName, Source, Status, Identity string
	CreatedAt, UpdatedAt                                                     time.Time
	RevokedAt                                                                *time.Time
}

// WorkspaceRootRepo 提供只读附加根的登记、查询和状态更新。
type WorkspaceRootRepo struct{ db *sql.DB }

// NewWorkspaceRootRepo 创建附加根仓储。
func NewWorkspaceRootRepo(db *DB) *WorkspaceRootRepo { return &WorkspaceRootRepo{db: db.SQL} }

const workspaceRootColumns = `id,conversation_id,path,path_key,display_name,source,status,identity,created_at,updated_at,revoked_at`

// Add 只复用身份一致的活跃授权；身份变化或重新添加均创建新授权 ID。
func (r *WorkspaceRootRepo) Add(ctx context.Context, root *WorkspaceRoot) error {
	if root == nil || root.ConversationID == "" || root.Path == "" || root.PathKey == "" || root.DisplayName == "" || root.Identity == "" ||
		root.Source != WorkspaceRootManual && root.Source != WorkspaceRootSymlink || root.Status != WorkspaceRootActive {
		return ErrTaskConflict
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	existing, err := scanWorkspaceRoot(tx.QueryRowContext(ctx, `SELECT `+workspaceRootColumns+`
		FROM conversation_workspace_roots WHERE conversation_id=? AND path_key=? AND status=?`,
		root.ConversationID, root.PathKey, WorkspaceRootActive))
	if err == nil {
		if existing.Identity == root.Identity && existing.Path == root.Path {
			*root = *existing
			return tx.Commit()
		}
		if _, err := tx.ExecContext(ctx, `UPDATE conversation_workspace_roots SET status=?,updated_at=? WHERE id=?`,
			WorkspaceRootInvalid, time.Now().UTC(), existing.ID); err != nil {
			return err
		}
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	now := time.Now().UTC()
	root.ID = uuid.NewString()
	root.Status = WorkspaceRootActive
	root.CreatedAt, root.UpdatedAt, root.RevokedAt = now, now, nil
	if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_workspace_roots
		(id,conversation_id,path,path_key,display_name,source,status,identity,created_at,updated_at,revoked_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`, root.ID, root.ConversationID, root.Path, root.PathKey, root.DisplayName,
		root.Source, root.Status, root.Identity, root.CreatedAt, root.UpdatedAt, root.RevokedAt); err != nil {
		existing, queryErr := scanWorkspaceRoot(tx.QueryRowContext(ctx, `SELECT `+workspaceRootColumns+`
			FROM conversation_workspace_roots WHERE conversation_id=? AND path_key=? AND status=?`,
			root.ConversationID, root.PathKey, WorkspaceRootActive))
		if queryErr == nil && existing.Identity == root.Identity && existing.Path == root.Path {
			*root = *existing
			return tx.Commit()
		}
		return fmt.Errorf("insert workspace root: %w", err)
	}
	return tx.Commit()
}

// Get 返回指定会话拥有的根，包括已撤销和失效状态。
func (r *WorkspaceRootRepo) Get(ctx context.Context, conversationID, id string) (*WorkspaceRoot, error) {
	return scanWorkspaceRoot(r.db.QueryRowContext(ctx, `SELECT `+workspaceRootColumns+`
		FROM conversation_workspace_roots WHERE conversation_id=? AND id=?`, conversationID, id))
}

// GetActive 返回指定会话的活跃根。
func (r *WorkspaceRootRepo) GetActive(ctx context.Context, conversationID, id string) (*WorkspaceRoot, error) {
	return scanWorkspaceRoot(r.db.QueryRowContext(ctx, `SELECT `+workspaceRootColumns+`
		FROM conversation_workspace_roots WHERE conversation_id=? AND id=? AND status=?`, conversationID, id, WorkspaceRootActive))
}

// ListActive 按登记顺序返回会话的活跃根。
func (r *WorkspaceRootRepo) ListActive(ctx context.Context, conversationID string) ([]WorkspaceRoot, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+workspaceRootColumns+`
		FROM conversation_workspace_roots WHERE conversation_id=? AND status=? ORDER BY created_at,id`, conversationID, WorkspaceRootActive)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var roots []WorkspaceRoot
	for rows.Next() {
		root, err := scanWorkspaceRoot(rows)
		if err != nil {
			return nil, err
		}
		roots = append(roots, *root)
	}
	return roots, rows.Err()
}

// Revoke 撤销活跃根并保留历史。
func (r *WorkspaceRootRepo) Revoke(ctx context.Context, conversationID, id string) error {
	now := time.Now().UTC()
	result, err := r.db.ExecContext(ctx, `UPDATE conversation_workspace_roots
		SET status=?,updated_at=?,revoked_at=? WHERE conversation_id=? AND id=? AND status=?`,
		WorkspaceRootRevoked, now, now, conversationID, id, WorkspaceRootActive)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrNotFound
	}
	return nil
}

// MarkInvalid 将无法继续核验目录身份的活跃根标记为失效。
func (r *WorkspaceRootRepo) MarkInvalid(ctx context.Context, conversationID, id string) error {
	result, err := r.db.ExecContext(ctx, `UPDATE conversation_workspace_roots
		SET status=?,updated_at=? WHERE conversation_id=? AND id=? AND status=?`,
		WorkspaceRootInvalid, time.Now().UTC(), conversationID, id, WorkspaceRootActive)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrNotFound
	}
	return nil
}

func scanWorkspaceRoot(row interface{ Scan(...any) error }) (*WorkspaceRoot, error) {
	var root WorkspaceRoot
	err := row.Scan(&root.ID, &root.ConversationID, &root.Path, &root.PathKey, &root.DisplayName, &root.Source,
		&root.Status, &root.Identity, &root.CreatedAt, &root.UpdatedAt, &root.RevokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &root, err
}
