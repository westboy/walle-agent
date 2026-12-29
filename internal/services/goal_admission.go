package services

import (
	"context"
	"encoding/json"
	"errors"
	"sort"

	"walle-agent/internal/agent"
	"walle-agent/internal/lifecycle"
	providerpkg "walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workspace"
)

// GoalAdmissionError 描述恢复准入失败的可判定原因。
type GoalAdmissionError struct {
	Reason string
	Detail string
}

func (e *GoalAdmissionError) Error() string { return e.Detail }

type goalAdmissionDeps struct {
	engine       *agent.Engine
	convRepo     *storage.ConversationRepo
	projectRepo  *storage.ProjectRepo
	resolver     *workspace.Resolver
	toolReg      *tools.Registry
	providerRepo *storage.ProviderRepo
}

type goalToolSnapshot struct {
	Name     string               `json:"name"`
	Identity string               `json:"identity"`
	Version  string               `json:"version"`
	Risk     tools.RiskLevel      `json:"risk"`
	Effect   tools.ToolEffectMode `json:"effect"`
	Disabled bool                 `json:"disabled"`
}

// NewGoalServiceWithAdmission 创建带工作区、模型和工具恢复准入的 GoalService。
func NewGoalServiceWithAdmission(runtime *agent.Engine, goalEngine *agent.GoalEngine, goalRepo *storage.GoalRepo, projectRepo *storage.ProjectRepo, convRepo *storage.ConversationRepo, resolver *workspace.Resolver, toolReg *tools.Registry, providerRepo *storage.ProviderRepo, managers ...*lifecycle.Manager) *GoalService {
	service := NewGoalService(goalEngine, goalRepo, managers...)
	service.admission = &goalAdmissionDeps{engine: runtime, convRepo: convRepo, projectRepo: projectRepo, resolver: resolver, toolReg: toolReg, providerRepo: providerRepo}
	return service
}

func (s *GoalService) snapshotForStart(ctx context.Context, conversationID string, options agent.GoalOptions) (*agent.GoalExecutionSnapshot, error) {
	if s.admission == nil {
		return nil, nil
	}
	effective, err := s.admission.resolver.Resolve(ctx, conversationID)
	if err != nil {
		return nil, err
	}
	snapshot, err := s.currentExecutionSnapshot(ctx, conversationID, effective, options)
	if err != nil {
		return nil, err
	}
	return &snapshot, nil
}

func (s *GoalService) currentExecutionSnapshot(ctx context.Context, conversationID string, effective workspace.EffectiveWorkspace, options ...agent.GoalOptions) (agent.GoalExecutionSnapshot, error) {
	if s.admission == nil {
		return agent.GoalExecutionSnapshot{}, errors.New("goal admission dependencies are not configured")
	}
	conversation, err := s.admission.convRepo.Get(ctx, conversationID)
	if err != nil {
		return agent.GoalExecutionSnapshot{}, err
	}
	modelRef := conversation.ModelID
	presetID := conversation.PresetID
	var approvalMode tools.PermissionMode
	if len(options) == 1 {
		if options[0].ModelRef != "" {
			modelRef = options[0].ModelRef
		}
		if options[0].PresetID != "" {
			presetID = options[0].PresetID
		}
		approvalMode = options[0].ApprovalMode
	}
	if err := tools.ValidateApprovalMode(approvalMode); err != nil {
		return agent.GoalExecutionSnapshot{}, err
	}
	preset, err := s.admission.engine.ResolvePreset(ctx, presetID, conversation.PresetID)
	if err != nil {
		return agent.GoalExecutionSnapshot{}, err
	}
	permissionMode := preset.PermissionMode
	if approvalMode != "" {
		permissionMode = approvalMode
	}
	providerID, _, err := agent.ParseModelRef(modelRef)
	if err != nil {
		return agent.GoalExecutionSnapshot{}, err
	}
	provider, err := s.admission.providerRepo.Get(ctx, providerID)
	if err != nil {
		return agent.GoalExecutionSnapshot{}, err
	}
	entries, err := s.admission.toolReg.SnapshotWhitelist(preset.Tools)
	if err != nil {
		return agent.GoalExecutionSnapshot{}, err
	}
	snapshot := make([]goalToolSnapshot, 0, len(entries))
	for _, entry := range entries {
		snapshot = append(snapshot, goalToolSnapshot{Name: entry.Name, Identity: entry.Identity, Version: entry.Version, Risk: entry.Risk, Effect: entry.Effect, Disabled: entry.Disabled})
	}
	sort.Slice(snapshot, func(i, j int) bool { return snapshot[i].Name < snapshot[j].Name })
	toolsJSON, err := json.Marshal(snapshot)
	if err != nil {
		return agent.GoalExecutionSnapshot{}, err
	}
	return agent.GoalExecutionSnapshot{
		ModelRef: modelRef, EndpointID: providerpkg.ProviderRouteIdentity(provider), PresetID: preset.ID,
		PermissionMode: string(permissionMode), WorkspacePath: effective.Path, WorkspaceMode: string(effective.Mode), ToolsJSON: toolsJSON,
	}, nil
}

func (s *GoalService) resumeAdmission(ctx context.Context, goal *storage.Goal) (agent.GoalExecutionSnapshot, error) {
	if s.admission == nil {
		return agent.GoalExecutionSnapshot{}, &GoalAdmissionError{Reason: "permission_changed", Detail: "目标恢复准入未配置"}
	}
	var progress map[string]any
	_ = json.Unmarshal([]byte(goal.ProgressJSON), &progress)
	if progress["unknownEffect"] == true {
		return agent.GoalExecutionSnapshot{}, &GoalAdmissionError{Reason: "unknown_effect", Detail: "存在结果未知的副作用，需人工核验后才能继续"}
	}
	effective, err := s.admission.resolver.Resolve(ctx, goal.ConversationID)
	if err != nil {
		return agent.GoalExecutionSnapshot{}, &GoalAdmissionError{Reason: "workspace_changed", Detail: err.Error()}
	}
	if effective.ProjectID != "" {
		if s.admission.projectRepo == nil {
			return agent.GoalExecutionSnapshot{}, &GoalAdmissionError{Reason: "workspace_changed", Detail: "项目状态不可用，无法恢复目标"}
		}
		project, err := s.admission.projectRepo.Get(ctx, effective.ProjectID)
		if err != nil {
			return agent.GoalExecutionSnapshot{}, &GoalAdmissionError{Reason: "workspace_changed", Detail: err.Error()}
		}
		if project.Closed {
			return agent.GoalExecutionSnapshot{}, &GoalAdmissionError{Reason: "workspace_changed", Detail: "项目已关闭，无法恢复目标"}
		}
	}
	snapshot, err := s.currentExecutionSnapshot(ctx, goal.ConversationID, effective)
	if err != nil {
		return agent.GoalExecutionSnapshot{}, &GoalAdmissionError{Reason: "model_unavailable", Detail: err.Error()}
	}
	if err := snapshot.ValidateResume(goal.ExecutionJSON); err != nil {
		reason := "permission_changed"
		if errors.Is(err, agent.ErrGoalModelChanged) {
			reason = "model_unavailable"
		} else if errors.Is(err, agent.ErrGoalWorkspaceChanged) {
			reason = "workspace_changed"
		}
		return agent.GoalExecutionSnapshot{}, &GoalAdmissionError{Reason: reason, Detail: err.Error()}
	}
	return snapshot, nil
}
