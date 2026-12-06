// Package workspace 提供项目目录编排、规范化路径去重与会话有效根解析。
package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"walle-agent/internal/storage"
)

var (
	// ErrInvalidWorkspaceMode 表示会话目录模式不受支持。
	ErrInvalidWorkspaceMode = errors.New("invalid conversation workspace mode")
	// ErrWorkspaceUnbound 表示会话未绑定本地目录。
	ErrWorkspaceUnbound = errors.New("conversation workspace is not bound")
	// ErrEmptyProjectName 表示项目显示名为空。
	ErrEmptyProjectName = errors.New("project name is required")
)

// EffectiveWorkspace 是某次请求实际使用的工作区根。
type EffectiveWorkspace struct {
	ConversationID string
	ProjectID      string
	Mode           string
	Path           string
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
	if strings.TrimSpace(path) == "" {
		return "", "", fmt.Errorf("workspace path is required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", "", fmt.Errorf("resolve workspace path: %w", err)
	}
	canonical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", "", fmt.Errorf("resolve workspace symlinks: %w", err)
	}
	info, err := os.Stat(canonical)
	if err != nil {
		return "", "", fmt.Errorf("stat workspace: %w", err)
	}
	if !info.IsDir() {
		return "", "", fmt.Errorf("workspace path %q is not a directory", canonical)
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return "", "", fmt.Errorf("open workspace: %w", err)
	}
	if err := root.Close(); err != nil {
		return "", "", fmt.Errorf("close workspace: %w", err)
	}

	key := filepath.ToSlash(filepath.Clean(canonical))
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	return canonical, key, nil
}

// OpenProject 创建或重开项目；同目录并发调用由 path_key 唯一约束收口。
func (m *Manager) OpenProject(ctx context.Context, path, name string) (*storage.Project, error) {
	canonical, key, err := CanonicalizeDirectory(path)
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
	return m.projects.Open(ctx, canonical, key, name)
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

// CreateProjectConversation 在项目内创建绑定目录的会话。
func (m *Manager) CreateProjectConversation(ctx context.Context, projectID string, conversation *storage.Conversation) error {
	if conversation == nil {
		return fmt.Errorf("conversation is required")
	}
	return m.projects.CreateConversationForProject(ctx, projectID, conversation)
}

// BindConversationWorkspace 为未绑定会话显式选择固定目录并返回更新后的会话。
func (m *Manager) BindConversationWorkspace(ctx context.Context, conversationID, path string) (*storage.Conversation, error) {
	canonical, _, err := CanonicalizeDirectory(path)
	if err != nil {
		return nil, err
	}
	if err := m.projects.BindWorkspace(ctx, conversationID, canonical); err != nil {
		return nil, err
	}
	return m.conversations.Get(ctx, conversationID)
}

// Resolver 按会话持久状态解析有效根。
type Resolver struct {
	conversations *storage.ConversationRepo
	defaultRoot   string
}

// NewResolver 创建会话根解析器。
func NewResolver(conversations *storage.ConversationRepo, defaultRoot string) *Resolver {
	return &Resolver{conversations: conversations, defaultRoot: defaultRoot}
}

// Resolve 返回会话有效根；未绑定会话返回空 Path，失效目录不会回退。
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
		canonical, _, err := CanonicalizeDirectory(conversation.WorkspacePath)
		if err != nil {
			return EffectiveWorkspace{}, err
		}
		result.Path = canonical
		return result, nil
	case storage.WorkspaceLegacy:
		canonical, _, err := CanonicalizeDirectory(r.defaultRoot)
		if err != nil {
			return EffectiveWorkspace{}, err
		}
		result.Path = canonical
		return result, nil
	default:
		return EffectiveWorkspace{}, fmt.Errorf("%w: %q", ErrInvalidWorkspaceMode, conversation.WorkspaceMode)
	}
}
