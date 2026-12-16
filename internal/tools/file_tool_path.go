package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"walle-agent/internal/storage"
	workspacepkg "walle-agent/internal/workspace"
)

// FileToolPath 把文件操作限定为相对于已经打开的目录句柄。
type FileToolPath struct {
	Root             *os.Root
	Relative         string
	fullAccess       bool
	hostPath         bool
	additionalRootID string
	close            func()
}

// OpenFileToolPath 解读现有工作区路径，或在已准入的完全访问调用中解读显式宿主路径。
func OpenFileToolPath(ctx context.Context, toolName, fallback, path string) (*FileToolPath, error) {
	fullAccess, err := FullAccessInvocation(ctx, toolName)
	if err != nil {
		return nil, err
	}
	if !fullAccess {
		root, rel, primaryErr := OpenWorkspacePath(ctx, fallback, path)
		if primaryErr == nil {
			return &FileToolPath{Root: root, Relative: rel, close: closeFileToolHandle(ctx, root, false)}, nil
		}
		rc, _ := RunContextFrom(ctx)
		if filepath.IsAbs(path) && rc != nil && rc.AdditionalRoots != nil {
			resolved, relative, resolveErr := rc.AdditionalRoots.ResolveAbsolutePath(ctx, rc.ConversationID, path)
			if resolveErr != nil {
				return nil, fmt.Errorf("%w: %w", ErrOperationScope, resolveErr)
			}
			additionalRoot, opened, err := rc.AdditionalRoots.OpenRoot(ctx, rc.ConversationID, resolved.ID)
			if err != nil {
				return nil, fmt.Errorf("打开附加工作区: %w", err)
			}
			return &FileToolPath{Root: additionalRoot, Relative: relative, additionalRootID: opened.ID,
				close: closeFileToolHandle(ctx, additionalRoot, false)}, nil
		}
		if filepath.IsAbs(path) && rc != nil && rc.Source != "" && rc.Source != storage.RunSourceChat {
			return nil, fmt.Errorf("%w: %w", ErrOperationScope, workspacepkg.ErrWorkspaceRootSourceDenied)
		}
		return nil, primaryErr
	}
	if !filepath.IsAbs(path) {
		if !filepath.IsLocal(path) {
			return nil, fmt.Errorf("项目外目标需要显式绝对路径")
		}
		root, rel, err := OpenWorkspacePath(ctx, fallback, path)
		if err != nil {
			return nil, err
		}
		return &FileToolPath{Root: root, Relative: rel, fullAccess: true, close: closeFileToolHandle(ctx, root, true)}, nil
	}
	path = filepath.Clean(path)
	if !regularHostPath(path) {
		return nil, fmt.Errorf("只允许本地或共享文件系统的绝对路径")
	}
	parent, rel, err := hostFileParent(path)
	if err != nil {
		return nil, err
	}
	if !regularHostPath(parent) || !filepath.IsLocal(rel) {
		return nil, fmt.Errorf("宿主路径无法安全定位")
	}
	if _, err := FullAccessInvocation(ctx, toolName); err != nil {
		return nil, err
	}
	before, err := os.Stat(parent)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return nil, err
	}
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(before, actual) {
		_ = root.Close()
		return nil, fmt.Errorf("打开宿主路径时目录身份发生变化")
	}
	return &FileToolPath{Root: root, Relative: rel, fullAccess: true, hostPath: true, close: closeFileToolHandle(ctx, root, true)}, nil
}

// Close 收回目录句柄并解除撤回监听。
func (p *FileToolPath) Close() { p.close() }

// DisplayPath 显示工具结果所使用的工作区相对路径或宿主绝对路径。
func (p *FileToolPath) DisplayPath(rel string) string {
	if p.additionalRootID != "" {
		return "additional://" + p.additionalRootID + "/" + filepath.ToSlash(rel)
	}
	if p.hostPath {
		rel = filepath.Join(p.Root.Name(), rel)
	}
	return filepath.ToSlash(rel)
}

// IsAdditionalRoot 表示当前路径来自显式只读附加工作区。
func (p *FileToolPath) IsAdditionalRoot() bool { return p.additionalRootID != "" }

// TrackHandle 在完全访问撤回或到期时关闭已打开的文件。
func (p *FileToolPath) TrackHandle(ctx context.Context, file *os.File) func() {
	return closeFileToolHandle(ctx, file, p.fullAccess)
}

// ReadFile 保留普通文件读取行为；完全访问读取额外跟踪已取得的文件句柄。
func (p *FileToolPath) ReadFile(ctx context.Context, rel string) ([]byte, error) {
	if !p.fullAccess {
		return p.Root.ReadFile(rel)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := p.Root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer p.TrackHandle(ctx, file)()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("只支持读取普通文件")
	}
	return io.ReadAll(file)
}

// EvidencePath 返回工作区相对证据或已打开宿主文件的绝对证据。
func (p *FileToolPath) EvidencePath(file *os.File, workspace string) (string, error) {
	if !p.fullAccess {
		return filepath.ToSlash(p.Relative), nil
	}
	actual, err := openedFilePath(file)
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(workspace, actual); err == nil && filepath.IsLocal(rel) {
		return filepath.ToSlash(rel), nil
	}
	return filepath.ToSlash(actual), nil
}

// IsFullAccess 表示此路径的句柄需要参与本轮授权的撤回和到期。
func (p *FileToolPath) IsFullAccess() bool { return p.fullAccess }

func closeFileToolHandle(ctx context.Context, closer io.Closer, fullAccess bool) func() {
	if !fullAccess {
		return func() { _ = closer.Close() }
	}
	closeHandle := sync.OnceFunc(func() { _ = closer.Close() })
	stop := context.AfterFunc(ctx, closeHandle)
	return func() {
		stop()
		closeHandle()
	}
}

func regularHostPath(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	if filepath.Separator == '\\' {
		path = filepath.FromSlash(path)
		if strings.HasPrefix(path, `\\?\`) || strings.HasPrefix(path, `\\.\`) {
			return false
		}
		rel := strings.TrimPrefix(path, filepath.VolumeName(path))
		rel = strings.TrimLeft(rel, `\`)
		return rel == "" || filepath.IsLocal(rel)
	}
	return true
}

// hostFileParent 解析已存在的链接，再打开真实目标的最近父目录。不存在的尾部保留给创建操作。
func hostFileParent(path string) (string, string, error) {
	for candidate := path; ; candidate = filepath.Dir(candidate) {
		actual, err := filepath.EvalSymlinks(candidate)
		if err == nil {
			rel, err := filepath.Rel(candidate, path)
			if err != nil {
				return "", "", err
			}
			info, err := os.Stat(actual)
			if err != nil {
				return "", "", err
			}
			if info.IsDir() {
				return actual, rel, nil
			}
			if rel != "." {
				return "", "", fmt.Errorf("宿主路径的父路径不是目录")
			}
			return filepath.Dir(actual), filepath.Base(actual), nil
		}
		if !errors.Is(err, os.ErrNotExist) || filepath.Dir(candidate) == candidate {
			return "", "", err
		}
		if _, statErr := os.Lstat(candidate); !errors.Is(statErr, os.ErrNotExist) {
			return "", "", err
		}
	}
}
