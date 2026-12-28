// Package workspace 提供项目目录编排、规范化路径去重与会话有效根解析。
package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"walle-agent/internal/storage"
)

var (
	// ErrInvalidWorkspaceMode 表示会话目录模式不受支持。
	ErrInvalidWorkspaceMode = errors.New("invalid conversation workspace mode")
	// ErrWorkspaceUnbound 表示会话未绑定本地目录。
	ErrWorkspaceUnbound = errors.New("conversation workspace is not bound")
	// ErrWorkspaceRootNotFound 表示附加根不存在或不属于当前会话。
	ErrWorkspaceRootNotFound = errors.New("附加工作区不存在")
	// ErrWorkspaceRootRevoked 表示附加根已被撤销。
	ErrWorkspaceRootRevoked = errors.New("附加工作区已撤销")
	// ErrWorkspaceRootInvalid 表示附加根目录身份已失效。
	ErrWorkspaceRootInvalid = errors.New("附加工作区目录已失效")
	// ErrWorkspaceIdentityInvalid 表示主工作区目录身份已变化或被替换。
	ErrWorkspaceIdentityInvalid = errors.New("主工作区目录身份已变化，请重新选择项目目录")
	// ErrWorkspaceNotDirectory 表示主工作区有效根路径已被普通文件等非目录对象替代（区别于暂时 I/O 错误，供上层判定身份失效）。
	ErrWorkspaceNotDirectory = errors.New("主工作区路径不是目录")
	// ErrWorkspaceRootReadOnly 表示附加根不允许写入。
	ErrWorkspaceRootReadOnly = errors.New("附加工作区为只读")
	// ErrWorkspaceRootSourceDenied 表示当前执行来源不能使用附加根。
	ErrWorkspaceRootSourceDenied = errors.New("当前执行来源不能使用附加工作区")
	// ErrEmptyProjectName 表示项目显示名为空。
	ErrEmptyProjectName = errors.New("project name is required")
)

// EffectiveWorkspace 是某次请求实际使用的工作区根。
type EffectiveWorkspace struct {
	ConversationID string
	ProjectID      string
	Mode           string
	Path           string
	Identity       string
}

// RootKind 区分会话主工作区与显式只读附加工作区。
type RootKind string

const (
	RootPrimary    RootKind = "primary"
	RootAdditional RootKind = "additional"
)

// ResolvedRoot 是已通过目录身份复核的当前会话根。
type ResolvedRoot struct {
	ID, ConversationID, ProjectID, Path, DisplayName, Source string
	Identity                                                 string
	Kind                                                     RootKind
}

// Manager 编排项目登记、会话绑定和目录校验。
type Manager struct {
	projects      *storage.ProjectRepo
	conversations *storage.ConversationRepo
}

// NewManager 创建项目领域管理器。
func NewManager(projects *storage.ProjectRepo, conversations *storage.ConversationRepo) *Manager {
	return &Manager{projects: projects, conversations: conversations}
}

// CanonicalizeDirectory 校验目录存在、为目录且可访问，并返回规范路径与平台等价 key。
func CanonicalizeDirectory(path string) (string, string, error) {
	canonical, key, _, err := CanonicalizeDirectoryWithIdentity(path)
	return canonical, key, err
}

// DirectoryIdentityFromRoot 返回已打开根句柄的稳定目录身份，避免缓存键依赖宿主路径。
func DirectoryIdentityFromRoot(root *os.Root) (string, error) {
	if root == nil {
		return "", fmt.Errorf("工作区根句柄为空")
	}
	return directoryIdentityFromRoot(root)
}

// CanonicalizeDirectoryWithIdentity 在同一个根句柄上核验路径与目录身份，避免检查期间路径被替换。
func CanonicalizeDirectoryWithIdentity(path string) (string, string, string, error) {
	if strings.TrimSpace(path) == "" {
		return "", "", "", fmt.Errorf("workspace path is required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", "", "", fmt.Errorf("resolve workspace path: %w", err)
	}
	canonical, err := resolveFinalPath(abs)
	if err != nil {
		return "", "", "", fmt.Errorf("resolve workspace symlinks: %w", err)
	}
	info, err := os.Stat(canonical)
	if err != nil {
		return "", "", "", fmt.Errorf("stat workspace: %w", err)
	}
	if !info.IsDir() {
		return "", "", "", fmt.Errorf("workspace path %q is not a directory: %w", canonical, ErrWorkspaceNotDirectory)
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return "", "", "", fmt.Errorf("open workspace: %w", err)
	}
	identity, identityErr := directoryIdentityFromRoot(root)
	closeErr := root.Close()
	if identityErr != nil {
		return "", "", "", fmt.Errorf("inspect workspace identity: %w", identityErr)
	}
	if closeErr != nil {
		return "", "", "", fmt.Errorf("close workspace: %w", closeErr)
	}

	key := filepath.ToSlash(filepath.Clean(canonical))
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	return canonical, key, identity, nil
}

// OpenProject 创建或重开项目；同目录并发调用由 path_key 唯一约束收口。
func (m *Manager) OpenProject(ctx context.Context, path, name string) (*storage.Project, error) {
	canonical, key, identity, err := CanonicalizeDirectoryWithIdentity(path)
	if err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = filepath.Base(canonical)
		if name == "." || name == string(filepath.Separator) {
			name = canonical
		}
	}
	if name == "" {
		return nil, ErrEmptyProjectName
	}
	project, err := m.projects.Open(ctx, canonical, key, name, identity)
	if errors.Is(err, storage.ErrProjectWorkspaceChanged) {
		return nil, fmt.Errorf("%w: %w", ErrWorkspaceIdentityInvalid, err)
	}
	return project, err
}

// ListProjects 返回项目列表。
func (m *Manager) ListProjects(ctx context.Context, includeClosed bool) ([]storage.Project, error) {
	return m.projects.List(ctx, includeClosed)
}

// GetProject 返回单个项目。
func (m *Manager) GetProject(ctx context.Context, projectID string) (*storage.Project, error) {
	return m.projects.Get(ctx, projectID)
}

// RenameProject 修改项目显示名。
func (m *Manager) RenameProject(ctx context.Context, projectID, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return ErrEmptyProjectName
	}
	return m.projects.Rename(ctx, projectID, name)
}

// CloseProject 关闭或重开项目入口，不删除历史。
func (m *Manager) CloseProject(ctx context.Context, projectID string, closed bool) error {
	return m.projects.SetClosed(ctx, projectID, closed)
}

// CreateProjectConversation 在项目内创建绑定目录的会话；项目内已有空对话时复用。
func (m *Manager) CreateProjectConversation(ctx context.Context, projectID string, conversation *storage.Conversation) (*storage.Conversation, error) {
	if conversation == nil {
		return nil, fmt.Errorf("conversation is required")
	}
	project, err := m.projects.Get(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if project.Identity == "" {
		_, key, identity, err := CanonicalizeDirectoryWithIdentity(project.Path)
		if err != nil || key != project.PathKey {
			return nil, ErrWorkspaceIdentityInvalid
		}
		if err := m.projects.EnsureIdentity(ctx, projectID, identity); err != nil {
			if errors.Is(err, storage.ErrProjectWorkspaceChanged) {
				return nil, fmt.Errorf("%w: %w", ErrWorkspaceIdentityInvalid, err)
			}
			return nil, err
		}
	}
	return m.projects.CreateConversationForProject(ctx, projectID, conversation)
}

// BindConversationWorkspace 为未绑定会话显式选择固定目录并返回更新后的会话。
func (m *Manager) BindConversationWorkspace(ctx context.Context, conversationID, path string) (*storage.Conversation, error) {
	canonical, _, identity, err := CanonicalizeDirectoryWithIdentity(path)
	if err != nil {
		return nil, err
	}
	if err := m.projects.BindWorkspace(ctx, conversationID, canonical, identity); err != nil {
		return nil, err
	}
	return m.conversations.Get(ctx, conversationID)
}

// Resolver 按会话持久状态解析有效根。
type Resolver struct {
	conversations *storage.ConversationRepo
	projects      *storage.ProjectRepo
	defaultRoot   string
	roots         *storage.WorkspaceRootRepo
}

// NewResolver 创建会话根解析器；可选仓储用于显式只读附加根。
func NewResolver(conversations *storage.ConversationRepo, defaultRoot string, roots ...*storage.WorkspaceRootRepo) *Resolver {
	resolver := &Resolver{conversations: conversations, defaultRoot: defaultRoot}
	if len(roots) > 0 {
		resolver.roots = roots[0]
	}
	return resolver
}

// NewResolverWithProjects 同时注入项目状态，用于附加根拒绝已关闭项目。
func NewResolverWithProjects(conversations *storage.ConversationRepo, projects *storage.ProjectRepo, defaultRoot string, roots *storage.WorkspaceRootRepo) *Resolver {
	return &Resolver{conversations: conversations, projects: projects, defaultRoot: defaultRoot, roots: roots}
}

// Resolve 返回会话有效根；未绑定会话返回空 Path，目录身份变化时不会回退。
func (r *Resolver) Resolve(ctx context.Context, conversationID string) (EffectiveWorkspace, error) {
	conversation, err := r.conversations.Get(ctx, conversationID)
	if err != nil {
		return EffectiveWorkspace{}, err
	}
	result := EffectiveWorkspace{ConversationID: conversation.ID, ProjectID: conversation.ProjectID, Mode: conversation.WorkspaceMode}
	switch conversation.WorkspaceMode {
	case storage.WorkspaceUnbound:
		return result, nil
	case storage.WorkspaceBound:
		canonical, _, identity, err := CanonicalizeDirectoryWithIdentity(conversation.WorkspacePath)
		if err != nil {
			return EffectiveWorkspace{}, err
		}
		if conversation.WorkspaceIdentity == "" {
			if err := r.conversations.SetWorkspaceIdentity(ctx, conversation.ID, conversation.WorkspaceMode, conversation.WorkspacePath, identity); err != nil {
				if errors.Is(err, storage.ErrTaskConflict) {
					return EffectiveWorkspace{}, ErrWorkspaceIdentityInvalid
				}
				return EffectiveWorkspace{}, err
			}
		} else if conversation.WorkspaceIdentity != identity {
			return EffectiveWorkspace{}, ErrWorkspaceIdentityInvalid
		}
		result.Path = canonical
		result.Identity = identity
		return result, nil
	case storage.WorkspaceLegacy:
		canonical, _, identity, err := CanonicalizeDirectoryWithIdentity(r.defaultRoot)
		if err != nil {
			return EffectiveWorkspace{}, err
		}
		if conversation.WorkspaceIdentity == "" {
			if err := r.conversations.SetWorkspaceIdentity(ctx, conversation.ID, conversation.WorkspaceMode, conversation.WorkspacePath, identity); err != nil {
				if errors.Is(err, storage.ErrTaskConflict) {
					return EffectiveWorkspace{}, ErrWorkspaceIdentityInvalid
				}
				return EffectiveWorkspace{}, err
			}
		} else if conversation.WorkspaceIdentity != identity {
			return EffectiveWorkspace{}, ErrWorkspaceIdentityInvalid
		}
		result.Path = canonical
		result.Identity = identity
		return result, nil
	default:
		return EffectiveWorkspace{}, fmt.Errorf("%w: %q", ErrInvalidWorkspaceMode, conversation.WorkspaceMode)
	}
}

// ResolveRoot 按主根或附加根 ID 返回已复核目录。
func (r *Resolver) ResolveRoot(ctx context.Context, conversationID, rootID string) (ResolvedRoot, error) {
	root, resolved, err := r.OpenRoot(ctx, conversationID, rootID)
	if root != nil {
		_ = root.Close()
	}
	return resolved, err
}

// OpenRoot 返回完成身份复核的根句柄，调用者负责关闭。
func (r *Resolver) OpenRoot(ctx context.Context, conversationID, rootID string) (*os.Root, ResolvedRoot, error) {
	if rootID == "" || rootID == string(RootPrimary) {
		primary, err := r.Resolve(ctx, conversationID)
		if err != nil {
			return nil, ResolvedRoot{}, err
		}
		if primary.Mode == storage.WorkspaceUnbound || primary.Path == "" {
			return nil, ResolvedRoot{}, ErrWorkspaceUnbound
		}
		root, err := os.OpenRoot(primary.Path)
		if err != nil {
			return nil, ResolvedRoot{}, err
		}
		info, err := root.Stat(".")
		if err != nil || !info.IsDir() {
			_ = root.Close()
			return nil, ResolvedRoot{}, ErrWorkspaceIdentityInvalid
		}
		identity, err := directoryIdentityFromRoot(root)
		if err != nil || identity != primary.Identity {
			_ = root.Close()
			return nil, ResolvedRoot{}, ErrWorkspaceIdentityInvalid
		}
		return root, ResolvedRoot{ID: string(RootPrimary), ConversationID: primary.ConversationID, ProjectID: primary.ProjectID,
			Path: primary.Path, Identity: primary.Identity, DisplayName: "主工作区", Source: "primary", Kind: RootPrimary}, nil
	}
	if r.roots == nil {
		return nil, ResolvedRoot{}, ErrWorkspaceRootNotFound
	}
	stored, err := r.roots.Get(ctx, conversationID, rootID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return nil, ResolvedRoot{}, ErrWorkspaceRootNotFound
		}
		return nil, ResolvedRoot{}, err
	}
	if stored.Status == storage.WorkspaceRootRevoked {
		return nil, ResolvedRoot{}, ErrWorkspaceRootRevoked
	}
	if stored.Status == storage.WorkspaceRootInvalid {
		return nil, ResolvedRoot{}, ErrWorkspaceRootInvalid
	}
	primary, err := r.Resolve(ctx, conversationID)
	if err != nil {
		return nil, ResolvedRoot{}, err
	}
	if primary.Mode == storage.WorkspaceUnbound || primary.Path == "" {
		return nil, ResolvedRoot{}, ErrWorkspaceUnbound
	}
	if err := r.checkProjectOpen(ctx, primary.ProjectID); err != nil {
		return nil, ResolvedRoot{}, err
	}
	canonical, key, err := CanonicalizeDirectory(stored.Path)
	if err != nil || key != stored.PathKey {
		_ = r.roots.MarkInvalid(ctx, conversationID, stored.ID)
		return nil, ResolvedRoot{}, ErrWorkspaceRootInvalid
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		_ = r.roots.MarkInvalid(ctx, conversationID, stored.ID)
		return nil, ResolvedRoot{}, ErrWorkspaceRootInvalid
	}
	identity, err := directoryIdentityFromRoot(root)
	if err != nil || identity != stored.Identity {
		_ = root.Close()
		_ = r.roots.MarkInvalid(ctx, conversationID, stored.ID)
		return nil, ResolvedRoot{}, ErrWorkspaceRootInvalid
	}
	return root, ResolvedRoot{ID: stored.ID, ConversationID: stored.ConversationID, ProjectID: primary.ProjectID,
		Path: canonical, Identity: stored.Identity, DisplayName: stored.DisplayName, Source: stored.Source, Kind: RootAdditional}, nil
}

// ResolveAbsolutePath 在显式附加根中定位绝对路径并返回根内相对路径。
func (r *Resolver) ResolveAbsolutePath(ctx context.Context, conversationID, path string) (ResolvedRoot, string, error) {
	if r.roots == nil || !filepath.IsAbs(path) {
		return ResolvedRoot{}, "", ErrWorkspaceRootNotFound
	}
	roots, err := r.ListRoots(ctx, conversationID)
	if err != nil {
		return ResolvedRoot{}, "", err
	}
	sort.SliceStable(roots, func(i, j int) bool { return len(roots[i].Path) > len(roots[j].Path) })
	absolute := filepath.Clean(path)
	for _, root := range roots {
		if root.Kind != RootAdditional {
			continue
		}
		relative, err := filepath.Rel(root.Path, absolute)
		if err == nil && filepath.IsLocal(relative) {
			return root, relative, nil
		}
	}
	return ResolvedRoot{}, "", ErrWorkspaceRootNotFound
}

// ListRoots 返回主根及当前可用的只读附加根。
func (r *Resolver) ListRoots(ctx context.Context, conversationID string) ([]ResolvedRoot, error) {
	roots := make([]ResolvedRoot, 0)
	primary, err := r.ResolveRoot(ctx, conversationID, string(RootPrimary))
	if err != nil {
		return nil, err
	}
	if err := r.checkProjectOpen(ctx, primary.ProjectID); err != nil {
		return nil, err
	}
	roots = append(roots, primary)
	if r.roots == nil {
		return roots, nil
	}
	stored, err := r.roots.ListActive(ctx, conversationID)
	if err != nil {
		return nil, err
	}
	for _, root := range stored {
		validated, err := r.ResolveRoot(ctx, conversationID, root.ID)
		if err != nil {
			if errors.Is(err, ErrWorkspaceRootInvalid) {
				continue
			}
			return nil, err
		}
		roots = append(roots, validated)
	}
	return roots, nil
}

// AddRoot 在用户显式操作后登记真实目录为只读附加根。
func (r *Resolver) AddRoot(ctx context.Context, conversationID, path, source string) (*storage.WorkspaceRoot, error) {
	primary, err := r.ResolveRoot(ctx, conversationID, string(RootPrimary))
	if err != nil {
		return nil, err
	}
	if err := r.checkProjectOpen(ctx, primary.ProjectID); err != nil {
		return nil, err
	}
	if source == "" {
		source = storage.WorkspaceRootManual
		if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
			source = storage.WorkspaceRootSymlink
		}
	}
	if source != storage.WorkspaceRootManual && source != storage.WorkspaceRootSymlink {
		return nil, fmt.Errorf("无效的附加根来源")
	}
	if r.roots == nil {
		return nil, ErrWorkspaceRootNotFound
	}
	canonical, key, identity, err := CanonicalizeDirectoryWithIdentity(path)
	if err != nil {
		return nil, err
	}
	displayName := filepath.Base(canonical)
	if displayName == "." || displayName == string(filepath.Separator) || displayName == "" {
		displayName = canonical
	}
	root := &storage.WorkspaceRoot{ConversationID: conversationID, Path: canonical, PathKey: key,
		DisplayName: displayName, Source: source, Status: storage.WorkspaceRootActive, Identity: identity}
	if err := r.roots.Add(ctx, root); err != nil {
		return nil, err
	}
	return root, nil
}

// RevokeRoot 撤销当前会话显式添加的只读附加根。
func (r *Resolver) RevokeRoot(ctx context.Context, conversationID, rootID string) error {
	if r.roots == nil {
		return ErrWorkspaceRootNotFound
	}
	return r.roots.Revoke(ctx, conversationID, rootID)
}

func (r *Resolver) checkProjectOpen(ctx context.Context, projectID string) error {
	if r.projects == nil || projectID == "" {
		return nil
	}
	project, err := r.projects.Get(ctx, projectID)
	if err != nil {
		return err
	}
	if project.Closed {
		return storage.ErrProjectClosed
	}
	return nil
}

func directoryIdentityFromRoot(root *os.Root) (string, error) {
	file, err := root.Open(".")
	if err != nil {
		return "", err
	}
	defer file.Close()
	return directoryIdentityFromFile(file)
}
