package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Artifact 版本化产物的头记录（结构体定义在 repo 文件，设计 §6.3 禁止写入 models.go）。
// CurrentVersion 指向 artifact_versions 中的最新版本号。
type Artifact struct {
	ID             string    // 主键（UUID）
	ConversationID string    // 所属会话（级联删除）
	RunID          string    // 产生产物的 Run ID（工具保存时回填，服务层新建为空）
	Title          string    // 标题
	Type           string    // markdown / code / html / svg
	CurrentVersion int       // 当前版本号（append-only 递增）
	CreatedAt      time.Time // 创建时间（UTC）
}

// ArtifactVersion 产物的一次版本内容（append-only：只插入，不更新）。
type ArtifactVersion struct {
	ID         string    // 主键（UUID）
	ArtifactID string    // 所属产物（级联删除）
	Version    int       // 版本号（同一产物内单调递增）
	Content    string    // 版本内容全文
	CreatedAt  time.Time // 版本时间（UTC）
}

// ArtifactRepo 产物与版本数据访问。
type ArtifactRepo struct{ db *sql.DB }

// NewArtifactRepo 创建产物 repo。
func NewArtifactRepo(db *DB) *ArtifactRepo { return &ArtifactRepo{db: db.SQL} }

// Create 事务写入产物头记录与首个版本（v1）；任一失败整体回滚。
func (r *ArtifactRepo) Create(ctx context.Context, a *Artifact, content string) error {
	if a.ID == "" {
		a.ID = uuid.NewString()
	}
	now := time.Now().UTC()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now
	}
	if a.Type == "" {
		a.Type = "markdown"
	}
	a.CurrentVersion = 1

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `INSERT INTO artifacts
		(id, conversation_id, run_id, title, type, current_version, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.ConversationID, a.RunID, a.Title, a.Type, a.CurrentVersion, a.CreatedAt); err != nil {
		return fmt.Errorf("insert artifact: %w", err)
	}
	version := &ArtifactVersion{ArtifactID: a.ID, Version: 1, Content: content, CreatedAt: now}
	if err := insertVersionTx(ctx, tx, version); err != nil {
		return err
	}
	if a.RunID != "" {
		if err := insertRunArtifactTx(ctx, tx, a.RunID, a.ID, 1, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpdateContent 追加新版本并推进 current_version（事务）；返回更新后的产物头记录。
// 版本号取现有最大版本 +1，并发下以行锁语义由事务保证不重号；
// 产物不存在返回 ErrNotFound（先查头记录，避免向孤儿 artifact_id 插版本触发 FK 错误）。
func (r *ArtifactRepo) UpdateContent(ctx context.Context, artifactID, content string) (*Artifact, error) {
	return r.updateContent(ctx, artifactID, content, "")
}

// UpdateContentForRun 追加产物版本，并在同一事务中登记本次 Run 的版本引用。
func (r *ArtifactRepo) UpdateContentForRun(ctx context.Context, artifactID, content, runID string) (*Artifact, error) {
	return r.updateContent(ctx, artifactID, content, runID)
}

func (r *ArtifactRepo) updateContent(ctx context.Context, artifactID, content, runID string) (*Artifact, error) {
	if _, err := r.Get(ctx, artifactID); err != nil {
		return nil, err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var next int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) + 1 FROM artifact_versions WHERE artifact_id = ?`, artifactID).Scan(&next); err != nil {
		return nil, fmt.Errorf("query next version: %w", err)
	}
	now := time.Now().UTC()
	if err := insertVersionTx(ctx, tx, &ArtifactVersion{ArtifactID: artifactID, Version: next, Content: content, CreatedAt: now}); err != nil {
		return nil, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE artifacts SET current_version = ? WHERE id = ?`, next, artifactID)
	if err != nil {
		return nil, fmt.Errorf("update artifact version: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	if runID != "" {
		if err := insertRunArtifactTx(ctx, tx, runID, artifactID, next, now); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return r.Get(ctx, artifactID)
}

// insertVersionTx 在事务内插入一个版本行。
func insertRunArtifactTx(ctx context.Context, tx *sql.Tx, runID, artifactID string, version int, createdAt time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO run_artifacts (id, run_id, artifact_id, version, created_at)
		VALUES (?, ?, ?, ?, ?)`, uuid.NewString(), runID, artifactID, version, createdAt)
	if err != nil {
		return fmt.Errorf("link run artifact: %w", err)
	}
	return nil
}

func insertVersionTx(ctx context.Context, tx *sql.Tx, v *ArtifactVersion) error {
	if v.ID == "" {
		v.ID = uuid.NewString()
	}
	if v.CreatedAt.IsZero() {
		v.CreatedAt = time.Now().UTC()
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO artifact_versions (id, artifact_id, version, content, created_at)
		VALUES (?, ?, ?, ?, ?)`, v.ID, v.ArtifactID, v.Version, v.Content, v.CreatedAt); err != nil {
		return fmt.Errorf("insert artifact version: %w", err)
	}
	return nil
}

// Get 按 ID 查产物；不存在返回 ErrNotFound。
func (r *ArtifactRepo) Get(ctx context.Context, id string) (*Artifact, error) {
	row := r.db.QueryRowContext(ctx, `SELECT id, conversation_id, run_id, title, type, current_version, created_at
		FROM artifacts WHERE id = ?`, id)
	var a Artifact
	if err := row.Scan(&a.ID, &a.ConversationID, &a.RunID, &a.Title, &a.Type, &a.CurrentVersion, &a.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &a, nil
}

// ListByConversation 返回会话的全部产物（按创建时间倒序，最新在前）。
func (r *ArtifactRepo) ListByConversation(ctx context.Context, conversationID string) ([]Artifact, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, conversation_id, run_id, title, type, current_version, created_at
		FROM artifacts WHERE conversation_id = ? ORDER BY created_at DESC`, conversationID)
	if err != nil {
		return nil, fmt.Errorf("query artifacts: %w", err)
	}
	defer rows.Close()
	var out []Artifact
	for rows.Next() {
		var a Artifact
		if err := rows.Scan(&a.ID, &a.ConversationID, &a.RunID, &a.Title, &a.Type, &a.CurrentVersion, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Versions 返回产物的全部版本（按版本号升序；回切下拉用）。
func (r *ArtifactRepo) Versions(ctx context.Context, artifactID string) ([]ArtifactVersion, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, artifact_id, version, content, created_at
		FROM artifact_versions WHERE artifact_id = ? ORDER BY version ASC`, artifactID)
	if err != nil {
		return nil, fmt.Errorf("query artifact versions: %w", err)
	}
	defer rows.Close()
	var out []ArtifactVersion
	for rows.Next() {
		var v ArtifactVersion
		if err := rows.Scan(&v.ID, &v.ArtifactID, &v.Version, &v.Content, &v.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Version 取指定版本（版本回切预览）；不存在返回 ErrNotFound。
func (r *ArtifactRepo) Version(ctx context.Context, artifactID string, version int) (*ArtifactVersion, error) {
	row := r.db.QueryRowContext(ctx, `SELECT id, artifact_id, version, content, created_at
		FROM artifact_versions WHERE artifact_id = ? AND version = ?`, artifactID, version)
	var v ArtifactVersion
	if err := row.Scan(&v.ID, &v.ArtifactID, &v.Version, &v.Content, &v.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &v, nil
}

// RunIDForVersion 返回产物固定版本在指定会话中的执行来源。
// 新版本依据 run_artifacts；旧版 v1 可回退到产物头记录的 RunID，但仍需校验 Run 归属。
func (r *ArtifactRepo) RunIDForVersion(ctx context.Context, conversationID, artifactID string, version int) (string, error) {
	if conversationID == "" || artifactID == "" || version <= 0 {
		return "", nil
	}
	var runID string
	err := r.db.QueryRowContext(ctx, `SELECT ra.run_id FROM run_artifacts ra
		JOIN runs r ON r.id = ra.run_id
		WHERE ra.artifact_id = ? AND ra.version = ? AND r.conversation_id = ?
		ORDER BY ra.created_at ASC, ra.id ASC LIMIT 1`, artifactID, version, conversationID).Scan(&runID)
	if err == nil {
		return runID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("query artifact version run: %w", err)
	}
	if version != 1 {
		return "", nil
	}
	err = r.db.QueryRowContext(ctx, `SELECT r.id FROM artifacts a
		JOIN runs r ON r.id = a.run_id
		WHERE a.id = ? AND a.run_id <> '' AND r.conversation_id = ?
		ORDER BY r.created_at ASC, r.rowid ASC LIMIT 1`, artifactID, conversationID).Scan(&runID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("query legacy artifact run: %w", err)
	}
	return runID, nil
}

// Delete 删除产物（级联删除全部版本）；不存在返回 ErrNotFound。
func (r *ArtifactRepo) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM artifacts WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
