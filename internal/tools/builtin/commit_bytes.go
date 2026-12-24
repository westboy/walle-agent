package builtin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"walle-agent/internal/gitdiff"

	"github.com/google/uuid"
)

// commitBytesFile 写入新文件或受 CAS 保护覆盖已有普通文件；path 必须是 root 内的相对路径。
// expectedExists=false 要求目标不存在，true 要求目标已存在并匹配 expectedHash。
func commitBytesFile(
	ctx context.Context,
	root *os.Root,
	path string,
	data []byte,
	expectedExists bool,
	expectedHash string,
	beforeCommit func() error,
) (fileCommitOutcome, error) {
	if root == nil {
		return fileCommitNotCommitted, errors.New("文件提交根不能为空")
	}
	if path == "." || !filepath.IsLocal(path) {
		return fileCommitNotCommitted, fmt.Errorf("无效的文件相对路径: %q", path)
	}
	if err := ctx.Err(); err != nil {
		return fileCommitNotCommitted, err
	}

	dir := filepath.Dir(path)
	createdDirs, err := prepareCommitBytesParent(root, dir)
	if err != nil {
		return fileCommitNotCommitted, err
	}
	committed := false
	defer func() {
		if !committed {
			cleanupCommitBytesDirs(root, createdDirs)
		}
	}()

	if expectedExists {
		return commitExistingBytesFile(ctx, root, path, string(data), expectedHash, beforeCommit)
	}

	if _, err := root.Lstat(path); err == nil {
		return fileCommitNotCommitted, fmt.Errorf("%w: 新建目标已存在", gitdiff.ErrWriteConflict)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fileCommitNotCommitted, fmt.Errorf("检查新建目标: %w", err)
	}

	temp := filepath.Join(dir, ".walle-write-"+uuid.NewString()+".tmp")
	file, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fileCommitNotCommitted, fmt.Errorf("create staging file: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = root.Remove(temp)
		}
	}()

	n, writeErr := file.Write(data)
	if writeErr == nil && n != len(data) {
		writeErr = io.ErrShortWrite
	}
	if writeErr == nil {
		writeErr = file.Chmod(0o644)
	}
	if writeErr == nil {
		writeErr = file.Sync()
	}
	stageErr := errors.Join(writeErr, file.Close())
	if stageErr != nil {
		return fileCommitNotCommitted, fmt.Errorf("stage file: %w", stageErr)
	}

	if err := ctx.Err(); err != nil {
		return fileCommitNotCommitted, err
	}
	if beforeCommit != nil {
		if err := beforeCommit(); err != nil {
			return fileCommitNotCommitted, fmt.Errorf("提交前复核失败: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return fileCommitNotCommitted, err
	}
	if err := verifyCommitBytesParent(root, dir); err != nil {
		return fileCommitNotCommitted, err
	}

	if err := root.Link(temp, path); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fileCommitNotCommitted, fmt.Errorf("%w: 新建目标已存在: %w", gitdiff.ErrWriteConflict, err)
		}
		return fileCommitNotCommitted, fmt.Errorf("create file: %w", err)
	}
	committed = true
	cleanup = false
	// 硬链接落位后暂存名已不再是目标内容的唯一持有者；删除失败不影响提交结果。
	_ = root.Remove(temp)
	return fileCommitCommitted, nil
}

// commitExistingBytesFile 与 file_write 的覆盖提交保持同一指纹/暂存语义，但允许落位前返回复核错误。
func commitExistingBytesFile(ctx context.Context, root *os.Root, path, content, expectedHash string, beforeCommit func() error) (fileCommitOutcome, error) {
	if err := ctx.Err(); err != nil {
		return fileCommitNotCommitted, err
	}
	writable, err := probeWritableFile(root, path)
	if err != nil {
		return fileCommitNotCommitted, err
	}
	expected, err := fingerprintFile(root, path)
	if err != nil {
		return fileCommitNotCommitted, err
	}
	if !os.SameFile(writable, expected.info) {
		return fileCommitNotCommitted, fmt.Errorf("%w: 写入前目标身份发生变化", gitdiff.ErrWriteConflict)
	}
	if expectedHash != "" && expected.sum != expectedHash {
		return fileCommitNotCommitted, fmt.Errorf("%w: 目标在暂存前已变化", gitdiff.ErrWriteConflict)
	}

	dir := filepath.Dir(path)
	temp := filepath.Join(dir, ".walle-write-"+uuid.NewString()+".tmp")
	file, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fileCommitNotCommitted, fmt.Errorf("create staging file: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = root.Remove(temp)
		}
	}()

	n, writeErr := file.WriteString(content)
	if writeErr == nil && n != len(content) {
		writeErr = io.ErrShortWrite
	}
	if writeErr == nil {
		writeErr = file.Chmod(expected.info.Mode().Perm())
	}
	if writeErr == nil {
		writeErr = file.Sync()
	}
	stageErr := errors.Join(writeErr, file.Close())
	if stageErr != nil {
		return fileCommitNotCommitted, fmt.Errorf("stage file: %w", stageErr)
	}

	current, err := fingerprintFile(root, path)
	if err != nil {
		return fileCommitNotCommitted, fmt.Errorf("verify target before commit: %w", err)
	}
	if !os.SameFile(expected.info, current.info) || expected.sum != current.sum {
		return fileCommitNotCommitted, fmt.Errorf("%w: 目标在暂存期间已变化", gitdiff.ErrWriteConflict)
	}
	if err := ctx.Err(); err != nil {
		return fileCommitNotCommitted, err
	}
	if beforeCommit != nil {
		if err := beforeCommit(); err != nil {
			return fileCommitNotCommitted, fmt.Errorf("提交前复核失败: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return fileCommitNotCommitted, err
	}
	afterCallback, err := fingerprintFile(root, path)
	if err != nil {
		return fileCommitNotCommitted, fmt.Errorf("verify target after pre-commit check: %w", err)
	}
	if !os.SameFile(expected.info, afterCallback.info) || expected.sum != afterCallback.sum {
		return fileCommitNotCommitted, fmt.Errorf("%w: 目标在提交前复核后已变化", gitdiff.ErrWriteConflict)
	}
	if err := root.Rename(temp, path); err != nil {
		after, checkErr := fingerprintFile(root, path)
		if checkErr == nil && os.SameFile(expected.info, after.info) && expected.sum == after.sum {
			return fileCommitNotCommitted, fmt.Errorf("replace file: %w", err)
		}
		cleanup = false
		return fileCommitUnknown, fmt.Errorf("replace file result unknown: %w", err)
	}
	cleanup = false
	return fileCommitCommitted, nil
}

func prepareCommitBytesParent(root *os.Root, dir string) ([]string, error) {
	if dir == "." {
		return nil, nil
	}
	var created []string
	current := ""
	for _, component := range strings.Split(dir, string(filepath.Separator)) {
		current = filepath.Join(current, component)
		info, err := root.Lstat(current)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return nil, fmt.Errorf("拒绝经符号链接写入: %s", current)
			}
			if !info.IsDir() {
				return nil, fmt.Errorf("父路径不是目录: %s", current)
			}
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("检查父目录: %w", err)
		}
		created = append(created, current)
	}
	if len(created) > 0 {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			cleanupCommitBytesDirs(root, created)
			return nil, fmt.Errorf("创建父目录: %w", err)
		}
	}
	return created, nil
}

func verifyCommitBytesParent(root *os.Root, dir string) error {
	if dir == "." {
		return nil
	}
	current := ""
	for _, component := range strings.Split(dir, string(filepath.Separator)) {
		current = filepath.Join(current, component)
		info, err := root.Lstat(current)
		if err != nil {
			return fmt.Errorf("提交前复核父目录: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("拒绝经符号链接写入: %s", current)
		}
		if !info.IsDir() {
			return fmt.Errorf("父路径不是目录: %s", current)
		}
	}
	return nil
}

func cleanupCommitBytesDirs(root *os.Root, created []string) {
	for i := len(created) - 1; i >= 0; i-- {
		// 仅回收本次创建且已为空的目录；外部并发写入产生的非空目录保持不动。
		_ = root.Remove(created[i])
	}
}
