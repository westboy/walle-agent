package builtin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"walle-agent/internal/gitdiff"

	"github.com/google/uuid"
)

type fileCommitOutcome uint8

const (
	fileCommitNotCommitted fileCommitOutcome = iota
	fileCommitCommitted
	fileCommitUnknown
)

type fileCommitFingerprint struct {
	info os.FileInfo
	sum  string
}

// commitExistingFile 只替换已有普通文件；暂存和同步失败时目标保持不变，替换结果无法判定时保留未知语义。
func commitExistingFile(ctx context.Context, root *os.Root, path, content, expectedHash string, beforeCommit func()) (fileCommitOutcome, error) {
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
		writeErr = file.Chmod(expected.info.Mode() & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky))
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
		beforeCommit()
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

func probeWritableFile(root *os.Root, path string) (os.FileInfo, error) {
	file, err := root.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return nil, err
	}
	info, statErr := file.Stat()
	closeErr := file.Close()
	if err := errors.Join(statErr, closeErr); err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("只支持写入普通文件")
	}
	return info, nil
}

func fingerprintFile(root *os.Root, path string) (fileCommitFingerprint, error) {
	file, err := root.Open(path)
	if err != nil {
		return fileCommitFingerprint{}, err
	}
	info, statErr := file.Stat()
	var sum string
	if statErr == nil {
		if !info.Mode().IsRegular() {
			statErr = fmt.Errorf("只支持读取普通文件")
		} else {
			hash := sha256.New()
			_, statErr = io.Copy(hash, file)
			if statErr == nil {
				sum = hex.EncodeToString(hash.Sum(nil))
			}
		}
	}
	closeErr := file.Close()
	if err := errors.Join(statErr, closeErr); err != nil {
		return fileCommitFingerprint{}, err
	}
	current, err := root.Lstat(path)
	if err != nil {
		return fileCommitFingerprint{}, err
	}
	if !os.SameFile(info, current) {
		return fileCommitFingerprint{}, fmt.Errorf("读取时目标身份发生变化")
	}
	return fileCommitFingerprint{info: info, sum: sum}, nil
}
