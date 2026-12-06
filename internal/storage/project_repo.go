package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

var (
	// ErrProjectClosed 表示项目已关闭，不能从项目内创建会话。
	ErrProjectClosed = errors.New("project is closed")
	// ErrWorkspaceBound 表示会话已经绑定目录，不能重复绑定。
	ErrWorkspaceBound = errors.New("conversation workspace is already bound")
)

// Project 是本地项目目录的持久化登记。
type Project struct {
	ID        string
	Name      string
	Path      string
	PathKey   string
	Closed    bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ProjectRepo 提供项目登记、去重和会话绑定事务。
type ProjectRepo struct{ db *sql.DB }

// NewProjectRepo 创建项目仓储。
func NewProjectRepo(db *DB) *ProjectRepo { return &ProjectRepo{db: db.SQL} }

const projectColumns = `id, name, path, path_key, closed, created_at, updated_at`

// Open 按 path_key 创建或重开项目；并发同目录调用返回同一 ProjectID。
func (r *ProjectRepo) Open(ctx context.Context, path, pathKey, name string) (*Project, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	project, err := scanProject(tx.QueryRowContext(ctx, `SELECT `+projectColumns+` FROM projects WHERE path_key = ?`, pathKey))
	if err == nil {
		if project.Closed {
			if _, err := tx.ExecContext(ctx, `UPDATE projects SET closed = 0, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, project.ID); err != nil {
				return nil, err
			}
			project.Closed = false
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return project, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}

	project = &Project{ID: uuid.NewString(), Name: name, Path: path, PathKey: pathKey}
	now := time.Now().UTC()
	project.CreatedAt = now
	project.UpdatedAt = now
	if _, err := tx.ExecContext(ctx, `INSERT INTO projects
		(id, name, path, path_key, closed, created_at, updated_at) VALUES (?, ?, ?, ?, 0, ?, ?)`,
		project.ID, project.Name, project.Path, project.PathKey, project.CreatedAt, project.UpdatedAt); err != nil {
		return nil, fmt.Errorf("insert project: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return project, nil
}

// Get 按 ID 查询项目。
func (r *ProjectRepo) Get(ctx context.Context, id string) (*Project, error) {
	return scanProject(r.db.QueryRowContext(ctx, `SELECT `+projectColumns+` FROM projects WHERE id = ?`, id))
}

// List 返回项目列表；includeClosed 为 false 时隐藏已关闭项目。
func (r *ProjectRepo) List(ctx context.Context, includeClosed bool) ([]Project, error) {
	query := `SELECT ` + projectColumns + ` FROM projects`
	if !includeClosed {
		query += ` WHERE closed = 0`
	}
	query += ` ORDER BY created_at ASC`
	rows, err := r.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var projects []Project
	for rows.Next() {
		project, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		projects = append(projects, *project)
	}
	return projects, rows.Err()
}

// Rename 修改项目显示名，不改变目录和会话根。
func (r *ProjectRepo) Rename(ctx context.Context, id, name string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE projects SET name = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, name, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetClosed 设置项目关闭状态；关闭不删除会话历史。
func (r *ProjectRepo) SetClosed(ctx context.Context, id string, closed bool) error {
	res, err := r.db.ExecContext(ctx, `UPDATE projects SET closed = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, closed, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// CreateConversationForProject 在同一事务中校验项目并保存项目归属与会话根。
func (r *ProjectRepo) CreateConversationForProject(ctx context.Context, projectID string, conversation *Conversation) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var path string
	var closed bool
	if err := tx.QueryRowContext(ctx, `SELECT path, closed FROM projects WHERE id = ?`, projectID).Scan(&path, &closed); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if closed {
		return ErrProjectClosed
	}
	conversation.ProjectID = projectID
	conversation.WorkspacePath = path
	conversation.WorkspaceMode = WorkspaceBound
	if err := insertConversation(ctx, tx, conversation); err != nil {
		return err
	}
	return tx.Commit()
}

// BindWorkspace 仅允许未绑定会话显式绑定目录。
func (r *ProjectRepo) BindWorkspace(ctx context.Context, conversationID, path string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE conversations
		SET workspace_path = ?, workspace_mode = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND workspace_mode = ?`, path, WorkspaceBound, conversationID, WorkspaceUnbound)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversations WHERE id = ?)`, conversationID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		return ErrWorkspaceBound
	}
	return tx.Commit()
}

func scanProject(row interface{ Scan(...any) error }) (*Project, error) {
	var project Project
	if err := row.Scan(&project.ID, &project.Name, &project.Path, &project.PathKey, &project.Closed, &project.CreatedAt, &project.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &project, nil
}
