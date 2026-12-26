package tools

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
)

// WorkspaceObserver 接收工具实际使用的工作区读取结果，供规划前后复核。
type WorkspaceObserver interface {
	ObserveFile(relative string, data []byte) error
	ObserveMissingFile(relative string) error
	ObserveDirectory(relative string, entries []fs.DirEntry) error
}

type workspaceObserverKey struct{}

// WithWorkspaceObserver 为一次规划注入只读观察者，普通 Run 不受影响。
func WithWorkspaceObserver(ctx context.Context, observer WorkspaceObserver) context.Context {
	return context.WithValue(ctx, workspaceObserverKey{}, observer)
}

// HasWorkspaceObserver 判断当前调用是否需要把实际读取交给规划基线观察者。
func HasWorkspaceObserver(ctx context.Context) bool {
	observer, _ := ctx.Value(workspaceObserverKey{}).(WorkspaceObserver)
	return observer != nil
}

// ObserveWorkspaceFile 将读取到的同一份数据（或不存在状态）交给观察者。
func ObserveWorkspaceFile(ctx context.Context, relative string, data []byte, readErr error) error {
	observer, _ := ctx.Value(workspaceObserverKey{}).(WorkspaceObserver)
	if observer == nil {
		return readErr
	}
	relative = filepath.ToSlash(relative)
	if readErr == nil {
		return observer.ObserveFile(relative, data)
	}
	if errors.Is(readErr, fs.ErrNotExist) {
		if err := observer.ObserveMissingFile(relative); err != nil {
			return errors.Join(readErr, err)
		}
	}
	return readErr
}

// ObserveWorkspaceFS 为目录遍历和搜索记录实际读取的数据，不改变原文件系统的根。
func ObserveWorkspaceFS(ctx context.Context, root fs.FS) fs.FS {
	observer, _ := ctx.Value(workspaceObserverKey{}).(WorkspaceObserver)
	if observer == nil {
		return root
	}
	return observedWorkspaceFS{FS: root, ctx: ctx, observer: observer}
}

type observedWorkspaceFS struct {
	fs.FS
	ctx      context.Context
	observer WorkspaceObserver
}

func (root observedWorkspaceFS) ReadFile(name string) ([]byte, error) {
	data, err := fs.ReadFile(root.FS, name)
	return data, ObserveWorkspaceFile(root.ctx, name, data, err)
}

func (root observedWorkspaceFS) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(root.FS, name)
	if err != nil {
		return nil, ObserveWorkspaceFile(root.ctx, name, nil, err)
	}
	if err := root.observer.ObserveDirectory(name, entries); err != nil {
		return nil, err
	}
	return entries, nil
}

// ReadDirLimit 让目录工具在观察真实读取的同时限制单层条目数。
func (root observedWorkspaceFS) ReadDirLimit(name string, limit int) ([]fs.DirEntry, error) {
	if limit <= 0 {
		return root.ReadDir(name)
	}
	file, err := root.FS.Open(name)
	if err != nil {
		return nil, ObserveWorkspaceFile(root.ctx, name, nil, err)
	}
	defer file.Close()
	reader, ok := file.(fs.ReadDirFile)
	if !ok {
		return root.ReadDir(name)
	}
	entries, readErr := reader.ReadDir(limit)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return nil, ObserveWorkspaceFile(root.ctx, name, nil, readErr)
	}
	if err := root.observer.ObserveDirectory(name, entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func (root observedWorkspaceFS) Stat(name string) (fs.FileInfo, error) {
	info, err := fs.Stat(root.FS, name)
	if err != nil {
		return nil, ObserveWorkspaceFile(root.ctx, name, nil, err)
	}
	return info, nil
}
