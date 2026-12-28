package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/hostprobe"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
	"walle-agent/internal/task"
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

// ProjectMapStatusDTO 描述项目地图的安全新鲜度状态。
type ProjectMapStatusDTO struct {
	Exists       bool      `json:"exists"`
	GeneratedAt  time.Time `json:"generatedAt"`
	Stale        bool      `json:"stale"`
	Truncated    bool      `json:"truncated"`
	Location     string    `json:"location"`
	WorkspaceKey string    `json:"workspaceKey"`
}

// ProjectContextVariantMetricsDTO 是单个实验组的效果汇总。
type ProjectContextVariantMetricsDTO struct {
	Variant                string  `json:"variant"`
	Runs                   int     `json:"runs"`
	SuccessfulRuns         int     `json:"successfulRuns"`
	SuccessRate            float64 `json:"successRate"`
	AvgInputTokens         float64 `json:"avgInputTokens"`
	AvgToolCalls           float64 `json:"avgToolCalls"`
	AvgExplorationCalls    float64 `json:"avgExplorationCalls"`
	AvgProjectMapCalls     float64 `json:"avgProjectMapCalls"`
	AvgProjectMapCacheHits float64 `json:"avgProjectMapCacheHits"`
	AvgProjectMapTokens    float64 `json:"avgProjectMapTokens"`
	AvgModelRounds         float64 `json:"avgModelRounds"`
	AvgElapsedMS           float64 `json:"avgElapsedMs"`
}

// ProjectContextMetricsDTO 返回全部实验组的汇总。
type ProjectContextMetricsDTO struct {
	Variants []ProjectContextVariantMetricsDTO `json:"variants"`
}

// ProjectService 提供项目目录、项目内会话和会话绑定 API。
type ProjectService struct {
	manager    *workspace.Manager
	resolver   *workspace.Resolver
	lifecycle  *lifecycle.Manager
	fullAccess *fullAccessState

	projectContext        *workspace.ProjectMapExplorer
	projectContextRepo    *storage.ProjectContextRepo
	projectSettings       *storage.SettingsRepo
	projectContextMu      sync.Mutex
	projectContextCancel  context.CancelFunc
	projectContextDone    chan struct{}
	projectContextStarted bool
	projectContextStopped bool
	hostProbe             *hostprobe.Probe
}

// NewProjectService 创建 ProjectService。
func NewProjectService(manager *workspace.Manager, resolver *workspace.Resolver, managers ...*lifecycle.Manager) *ProjectService {
	var lifecycleManager *lifecycle.Manager
	if len(managers) > 0 {
		lifecycleManager = managers[0]
	}
	return &ProjectService{manager: manager, resolver: resolver, lifecycle: lifecycleManager}
}

// ConfigureProjectContext 注入后台地图探索、指标仓储和设置来源。
//
//wails:ignore
func (s *ProjectService) ConfigureProjectContext(explorer *workspace.ProjectMapExplorer, repo *storage.ProjectContextRepo, settings *storage.SettingsRepo) {
	s.projectContext = explorer
	s.projectContextRepo = repo
	s.projectSettings = settings
}

// ConfigureHostCapabilities 注入宿主机 CLI 探针，用于项目打开和绑定时补探。
//
//wails:ignore
func (s *ProjectService) ConfigureHostCapabilities(probe *hostprobe.Probe) {
	s.hostProbe = probe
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
	s.scheduleProjectMap(op.Context, project.Path, false)
	s.scheduleHostCapabilities(project.Path)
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
	var closeErr error
	if s.fullAccess != nil {
		closeErr = s.fullAccess.stopMatching(func() error { return s.manager.CloseProject(op.Context, projectID, true) },
			func(run FullAccessRunDTO) bool { return run.ProjectID == projectID }, "project_closed")
	} else {
		closeErr = s.manager.CloseProject(op.Context, projectID, true)
	}
	if closeErr == nil {
		s.cancelProjectMap(op.Context, projectID)
	}
	return closeErr
}

// CreateProjectConversation 在项目内打开新对话：项目内已有空对话时复用，否则创建继承目录的会话。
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
	conversation, err := s.manager.CreateProjectConversation(op.Context, projectID, &storage.Conversation{Title: "新对话", ModelID: modelRef, PresetID: presetID})
	if err != nil {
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
	s.scheduleHostCapabilities(conversation.WorkspacePath)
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

// StartProjectContext 启动首次打开与空闲巡检的后台地图探索。
//
//wails:ignore
func (s *ProjectService) StartProjectContext(ctx context.Context) error {
	if s.projectContext == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.projectContextMu.Lock()
	if s.projectContextStarted || s.projectContextStopped {
		s.projectContextMu.Unlock()
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.projectContextCancel = cancel
	s.projectContextDone = done
	s.projectContextStarted = true
	s.projectContextMu.Unlock()
	go func() {
		defer close(done)
		s.projectContextLoop(runCtx)
	}()
	return nil
}

// StopProjectContext 取消并等待后台地图探索收尾。
//
//wails:ignore
func (s *ProjectService) StopProjectContext() {
	s.projectContextMu.Lock()
	if s.projectContextStopped {
		done := s.projectContextDone
		started := s.projectContextStarted
		s.projectContextMu.Unlock()
		if started && done != nil {
			<-done
		}
		return
	}
	s.projectContextStopped = true
	cancel := s.projectContextCancel
	done := s.projectContextDone
	started := s.projectContextStarted
	s.projectContextMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if started && done != nil {
		<-done
	}
	if s.projectContext != nil {
		s.projectContext.Stop()
	}
}

// RefreshProjectMap 手动刷新指定项目的地图。
func (s *ProjectService) RefreshProjectMap(projectID string) (*ProjectMapStatusDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	project, canonical, err := s.projectMapWorkspace(op.Context, projectID)
	if err != nil {
		return nil, err
	}
	if project.Closed {
		return nil, fmt.Errorf("项目已关闭，不能刷新项目地图")
	}
	if !s.projectContextEnhancementsEnabled(op.Context) {
		return nil, fmt.Errorf("项目上下文增强已关闭")
	}
	if s.projectContext == nil {
		return nil, fmt.Errorf("项目地图服务未初始化")
	}
	ctx, cancel := context.WithTimeout(op.Context, 5*time.Second)
	defer cancel()
	status, err := s.projectContext.Refresh(ctx, canonical, s.projectMapPersistEnabled(op.Context))
	if err != nil {
		return nil, errors.New("刷新项目地图失败，请稍后重试")
	}
	return toProjectMapStatusDTO(status), nil
}

// GetProjectMapStatus 返回指定项目的持久化地图状态。
func (s *ProjectService) GetProjectMapStatus(projectID string) (*ProjectMapStatusDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	_, canonical, err := s.projectMapWorkspace(op.Context, projectID)
	if err != nil {
		return nil, err
	}
	if s.projectContext == nil {
		return nil, fmt.Errorf("项目地图服务未初始化")
	}
	status, err := s.projectContext.Status(op.Context, canonical)
	if err != nil {
		return nil, errors.New("项目地图状态暂不可用")
	}
	return toProjectMapStatusDTO(status), nil
}

// GetProjectContextMetrics 返回项目地图实验的聚合效果。
func (s *ProjectService) GetProjectContextMetrics() (*ProjectContextMetricsDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	result := &ProjectContextMetricsDTO{Variants: []ProjectContextVariantMetricsDTO{}}
	if s.projectContextRepo == nil {
		return result, nil
	}
	rows, err := s.projectContextRepo.Summary(op.Context)
	if err != nil {
		return nil, errors.New("项目上下文指标暂不可用")
	}
	for _, row := range rows {
		result.Variants = append(result.Variants, ProjectContextVariantMetricsDTO{
			Variant: row.Variant, Runs: row.Runs, SuccessfulRuns: row.SuccessfulRuns, SuccessRate: row.SuccessRate,
			AvgInputTokens: row.AvgInputTokens, AvgToolCalls: row.AvgToolCalls,
			AvgExplorationCalls: row.AvgExplorationCalls, AvgProjectMapCalls: row.AvgProjectMapCalls,
			AvgProjectMapCacheHits: row.AvgProjectMapCacheHits, AvgProjectMapTokens: row.AvgProjectMapTokens,
			AvgModelRounds: row.AvgModelRounds, AvgElapsedMS: row.AvgElapsedMS,
		})
	}
	return result, nil
}

func (s *ProjectService) projectContextLoop(ctx context.Context) {
	s.scheduleOpenProjectMaps(ctx)
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if task.IdleDuration() < 5*time.Minute {
				continue
			}
			projects, err := s.manager.ListProjects(ctx, false)
			if err != nil {
				continue
			}
			for _, project := range projects {
				stale, err := s.projectContext.Stale(ctx, project.Path)
				if err == nil && !stale {
					continue
				}
				s.scheduleProjectMap(ctx, project.Path, false)
			}
		}
	}
}

func (s *ProjectService) scheduleOpenProjectMaps(ctx context.Context) {
	projects, err := s.manager.ListProjects(ctx, false)
	if err != nil {
		return
	}
	for _, project := range projects {
		s.scheduleProjectMap(ctx, project.Path, false)
	}
}

func (s *ProjectService) scheduleProjectMap(ctx context.Context, workspacePath string, force bool) {
	if s.projectContext == nil || !s.projectContextEnhancementsEnabled(ctx) {
		return
	}
	_ = s.projectContext.Schedule(ctx, workspacePath, s.projectMapPersistEnabled(ctx), force)
}

func (s *ProjectService) scheduleHostCapabilities(workspacePath string) {
	if s.hostProbe == nil || strings.TrimSpace(workspacePath) == "" {
		return
	}
	s.hostProbe.ScheduleResolver(func() []string {
		detection, err := workspace.DetectProjects(workspacePath)
		if err != nil {
			return nil
		}
		return workspace.RequiredHostTools(detection)
	})
}

func (s *ProjectService) projectMapWorkspace(ctx context.Context, projectID string) (*storage.Project, string, error) {
	project, err := s.manager.GetProject(ctx, projectID)
	if err != nil {
		return nil, "", err
	}
	canonical, _, identity, err := workspace.CanonicalizeDirectoryWithIdentity(project.Path)
	if err != nil {
		return nil, "", workspace.ErrWorkspaceIdentityInvalid
	}
	if project.Identity != "" && project.Identity != identity {
		return nil, "", workspace.ErrWorkspaceIdentityInvalid
	}
	return project, canonical, nil
}

func (s *ProjectService) cancelProjectMap(ctx context.Context, projectID string) {
	if s.projectContext == nil {
		return
	}
	project, err := s.manager.GetProject(ctx, projectID)
	if err == nil {
		if project.Identity != "" {
			s.projectContext.CancelIdentity(project.Identity)
		} else {
			s.projectContext.Cancel(project.Path)
		}
	}
}

func (s *ProjectService) projectContextEnhancementsEnabled(ctx context.Context) bool {
	if s.projectSettings == nil {
		return true
	}
	value, err := s.projectSettings.Get(ctx, "project.contextEnhancements")
	if err != nil {
		return true
	}
	return strings.TrimSpace(value) != "0"
}

func (s *ProjectService) projectMapPersistEnabled(ctx context.Context) bool {
	if s.projectSettings == nil {
		return false
	}
	value, err := s.projectSettings.Get(ctx, workspace.ProjectMapPersistToWorkspaceSetting)
	if err != nil {
		return false
	}
	return workspace.ProjectMapPersistEnabled(value)
}

func toProjectMapStatusDTO(status workspace.ProjectMapStatus) *ProjectMapStatusDTO {
	return &ProjectMapStatusDTO{
		Exists: status.Exists, GeneratedAt: status.GeneratedAt, Stale: status.Stale,
		Truncated: status.Truncated, Location: status.Location, WorkspaceKey: status.WorkspaceKey,
	}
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
