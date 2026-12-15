package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// 执行验证状态常量。
const (
	ValidationPassed    = "passed"
	ValidationFailed    = "failed"
	ValidationNotRun    = "not_run"
	ValidationUnknown   = "unknown"
	ValidationCancelled = "cancelled"
)

// RunValidation 是某个 Run 对计划验证项的一次实际执行证据。
type RunValidation struct {
	ID          string
	RunID       string
	PlanID      string
	PlanVersion int
	ItemID      string
	Action      string
	CallID      string
	StartedAt   *time.Time
	FinishedAt  *time.Time
	Status      string
	ExitCode    *int
	Summary     string
	CreatedAt   time.Time
}

// RunFile 是 Run 成功操作或计划显式关联的工作区相对路径。
type RunFile struct {
	ID            string
	RunID         string
	WorkspacePath string
	RelativePath  string
	Source        string
	DiffState     string
	Diff          string
	BeforeHash    string
	AfterHash     string
	UndoState     string
	Added         int
	Removed       int
	CreatedAt     time.Time
}

// RunArtifact 是 Run 产生的固定产物版本引用。
type RunArtifact struct {
	ID         string
	RunID      string
	ArtifactID string
	Version    int
	CreatedAt  time.Time
}

// RunResultRepo 提供 Run 结果证据的数据访问。
type RunResultRepo struct {
	db      *sql.DB
	dataDir string
}

// NewRunResultRepo 创建结果证据仓储。
func NewRunResultRepo(db *DB) *RunResultRepo {
	return &RunResultRepo{db: db.SQL, dataDir: db.DataDir()}
}

const runValidationColumns = `id, run_id, COALESCE(plan_id, ''), COALESCE(plan_version, 0), item_id, action,
	COALESCE(call_id, ''), started_at, finished_at, status, exit_code, COALESCE(summary, ''), created_at`

// StartValidation 记录验证开始；结果未知时保留开始证据。
func (r *RunResultRepo) StartValidation(ctx context.Context, validation *RunValidation) error {
	if validation.RunID == "" || validation.ItemID == "" || validation.Action == "" {
		return fmt.Errorf("run ID, validation item and action are required")
	}
	if validation.ID == "" {
		validation.ID = uuid.NewString()
	}
	now := time.Now().UTC()
	validation.StartedAt = &now
	validation.CreatedAt = now
	if validation.Status == "" {
		validation.Status = ValidationUnknown
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO run_validations
		(id, run_id, plan_id, plan_version, item_id, action, call_id, started_at, finished_at, status, exit_code, summary, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?)`,
		validation.ID, validation.RunID, nullIfEmpty(validation.PlanID), nullablePlanVersion(validation.PlanVersion),
		validation.ItemID, validation.Action, validation.CallID, validation.StartedAt, validation.Status,
		validation.ExitCode, validation.Summary, validation.CreatedAt)
	if err != nil {
		return fmt.Errorf("start run validation: %w", err)
	}
	return nil
}

// FinishValidation 更新验证结果；记录不存在返回 ErrNotFound。
func (r *RunResultRepo) FinishValidation(ctx context.Context, id string, status string, exitCode *int, summary string) error {
	if status == "" {
		return fmt.Errorf("validation status is required")
	}
	now := time.Now().UTC()
	res, err := r.db.ExecContext(ctx, `UPDATE run_validations SET status = ?, exit_code = ?, summary = ?, finished_at = ? WHERE id = ?`,
		status, exitCode, summary, now, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListValidations 返回 Run 的全部验证证据（时间升序）。
func (r *RunResultRepo) ListValidations(ctx context.Context, runID string) ([]RunValidation, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+runValidationColumns+` FROM run_validations WHERE run_id = ? ORDER BY created_at ASC`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunValidation
	for rows.Next() {
		validation, err := scanRunValidation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *validation)
	}
	return out, rows.Err()
}

// AddFile 登记相关文件；重复来源路径由唯一约束去重。
func (r *RunResultRepo) AddFile(ctx context.Context, file *RunFile) error {
	if file.RunID == "" || file.WorkspacePath == "" || file.RelativePath == "" || file.Source == "" {
		return fmt.Errorf("run ID, workspace, relative path and source are required")
	}
	if file.ID == "" {
		file.ID = uuid.NewString()
	}
	if file.CreatedAt.IsZero() {
		file.CreatedAt = time.Now().UTC()
	}
	file.UndoState = ""
	if file.Source == "file_write" && file.AfterHash != "" && (file.DiffState == "added" || file.DiffState == "modified" && file.BeforeHash != "") {
		file.UndoState = "available"
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO run_files (id, run_id, workspace_path, relative_path, source, created_at, diff_state, diff_text, added, removed,before_hash,after_hash,undo_state)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(run_id,workspace_path,relative_path,source) DO UPDATE SET
			diff_state=excluded.diff_state, diff_text=excluded.diff_text, added=excluded.added, removed=excluded.removed,
			before_hash=excluded.before_hash,after_hash=excluded.after_hash,undo_state=excluded.undo_state
		WHERE excluded.diff_state <> ''`, file.ID, file.RunID, file.WorkspacePath, file.RelativePath, file.Source, file.CreatedAt,
		file.DiffState, file.Diff, file.Added, file.Removed, file.BeforeHash, file.AfterHash, file.UndoState)
	if err != nil {
		return fmt.Errorf("add run file: %w", err)
	}
	return nil
}

// ListFiles 返回 Run 的相关文件（时间升序）。
func (r *RunResultRepo) ListFiles(ctx context.Context, runID string) ([]RunFile, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, run_id, workspace_path, relative_path, source, created_at, diff_state, added, removed,undo_state,after_hash,undo_blocker
		FROM run_files WHERE run_id = ? ORDER BY created_at ASC`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunFile
	for rows.Next() {
		var file RunFile
		var blocker string
		if err := rows.Scan(&file.ID, &file.RunID, &file.WorkspacePath, &file.RelativePath, &file.Source, &file.CreatedAt, &file.DiffState, &file.Added, &file.Removed, &file.UndoState, &file.AfterHash, &blocker); err != nil {
			return nil, err
		}
		if file.UndoState == "available" && time.Since(file.CreatedAt) > snapshotRetention {
			file.UndoState = "expired"
		} else if file.UndoState == "available" && blocker != "" {
			file.UndoState = blocker
		}
		out = append(out, file)
	}
	return out, rows.Err()
}

// FileDiff 只在审阅时按原始 Run、目录和路径精确读取快照。
func (r *RunResultRepo) FileDiff(ctx context.Context, runID, workspace, path string) (string, error) {
	var patch string
	err := r.db.QueryRowContext(ctx, `SELECT diff_text FROM run_files
		WHERE run_id=? AND workspace_path=? AND relative_path=? AND source='file_write'
		AND diff_state IN ('added','modified')`, runID, workspace, path).Scan(&patch)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return patch, err
}

// AddArtifact 登记 Run 的固定产物版本；重复引用由唯一约束去重。
func (r *RunResultRepo) AddArtifact(ctx context.Context, artifact *RunArtifact) error {
	if artifact.RunID == "" || artifact.ArtifactID == "" || artifact.Version <= 0 {
		return fmt.Errorf("run ID, artifact ID and positive version are required")
	}
	if artifact.ID == "" {
		artifact.ID = uuid.NewString()
	}
	if artifact.CreatedAt.IsZero() {
		artifact.CreatedAt = time.Now().UTC()
	}
	_, err := r.db.ExecContext(ctx, `INSERT OR IGNORE INTO run_artifacts (id, run_id, artifact_id, version, created_at)
		VALUES (?, ?, ?, ?, ?)`, artifact.ID, artifact.RunID, artifact.ArtifactID, artifact.Version, artifact.CreatedAt)
	if err != nil {
		return fmt.Errorf("add run artifact: %w", err)
	}
	return nil
}

// ListArtifacts 返回 Run 的产物版本引用（时间升序）。
func (r *RunResultRepo) ListArtifacts(ctx context.Context, runID string) ([]RunArtifact, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, run_id, artifact_id, version, created_at
		FROM run_artifacts WHERE run_id = ? ORDER BY created_at ASC`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunArtifact
	for rows.Next() {
		var artifact RunArtifact
		if err := rows.Scan(&artifact.ID, &artifact.RunID, &artifact.ArtifactID, &artifact.Version, &artifact.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, artifact)
	}
	return out, rows.Err()
}

func scanRunValidation(row interface{ Scan(...any) error }) (*RunValidation, error) {
	var validation RunValidation
	var startedAt, finishedAt sql.NullTime
	var exitCode sql.NullInt64
	if err := row.Scan(&validation.ID, &validation.RunID, &validation.PlanID, &validation.PlanVersion,
		&validation.ItemID, &validation.Action, &validation.CallID, &startedAt, &finishedAt,
		&validation.Status, &exitCode, &validation.Summary, &validation.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if startedAt.Valid {
		value := startedAt.Time
		validation.StartedAt = &value
	}
	if finishedAt.Valid {
		value := finishedAt.Time
		validation.FinishedAt = &value
	}
	if exitCode.Valid {
		value := int(exitCode.Int64)
		validation.ExitCode = &value
	}
	return &validation, nil
}
