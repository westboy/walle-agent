package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"
)

const snapshotRetention = 30 * 24 * time.Hour

var (
	ErrUndoBusy        = errors.New("工作区仍有任务执行，请结束后再撤销")
	ErrUndoUnavailable = errors.New("可撤销文件已变化或快照已过期，请刷新后核对")
)

func (r *RunResultRepo) snapshotRoot() (*os.Root, error) {
	data, err := os.OpenRoot(r.dataDir)
	if err != nil {
		return nil, err
	}
	defer data.Close()
	if err := data.Mkdir("snapshots", 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := data.Lstat("snapshots")
	if err != nil || !info.IsDir() {
		return nil, errors.New("快照目录不可用")
	}
	return data.OpenRoot("snapshots")
}

func snapshotHash(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func readOriginal(root *os.Root, hash string) ([]byte, error) {
	if _, err := hex.DecodeString(hash); len(hash) != 64 || err != nil {
		return nil, errors.New("无效的快照引用")
	}
	info, err := root.Lstat(hash)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 512<<10 {
		return nil, errors.New("原始快照不可用")
	}
	content, err := root.ReadFile(hash)
	if err != nil || snapshotHash(content) != hash {
		return nil, errors.New("原始快照校验失败")
	}
	return content, nil
}

// SaveOriginal 按内容寻址。原文落盘成功后，写入工具才可截断原文件。
func (r *RunResultRepo) SaveOriginal(text string) (string, error) {
	root, err := r.snapshotRoot()
	if err != nil {
		return "", err
	}
	defer root.Close()
	hash := snapshotHash([]byte(text))
	f, err := root.OpenFile(hash, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		_, err = readOriginal(root, hash)
		return hash, err
	}
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(text)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		_ = root.Remove(hash)
		return "", err
	}
	return hash, nil
}

// PruneFileSnapshots 仅在启动恢复后、工具注册前调用。保留历史差异，回收已无可撤销记录引用的原文。
func (r *RunResultRepo) PruneFileSnapshots(ctx context.Context, now time.Time) error {
	if _, err := r.db.ExecContext(ctx, `UPDATE run_files SET undo_state='expired',before_hash='',after_hash=''
		WHERE undo_state='available' AND created_at<?`, now.UTC().Add(-snapshotRetention)); err != nil {
		return err
	}
	rows, err := r.db.QueryContext(ctx, `SELECT DISTINCT before_hash FROM run_files WHERE undo_state='available' AND before_hash<>''`)
	if err != nil {
		return err
	}
	defer rows.Close()
	keep := make(map[string]bool)
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return err
		}
		keep[hash] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	root, err := r.snapshotRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || len(name) != 64 || keep[name] {
			continue
		}
		if _, err := hex.DecodeString(name); err != nil {
			continue
		}
		if err := root.Remove(name); err != nil {
			return err
		}
	}
	return nil
}

// FileUndo 仅供工作区恢复使用。原文和哈希不通过前端传递。
type FileUndo struct {
	Path, AfterHash string
	Created         bool
	Original        []byte
}

// UndoFiles 与 Run 认领共用 SQLite 写事务，防止并发撤销或新执行插入核验和落盘之间。
func (r *RunResultRepo) UndoFiles(ctx context.Context, run *Run, paths []string, apply func(files []FileUndo, commit func() error) error) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var busy bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM runs WHERE status IN (?,?) AND
		(conversation_id=? OR workspace_path=? OR workspace_identity=?))`, RunRunning, RunPending, run.ConversationID, run.WorkspacePath, run.WorkspaceIdentity).Scan(&busy); err != nil {
		return err
	}
	if busy {
		return ErrUndoBusy
	}
	root, err := r.snapshotRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	files := make([]FileUndo, 0, len(paths))
	cutoff := time.Now().UTC().Add(-snapshotRetention)
	for _, path := range paths {
		if IsTaskInternalArtifactPath(path) {
			return ErrUndoUnavailable
		}
		item := FileUndo{Path: path}
		var hash string
		err := tx.QueryRowContext(ctx, `UPDATE run_files SET undo_state='undone'
			WHERE run_id=? AND workspace_path=? AND relative_path=? AND source='file_write'
			AND undo_state='available' AND undo_blocker='' AND created_at>=? RETURNING before_hash,after_hash,diff_state='added'`,
			run.ID, run.WorkspacePath, path, cutoff).Scan(&hash, &item.AfterHash, &item.Created)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUndoUnavailable
		}
		if err != nil {
			return err
		}
		if !item.Created {
			item.Original, err = readOriginal(root, hash)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
		}
		files = append(files, item)
	}
	// 工作区在清理暂存副本前提交状态，提交失败仍可原路恢复。
	return apply(files, tx.Commit)
}
