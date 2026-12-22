package services

import (
	"context"
	"time"

	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
	"walle-agent/internal/workspace"
)

// ProjectDTO 描述右侧项目入口所需的持久化信息。
type ProjectDTO struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	Closed    bool      `json:"closed"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// WorkspaceRootDTO 描述当前会话的主根或显式只读附加根。
type WorkspaceRootDTO struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	DisplayName string `json:"displayName"`
	Path        string `json:"path"`
	Source      string `json:"source"`
	Status      string `json:"status"`
}

// ProjectService 提供项目目录、项目内会话和会话绑定 API。
type ProjectService struct {
	manager    *workspace.Manager
	resolver   *workspace.Resolver
	lifecycle  *lifecycle.Manager
	fullAccess *fullAccessState
}

// NewProjectService 创建 ProjectService。
func NewProjectService(manager *workspace.Manager, resolver *workspace.Resolver, managers ...*lifecycle.Manager) *ProjectService {
	var lifecycleManager *lifecycle.Manager
	if len(managers) > 0 {
		lifecycleManager = managers[0]
	}
	return &ProjectService{manager: manager, resolver: resolver, lifecycle: lifecycleManager}
}

// OpenProject 添加或重开项目；名称为空时由目录名派生。
func (s *ProjectService) OpenProject(path string) (*ProjectDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	project, err := s.manager.OpenProject(op.Context, path, "")
	if err != nil {
		return nil, err
	}
	return toProjectDTO(project), nil
}

// ListProjects 返回项目列表；includeClosed 控制是否包含已关闭项目。
func (s *ProjectService) ListProjects(includeClosed bool) ([]ProjectDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	projects, err := s.manager.ListProjects(op.Context, includeClosed)
	if err != nil {
		return nil, err
	}
	out := make([]ProjectDTO, 0, len(projects))
	for i := range projects {
		out = append(out, *toProjectDTO(&projects[i]))
	}
	return out, nil
}

// RenameProject 修改项目显示名。
func (s *ProjectService) RenameProject(projectID, name string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	return s.manager.RenameProject(op.Context, projectID, name)
}

// CloseProject 关闭项目入口，不删除项目或会话历史。
func (s *ProjectService) CloseProject(projectID string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	if s.fullAccess != nil {
		return s.fullAccess.stopMatching(func() error { return s.manager.CloseProject(op.Context, projectID, true) },
			func(run FullAccessRunDTO) bool { return run.ProjectID == projectID }, "project_closed")
	}
	return s.manager.CloseProject(op.Context, projectID, true)
}

// CreateProjectConversation 在项目内创建继承目录的会话。
func (s *ProjectService) CreateProjectConversation(projectID, modelRef, presetID string) (*ConversationDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if presetID == "" {
		presetID = "standard"
	}
	if err := validateSelectablePresetID(presetID); err != nil {
		return nil, err
	}
	conversation := &storage.Conversation{Title: "新对话", ModelID: modelRef, PresetID: presetID}
	if err := s.manager.CreateProjectConversation(op.Context, projectID, conversation); err != nil {
		return nil, err
	}
	dto := toConversationDTO(op.Context, conversation, s.resolver)
	return &dto, nil
}

// BindConversationWorkspace 为未绑定会话显式选择工作目录。
func (s *ProjectService) BindConversationWorkspace(conversationID, path string) (*ConversationDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	conversation, err := s.manager.BindConversationWorkspace(op.Context, conversationID, path)
	if err != nil {
		return nil, err
	}
	dto := toConversationDTO(op.Context, conversation, s.resolver)
	return &dto, nil
}

// ListWorkspaceRoots 返回主工作区和当前可用的只读附加根。
func (s *ProjectService) ListWorkspaceRoots(conversationID string) ([]WorkspaceRootDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if s.resolver == nil {
		return nil, workspace.ErrWorkspaceUnbound
	}
	roots, err := s.resolver.ListRoots(op.Context, conversationID)
	if err != nil {
		return nil, err
	}
	result := make([]WorkspaceRootDTO, 0, len(roots))
	for _, root := range roots {
		result = append(result, WorkspaceRootDTO{ID: root.ID, Kind: string(root.Kind), DisplayName: root.DisplayName,
			Path: root.Path, Source: root.Source, Status: storage.WorkspaceRootActive})
	}
	return result, nil
}

// AddWorkspaceRoot 为用户显式选择的真实目录登记只读附加根。
func (s *ProjectService) AddWorkspaceRoot(conversationID, path string) (*WorkspaceRootDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if s.resolver == nil {
		return nil, workspace.ErrWorkspaceUnbound
	}
	root, err := s.resolver.AddRoot(op.Context, conversationID, path, "")
	if err != nil {
		return nil, err
	}
	return &WorkspaceRootDTO{ID: root.ID, Kind: string(workspace.RootAdditional), DisplayName: root.DisplayName,
		Path: root.Path, Source: root.Source, Status: root.Status}, nil
}

// RevokeWorkspaceRoot 撤销当前会话的只读附加根。
func (s *ProjectService) RevokeWorkspaceRoot(conversationID, rootID string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	if rootID == "" || rootID == string(workspace.RootPrimary) {
		return workspace.ErrWorkspaceRootNotFound
	}
	if s.resolver == nil {
		return workspace.ErrWorkspaceRootNotFound
	}
	return s.resolver.RevokeRoot(op.Context, conversationID, rootID)
}

func toProjectDTO(project *storage.Project) *ProjectDTO {
	return &ProjectDTO{
		ID:        project.ID,
		Name:      project.Name,
		Path:      project.Path,
		Closed:    project.Closed,
		CreatedAt: project.CreatedAt,
		UpdatedAt: project.UpdatedAt,
	}
}
