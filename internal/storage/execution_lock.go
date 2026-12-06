package storage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

const executionLockName = ".walle.lock"

// ErrDataDirBusy 表示规范化数据目录已被另一个执行进程持有。
var ErrDataDirBusy = errors.New("data directory is already in use")

// DataDirBusyError 提供数据目录占用时的用户可读信息。
type DataDirBusyError struct {
	Dir string
}

// Error 实现 error，并保留可通过 errors.Is 判断的 ErrDataDirBusy。
func (e *DataDirBusyError) Error() string {
	return fmt.Sprintf("数据目录 %q 正在由另一个 walle 进程使用", e.Dir)
}

// Unwrap 返回数据目录占用哨兵错误。
func (e *DataDirBusyError) Unwrap() error { return ErrDataDirBusy }

// ExecutionLock 持有数据目录的操作系统级独占锁，直到 Release 或进程退出。
type ExecutionLock struct {
	dir         string
	file        *os.File
	releaseOnce sync.Once
	releaseErr  error
}

// Dir 返回锁所属的规范化数据目录。
func (l *ExecutionLock) Dir() string { return l.dir }

// AcquireExecutionLock 对规范化数据目录取得非阻塞独占锁。
// 锁文件保留在磁盘，锁是否有效完全由操作系统判断。
func AcquireExecutionLock(dir string) (*ExecutionLock, error) {
	if dir == "" {
		return nil, fmt.Errorf("acquire execution lock: data dir is required")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve data dir: %w", err)
	}
	canonical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("resolve data dir symlinks: %w", err)
	}

	file, err := os.OpenFile(filepath.Join(canonical, executionLockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open execution lock: %w", err)
	}
	if err := prepareExecutionLockFile(file); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("prepare execution lock: %w", err)
	}
	if err := acquireExecutionLock(file); err != nil {
		_ = file.Close()
		if errors.Is(err, ErrDataDirBusy) {
			return nil, &DataDirBusyError{Dir: canonical}
		}
		return nil, fmt.Errorf("acquire execution lock: %w", err)
	}
	return &ExecutionLock{dir: canonical, file: file}, nil
}

// Release 显式解锁并关闭句柄，重复调用返回同一结果。
func (l *ExecutionLock) Release() error {
	if l == nil {
		return nil
	}
	l.releaseOnce.Do(func() {
		if l.file == nil {
			return
		}
		l.releaseErr = releaseExecutionLock(l.file)
		l.releaseErr = errors.Join(l.releaseErr, l.file.Close())
	})
	return l.releaseErr
}
