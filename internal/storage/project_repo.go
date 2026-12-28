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
	// ErrWorkspaceIdentityRequired 表示新绑定缺少可核验的目录身份。
	ErrWorkspaceIdentityRequired = errors.New("workspace identity is required")
	// ErrProjectWorkspaceChanged 表示项目路径仍存在但目录身份已经变化。
	ErrProjectWorkspaceChanged = errors.New("project workspace identity changed")
)

// Project 是本地项目目录的持久化登记。
type Project struct {
	ID        string
	Name      string
	Path      string
	PathKey   string
	Identity  string
	Closed    bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ProjectRepo 提供项目登记、去重和会话绑定事务。
type ProjectRepo struct{ db *sql.DB }

// NewProjectRepo 创建项目仓储。
func NewProjectRepo(db *DB) *ProjectRepo { return &ProjectRepo{db: db.SQL} }

const projectColumns = `id, name, path, path_key, identity, closed, created_at, updated_at`

// Open 按 path_key 创建或重开项目；并发同目录调用返回同一 ProjectID。
func (r *ProjectRepo) Open(ctx context.Context, path, pathKey, name, identity string) (*Project, error) {
	if identity == "" {
		return nil, ErrWorkspaceIdentityRequired
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	project, err := scanProject(tx.QueryRowContext(ctx, `SELECT `+projectColumns+` FROM projects WHERE path_key = ?`, pathKey))
	if err == nil {
		if project.Identity != "" && project.Identity != identity {
			return nil, ErrProjectWorkspaceChanged
		}
		if project.Identity == "" {
			if _, err := tx.ExecContext(ctx, `UPDATE projects SET identity = ? WHERE id = ? AND identity = ''`, identity, project.ID); err != nil {
				return nil, err
			}
			project.Identity = identity
		}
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

	project = &Project{ID: uuid.NewString(), Name: name, Path: path, PathKey: pathKey, Identity: identity}
	now := time.Now().UTC()
	project.CreatedAt = now
	project.UpdatedAt = now
	if _, err := tx.ExecContext(ctx, `INSERT INTO projects
		(id, name, path, path_key, identity, closed, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 0, ?, ?)`,
		project.ID, project.Name, project.Path, project.PathKey, project.Identity, project.CreatedAt, project.UpdatedAt); err != nil {
		return nil, fmt.Errorf("insert project: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return project, nil
}

// EnsureIdentity 为升级前的项目回填身份；身份不一致时拒绝覆盖。
func (r *ProjectRepo) EnsureIdentity(ctx context.Context, projectID, identity string) error {
	if identity == "" {
		return ErrWorkspaceIdentityRequired
	}
	result, err := r.db.ExecContext(ctx, `UPDATE projects SET identity = ? WHERE id = ? AND identity = ''`, identity, projectID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 1 {
		return nil
	}
	project, err := r.Get(ctx, projectID)
	if err != nil {
		return err
	}
	if project.Identity != identity {
		return ErrProjectWorkspaceChanged
	}
	return nil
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

// CreateConversationForProject 在同一事务中校验项目并保存项目归属与会话根；项目内已有空对话时复用。
func (r *ProjectRepo) CreateConversationForProject(ctx context.Context, projectID string, conversation *Conversation) (*Conversation, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var path, identity string
	var closed bool
	if err := tx.QueryRowContext(ctx, `SELECT path, identity, closed FROM projects WHERE id = ?`, projectID).Scan(&path, &identity, &closed); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if closed {
		return nil, ErrProjectClosed
	}
	existing, err := findEmptyConversation(ctx, tx, projectID)
	if err == nil {
		if err := refreshReusedConversation(ctx, tx, existing, conversation); err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return existing, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	conversation.ProjectID = projectID
	conversation.WorkspacePath = path
	conversation.WorkspaceIdentity = identity
	conversation.WorkspaceMode = WorkspaceBound
	if err := insertConversation(ctx, tx, conversation); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return conversation, nil
}

// BindWorkspace 仅允许未绑定会话显式绑定目录。
func (r *ProjectRepo) BindWorkspace(ctx context.Context, conversationID, path, identity string) error {
	if identity == "" {
		return ErrWorkspaceIdentityRequired
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE conversations
		SET workspace_path = ?, workspace_mode = ?, workspace_identity = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND workspace_mode = ?`, path, WorkspaceBound, identity, conversationID, WorkspaceUnbound)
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
	if err := row.Scan(&project.ID, &project.Name, &project.Path, &project.PathKey, &project.Identity, &project.Closed, &project.CreatedAt, &project.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &project, nil
}
