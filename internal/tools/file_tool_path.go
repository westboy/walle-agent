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
	close            func() error
}

var errToolPathOutsideWorkspace = errors.New("目标不在已授权工作区内")

// ErrFileTooLarge 表示工具读取超过安全上限，避免大文件耗尽桌面应用内存。
var ErrFileTooLarge = errors.New("文件超过可读取大小限制")

func rejectedToolPath(err error) error {
	return fmt.Errorf("%w: %w，请改用已授权工作区内的相对路径", ErrToolRejected, err)
}

// safePathResolveReason 把可能携带宿主绝对路径的底层解析错误收敛为固定安全原因，避免拒绝文本或回执泄露宿主目录布局。
func safePathResolveReason(err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return errors.New("目标文件或目录不存在")
	case errors.Is(err, os.ErrPermission):
		return errors.New("目标路径无访问权限")
	default:
		return errors.New("目标路径无法在工作区内安全解析（可能存在符号链接/Junction 越界、非普通路径或目录不可读）")
	}
}

// ValidateFileWriteTarget 在写入操作登记前识别普通路径拒绝，避免为不会执行的调用留下待结算记录。
func ValidateFileWriteTarget(ctx context.Context, fallback, path string) error {
	if !filepath.IsAbs(path) {
		if !filepath.IsLocal(path) {
			return rejectedToolPath(errors.New("项目外目标需要显式绝对路径"))
		}
		return nil
	}
	primary, ok := WorkspaceFrom(ctx, fallback)
	if !ok {
		return nil
	}
	if _, err := ResolvePath(primary, path); err == nil {
		return nil
	}
	rc, _ := RunContextFrom(ctx)
	if rc != nil && rc.AdditionalRoots != nil {
		_, _, err := rc.AdditionalRoots.ResolveAbsolutePath(ctx, rc.ConversationID, path)
		switch {
		case err == nil:
			return fmt.Errorf("%w: %w，请改用单轮完全访问", ErrToolRejected, workspacepkg.ErrWorkspaceRootReadOnly)
		case errors.Is(err, workspacepkg.ErrWorkspaceRootNotFound):
			return rejectedToolPath(err)
		case errors.Is(err, workspacepkg.ErrWorkspaceRootRevoked), errors.Is(err, workspacepkg.ErrWorkspaceRootInvalid):
			return errors.New("目标附加工作区根已撤销或失效，本次拒绝访问且不回退；请改用主工作区内或仍有效的路径")
		default:
			return rejectedToolPath(safePathResolveReason(err))
		}
	}
	if rc != nil && rc.Source != "" && rc.Source != storage.RunSourceChat {
		return rejectedToolPath(workspacepkg.ErrWorkspaceRootSourceDenied)
	}
	return rejectedToolPath(errToolPathOutsideWorkspace)
}

func absolutePathOutsideWorkspace(ctx context.Context, fallback, path string) bool {
	workspace, ok := WorkspaceFrom(ctx, fallback)
	if !ok || workspace == "" || !filepath.IsAbs(path) {
		return false
	}
	workspaceAbs, err := filepath.Abs(workspace)
	if err != nil {
		return false
	}
	pathAbs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	relative, err := filepath.Rel(workspaceAbs, pathAbs)
	return err != nil || !filepath.IsLocal(relative)
}

// OpenFileToolPath 按工具类别选择路径入口：六类宿主工具可进入宿主分支，
// 其他工具即使处于完全访问 Run 也只能使用工作区与显式附加根。
func OpenFileToolPath(ctx context.Context, toolName, fallback, path string) (*FileToolPath, error) {
	if IsHostAccessToolName(toolName) {
		return OpenHostFileToolPath(ctx, toolName, fallback, path)
	}
	return OpenWorkspaceFileToolPath(ctx, fallback, path)
}

// OpenWorkspaceFileToolPath 解析主工作区和显式只读附加根，不要求宿主 grant。
func OpenWorkspaceFileToolPath(ctx context.Context, fallback, path string) (*FileToolPath, error) {
	if !filepath.IsAbs(path) && !filepath.IsLocal(path) {
		return nil, rejectedToolPath(errors.New("项目外目标需要显式绝对路径"))
	}
	root, rel, primaryErr := OpenWorkspacePath(ctx, fallback, path)
	if primaryErr == nil {
		if primary, ok := WorkspaceFrom(ctx, fallback); ok {
			if err := verifyOpenedWorkspaceRoot(root, primary); err != nil {
				_ = root.Close()
				return nil, fmt.Errorf("%w: %w", ErrWorkspaceIdentity, err)
			}
		}
		return &FileToolPath{Root: root, Relative: rel, close: closeFileToolHandle(ctx, root, false)}, nil
	}
	rc, _ := RunContextFrom(ctx)
	if filepath.IsAbs(path) && rc != nil && rc.AdditionalRoots != nil {
		resolved, relative, resolveErr := rc.AdditionalRoots.ResolveAbsolutePath(ctx, rc.ConversationID, path)
		if resolveErr != nil {
			switch {
			case errors.Is(resolveErr, workspacepkg.ErrWorkspaceRootNotFound):
				return nil, rejectedToolPath(resolveErr)
			case errors.Is(resolveErr, workspacepkg.ErrWorkspaceRootRevoked), errors.Is(resolveErr, workspacepkg.ErrWorkspaceRootInvalid):
				return nil, rejectedToolPath(errors.New("目标附加工作区根已撤销或失效，拒绝访问"))
			default:
				return nil, rejectedToolPath(resolveErr)
			}
		}
		additionalRoot, opened, err := rc.AdditionalRoots.OpenRoot(ctx, rc.ConversationID, resolved.ID)
		if err != nil {
			if errors.Is(err, workspacepkg.ErrWorkspaceRootRevoked) || errors.Is(err, workspacepkg.ErrWorkspaceRootInvalid) {
				return nil, rejectedToolPath(errors.New("附加工作区根已失效或被撤销，拒绝访问"))
			}
			return nil, rejectedToolPath(safePathResolveReason(err))
		}
		return &FileToolPath{Root: additionalRoot, Relative: relative, additionalRootID: opened.ID,
			close: closeFileToolHandle(ctx, additionalRoot, false)}, nil
	}
	if filepath.IsAbs(path) && rc != nil && rc.Source != "" && rc.Source != storage.RunSourceChat {
		return nil, rejectedToolPath(workspacepkg.ErrWorkspaceRootSourceDenied)
	}
	if absolutePathOutsideWorkspace(ctx, fallback, path) {
		return nil, rejectedToolPath(errToolPathOutsideWorkspace)
	}
	return nil, rejectedToolPath(safePathResolveReason(primaryErr))
}

// OpenHostFileToolPath 只供六类宿主工具使用，必须持有有效的完全访问 call key。
func OpenHostFileToolPath(ctx context.Context, toolName, fallback, path string) (*FileToolPath, error) {
	if !IsHostAccessToolName(toolName) {
		return nil, errFullAccessScope
	}
	fullAccess, err := FullAccessInvocation(ctx, toolName)
	if err != nil {
		return nil, err
	}
	if !fullAccess {
		return OpenWorkspaceFileToolPath(ctx, fallback, path)
	}
	if !filepath.IsAbs(path) {
		if !filepath.IsLocal(path) {
			return nil, rejectedToolPath(errors.New("项目外目标需要显式绝对路径"))
		}
		root, rel, err := OpenWorkspacePath(ctx, fallback, path)
		if err != nil {
			return nil, rejectedToolPath(safePathResolveReason(err))
		}
		if primary, ok := WorkspaceFrom(ctx, fallback); ok {
			if err := verifyOpenedWorkspaceRoot(root, primary); err != nil {
				_ = root.Close()
				return nil, fmt.Errorf("%w: %w", ErrWorkspaceIdentity, err)
			}
		}
		return &FileToolPath{Root: root, Relative: rel, fullAccess: true, close: closeFileToolHandle(ctx, root, true)}, nil
	}
	path = filepath.Clean(path)
	if workspace, ok := WorkspaceFrom(ctx, fallback); ok && workspace != "" {
		if rel, err := filepath.Rel(workspace, path); err == nil && filepath.IsLocal(rel) {
			root, relative, err := OpenWorkspacePath(ctx, fallback, path)
			if err != nil {
				return nil, rejectedToolPath(safePathResolveReason(err))
			}
			if err := verifyOpenedWorkspaceRoot(root, workspace); err != nil {
				_ = root.Close()
				return nil, fmt.Errorf("%w: %w", ErrWorkspaceIdentity, err)
			}
			return &FileToolPath{Root: root, Relative: relative, fullAccess: true, close: closeFileToolHandle(ctx, root, true)}, nil
		}
	}
	if !regularHostPath(path) {
		return nil, rejectedToolPath(errors.New("只允许本地或共享文件系统的绝对路径"))
	}
	parent, rel, err := hostFileParent(path)
	if err != nil {
		return nil, err
	}
	if !regularHostPath(parent) || !filepath.IsLocal(rel) {
		return nil, rejectedToolPath(errors.New("宿主路径无法安全定位"))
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

func verifyOpenedWorkspaceRoot(root *os.Root, workspace string) error {
	opened, err := root.Stat(".")
	if err != nil {
		return err
	}
	current, err := os.Stat(workspace)
	if err != nil {
		return err
	}
	if !os.SameFile(opened, current) {
		return fmt.Errorf("打开主工作区时目录身份发生变化")
	}
	return nil
}

// Close 收回目录句柄并解除撤回监听。
func (p *FileToolPath) Close() { _ = p.close() }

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

// IsHostPath 表示当前路径位于主工作区之外，不能作为任务交付证据。
func (p *FileToolPath) IsHostPath() bool { return p.hostPath }

// TrackHandle 在完全访问撤回或到期时关闭已打开的文件，并返回本次关闭的结果。
func (p *FileToolPath) TrackHandle(ctx context.Context, file *os.File) func() error {
	return closeFileToolHandle(ctx, file, p.fullAccess)
}

// ReadFile 保留普通文件读取行为；完全访问读取额外跟踪已取得的文件句柄。
func (p *FileToolPath) ReadFile(ctx context.Context, rel string) ([]byte, error) {
	return p.readFile(ctx, rel, -1)
}

// ReadFileLimited 在安全字节上限内读取文件；完全访问仍跟踪句柄并复核主根身份。
func (p *FileToolPath) ReadFileLimited(ctx context.Context, rel string, maxBytes int64) ([]byte, error) {
	return p.readFile(ctx, rel, maxBytes)
}

func (p *FileToolPath) readFile(ctx context.Context, rel string, maxBytes int64) ([]byte, error) {
	if !p.fullAccess {
		if maxBytes < 0 {
			return p.Root.ReadFile(rel)
		}
		file, err := p.Root.Open(rel)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		return readLimitedFile(file, maxBytes)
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
	if err := verifyPrimaryReadIdentity(p.Root, rel, info); err != nil {
		return nil, err
	}
	if maxBytes < 0 {
		return io.ReadAll(file)
	}
	return readLimitedFile(file, maxBytes)
}

func readLimitedFile(file *os.File, maxBytes int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrFileTooLarge
	}
	return data, nil
}

func verifyPrimaryReadIdentity(root *os.Root, rel string, opened os.FileInfo) error {
	current := ""
	for _, part := range strings.Split(filepath.Clean(rel), string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		info, err := root.Lstat(current)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("主根读取证据不接受链接或 Junction")
		}
	}
	last, err := root.Lstat(filepath.Clean(rel))
	if err != nil {
		return err
	}
	if !os.SameFile(opened, last) {
		return fmt.Errorf("主根读取证据的目标身份发生变化")
	}
	return nil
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

func closeFileToolHandle(ctx context.Context, closer io.Closer, fullAccess bool) func() error {
	var closeErr error
	closeHandle := sync.OnceFunc(func() { closeErr = closer.Close() })
	if !fullAccess {
		return func() error {
			closeHandle()
			return closeErr
		}
	}
	stop := context.AfterFunc(ctx, closeHandle)
	return func() error {
		stop()
		closeHandle()
		return closeErr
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
