package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/plan"
	providerpkg "walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workspace"

	"go.uber.org/zap"
)

var (
	ErrPlanConflict      = errors.New("plan version or status conflict")
	ErrPlanActive        = errors.New("conversation already has an active plan")
	ErrPlanEntryDisabled = errors.New("当前能力预设不允许制定计划")
)

// 内部哨兵用于把校验/启动失败按语义归因到 stop_reason 与固定中文说明，禁止靠英文子串反解析失败原因。
var (
	errPlanWorkspaceChanged = errors.New("plan workspace changed")
	errPlanConfigChanged    = errors.New("plan configuration changed")
	errPlanBaselineChanged  = errors.New("plan baseline changed")
	errPlanConversationBusy = errors.New("conversation is busy")
	errPlanToolAuthChanged  = errors.New("tool authorization changed")
)

// PlanDTO 是计划卡与恢复查询使用的持久状态。
type PlanDTO struct {
	ID              string           `json:"id"`
	ConversationID  string           `json:"conversationId"`
	ProjectID       string           `json:"projectId"`
	CurrentVersion  int              `json:"currentVersion"`
	Status          string           `json:"status"`
	GenerationRunID string           `json:"generationRunId"`
	Revision        int64            `json:"revision"`
	CreatedAt       time.Time        `json:"createdAt"`
	UpdatedAt       time.Time        `json:"updatedAt"`
	Versions        []PlanVersionDTO `json:"versions"`
	Runs            []PlanRunDTO     `json:"runs"`
}

// PlanVersionDTO 描述一个不可变计划版本。
type PlanVersionDTO struct {
	Version       int             `json:"version"`
	Body          string          `json:"body"`
	Structured    json.RawMessage `json:"structured"`
	PlanningRunID string          `json:"planningRunId"`
	WorkspacePath string          `json:"workspacePath"`
	WorkspaceMode string          `json:"workspaceMode"`
	Baseline      json.RawMessage `json:"baseline"`
	Config        json.RawMessage `json:"config"`
	CreatedAt     time.Time       `json:"createdAt"`
}

// PlanRunDTO 描述计划链中的一次执行。
type PlanRunDTO struct {
	ID            string     `json:"id"`
	Source        string     `json:"source"`
	Status        string     `json:"status"`
	PlanVersion   int        `json:"planVersion"`
	UserMessageID string     `json:"userMessageId"`
	FailurePhase  string     `json:"failurePhase"`
	FailureReason string     `json:"failureReason"`
	CreatedAt     time.Time  `json:"createdAt"`
	ClaimedAt     *time.Time `json:"claimedAt,omitempty"`
	FinishedAt    *time.Time `json:"finishedAt,omitempty"`
}

// PlanService 编排计划生成、细化、确认、实施与取消。
type PlanService struct {
	logger       *zap.Logger
	engine       *agent.Engine
	planRepo     *storage.PlanRepo
	runRepo      *storage.RunRepo
	convRepo     *storage.ConversationRepo
	resolver     *workspace.Resolver
	toolReg      *tools.Registry
	providerRepo *storage.ProviderRepo
	bus          *eventbus.Bus
	lifecycle    *lifecycle.Manager

	implementationCancels sync.Map
}

// NewPlanService 创建 PlanService。
func NewPlanService(engine *agent.Engine, planRepo *storage.PlanRepo, runRepo *storage.RunRepo, convRepo *storage.ConversationRepo, resolver *workspace.Resolver, toolReg *tools.Registry, providerRepo *storage.ProviderRepo, bus *eventbus.Bus, logger *zap.Logger, managers ...*lifecycle.Manager) *PlanService {
	var manager *lifecycle.Manager
	if len(managers) > 0 {
		manager = managers[0]
	}
	return &PlanService{logger: logger, engine: engine, planRepo: planRepo, runRepo: runRepo, convRepo: convRepo, resolver: resolver, toolReg: toolReg, providerRepo: providerRepo, bus: bus, lifecycle: manager}
}

// GeneratePlan 在原会话启动一次只读计划生成。
func (s *PlanService) GeneratePlan(conversationID, content, modelRef, presetID string) (*PlanDTO, error) {
	return s.generatePlan(conversationID, content, modelRef, presetID, "")
}

// GeneratePlanWithApproval 保存实施审批档；此选择不改变规划 Run 的只读边界。
func (s *PlanService) GeneratePlanWithApproval(conversationID, content, modelRef, presetID, approvalMode string) (*PlanDTO, error) {
	return s.generatePlan(conversationID, content, modelRef, presetID, tools.PermissionMode(approvalMode))
}

func (s *PlanService) generatePlan(conversationID, content, modelRef, presetID string, approvalMode tools.PermissionMode) (*PlanDTO, error) {
	if strings.TrimSpace(content) == "" {
		return nil, errEmptyContent
	}
	if err := tools.ValidateApprovalMode(approvalMode); err != nil {
		return nil, err
	}
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	started := false
	defer func() {
		if !started {
			op.Done()
		}
	}()
	releaseConfig, err := s.engine.LockConversationConfig(op.Context, conversationID)
	if err != nil {
		return nil, err
	}
	configLocked := true
	defer func() {
		if configLocked {
			releaseConfig()
		}
	}()
	conversation, effective, err := s.planWorkspace(op.Context, conversationID)
	if err != nil {
		return nil, err
	}
	if _, err := s.planRepo.GetActiveByConversation(op.Context, conversationID); err == nil {
		return nil, ErrPlanActive
	} else if !errors.Is(err, storage.ErrNotFound) {
		return nil, err
	}
	config, err := s.configSnapshot(op.Context, conversation, effective, modelRef, presetID, approvalMode)
	if err != nil {
		return nil, err
	}
	chain := &storage.Plan{ConversationID: conversationID, ProjectID: effective.ProjectID, Status: storage.PlanDraft}
	if err := s.planRepo.Create(op.Context, chain); err != nil {
		return nil, err
	}
	releaseConfig()
	configLocked = false
	started, err = s.startGeneration(op, chain, 0, storage.PlanDraft, content, modelRef, config, effective)
	if err != nil {
		return nil, err
	}
	return s.GetPlan(chain.ID)
}

// RefinePlan 基于当前版本启动只读细化并产生新版本。
func (s *PlanService) RefinePlan(planID string, expectedVersion int, content, modelRef, presetID string) (*PlanDTO, error) {
	return s.refinePlan(planID, expectedVersion, content, modelRef, presetID, nil)
}

// RefinePlanWithApproval 为新版本指定实施审批档；显式空值让新版本沿用执行预设。
func (s *PlanService) RefinePlanWithApproval(planID string, expectedVersion int, content, modelRef, presetID, approvalMode string) (*PlanDTO, error) {
	mode := tools.PermissionMode(approvalMode)
	return s.refinePlan(planID, expectedVersion, content, modelRef, presetID, &mode)
}

func (s *PlanService) refinePlan(planID string, expectedVersion int, content, modelRef, presetID string, approvalMode *tools.PermissionMode) (*PlanDTO, error) {
	if strings.TrimSpace(content) == "" {
		return nil, errEmptyContent
	}
	var mode tools.PermissionMode
	if approvalMode != nil {
		mode = *approvalMode
		if err := tools.ValidateApprovalMode(mode); err != nil {
			return nil, err
		}
	}
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	started := false
	defer func() {
		if !started {
			op.Done()
		}
	}()
	chain, err := s.planRepo.Get(op.Context, planID)
	if err != nil {
		return nil, err
	}
	releaseConfig, err := s.engine.LockConversationConfig(op.Context, chain.ConversationID)
	if err != nil {
		return nil, err
	}
	configLocked := true
	defer func() {
		if configLocked {
			releaseConfig()
		}
	}()
	if chain.CurrentVersion != expectedVersion {
		return nil, ErrPlanConflict
	}
	if !plan.CanRefine(chain.Status) {
		return nil, ErrPlanConflict
	}
	conversation, effective, err := s.planWorkspace(op.Context, chain.ConversationID)
	if err != nil {
		return nil, err
	}
	config, err := s.configSnapshot(op.Context, conversation, effective, modelRef, presetID, mode)
	if err != nil {
		return nil, err
	}
	if approvalMode == nil && expectedVersion > 0 {
		previousVersion, err := s.planRepo.GetVersion(op.Context, planID, expectedVersion)
		if err != nil {
			return nil, err
		}
		var previous plan.ConfigSnapshot
		if err := json.Unmarshal([]byte(previousVersion.ConfigJSON), &previous); err != nil {
			return nil, fmt.Errorf("读取上个版本的实施配置: %w", err)
		}
		if err := config.RetainApprovalForSamePreset(&previous); err != nil {
			return nil, err
		}
	}
	if err := s.transition(op.Context, planID, chain.Status, storage.PlanRefining, expectedVersion, ""); err != nil {
		return nil, err
	}
	releaseConfig()
	configLocked = false
	started, err = s.startGeneration(op, chain, expectedVersion, storage.PlanRefining, content, modelRef, config, effective)
	if err != nil {
		return nil, err
	}
	return s.GetPlan(planID)
}

func (s *PlanService) startGeneration(op *lifecycle.Operation, chain *storage.Plan, expectedVersion int, fromStatus, content, modelRef string, config *plan.ConfigSnapshot, effective workspace.EffectiveWorkspace) (bool, error) {
	tracking, err := plan.NewGenerationBaseline(op.Context, effective.Path)
	if err != nil {
		if transitionErr := s.transition(op.FinishContext, chain.ID, fromStatus, storage.PlanNeedsUpdate, expectedVersion, ""); transitionErr != nil {
			return false, errors.Join(fmt.Errorf("无法建立规划基线: %w", err), transitionErr)
		}
		return false, fmt.Errorf("无法建立规划基线: %w", err)
	}
	ctx := tools.WithWorkspaceObserver(op.Context, tracking)
	_, assistant, done, err := s.engine.RunWithOptions(ctx, chain.ConversationID, content, modelRef, "plan", agent.RunOptions{
		PlanMode: true, PlanID: chain.ID, PlanVersion: expectedVersion,
		Source: storage.RunSourcePlanGeneration, EndpointID: config.EndpointID, PinModel: true,
	})
	if err != nil {
		if transitionErr := s.transition(op.Context, chain.ID, fromStatus, storage.PlanNeedsUpdate, expectedVersion, ""); transitionErr != nil {
			return false, errors.Join(err, transitionErr)
		}
		return false, err
	}
	if err := s.planRepo.SetGenerationRun(op.Context, chain.ID, expectedVersion, fromStatus, assistant.RunID); err != nil {
		s.engine.Cancel(assistant.RunID)
		if transitionErr := s.transition(op.Context, chain.ID, fromStatus, storage.PlanNeedsUpdate, expectedVersion, ""); transitionErr != nil {
			return false, errors.Join(err, transitionErr)
		}
		return false, err
	}
	go s.watchGeneration(op, chain.ID, expectedVersion, fromStatus, assistant.RunID, done, config, effective, tracking)
	return true, nil
}

func (s *PlanService) watchGeneration(op *lifecycle.Operation, planID string, expectedVersion int, fromStatus, runID string, done <-chan agent.RunResult, config *plan.ConfigSnapshot, effective workspace.EffectiveWorkspace, tracking *plan.GenerationBaseline) {
	defer op.Done()
	result := <-done
	finishCtx := op.FinishContext
	chain, err := s.planRepo.Get(finishCtx, planID)
	if err != nil || chain.GenerationRunID != runID || chain.CurrentVersion != expectedVersion || chain.Status != fromStatus {
		return
	}
	if result.Err != nil || result.Status != storage.StatusDone {
		status := plan.GenerationFailureStatus(result.Status, op.Context.Err() != nil)
		s.transition(finishCtx, planID, fromStatus, status, expectedVersion, runID)
		return
	}
	structured, err := plan.Decode([]byte(result.Text))
	if err != nil {
		s.transition(finishCtx, planID, fromStatus, storage.PlanNeedsUpdate, expectedVersion, runID)
		return
	}
	baseline, err := tracking.Capture(finishCtx, structured)
	if err != nil {
		s.transition(finishCtx, planID, fromStatus, storage.PlanNeedsUpdate, expectedVersion, runID)
		return
	}
	structuredJSON, _ := json.Marshal(structured)
	baselineJSON, _ := json.Marshal(baseline)
	configJSON, _ := json.Marshal(config)
	version := storage.PlanVersion{
		PlanID: planID, Version: expectedVersion + 1, Body: structured.Body(), StructuredJSON: string(structuredJSON),
		PlanningRunID: runID, WorkspacePath: effective.Path, WorkspaceMode: effective.Mode,
		BaselineJSON: string(baselineJSON), ConfigJSON: string(configJSON),
	}
	if err := s.planRepo.PublishVersion(finishCtx, storage.PublishVersionInput{
		PlanID: planID, ExpectedVersion: expectedVersion, FromStatus: fromStatus, ToStatus: storage.PlanAwaiting,
		GenerationRunID: runID, Version: version,
	}); err != nil {
		s.transition(finishCtx, planID, fromStatus, storage.PlanNeedsUpdate, expectedVersion, runID)
		return
	}
	s.emitPlanChanged(finishCtx, planID)
}

// ConfirmPlan 显式确认当前版本并预留唯一实施 Run。
func (s *PlanService) ConfirmPlan(planID string, expectedVersion int) (*PlanDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	started := false
	defer func() {
		if !started {
			op.Done()
		}
	}()
	chain, err := s.planRepo.Get(op.Context, planID)
	if err != nil {
		return nil, err
	}
	if _, err := s.runRepo.GetPlanImplementation(op.Context, planID, expectedVersion); err == nil {
		s.emitPlanChanged(op.Context, planID)
		return s.GetPlan(planID)
	} else if !errors.Is(err, storage.ErrNotFound) {
		return nil, err
	}
	input, err := s.prepareConfirmation(op.Context, chain, expectedVersion)
	if err != nil {
		return nil, err
	}
	reserved, err := s.reserveImplementation(op, input)
	if err != nil {
		return nil, err
	}
	if !reserved {
		s.emitPlanChanged(op.Context, planID)
		return s.GetPlan(planID)
	}
	runID := input.RunID
	runCtx, cancel := context.WithCancel(op.Context)
	s.implementationCancels.Store(runID, cancel)
	go s.runImplementation(op, runCtx, cancel, planID, expectedVersion, runID, chain.ConversationID)
	started = true
	return s.GetPlan(planID)
}

func (s *PlanService) prepareConfirmation(ctx context.Context, chain *storage.Plan, expectedVersion int) (storage.ConfirmPlanInput, error) {
	var input storage.ConfirmPlanInput
	if chain.CurrentVersion != expectedVersion || chain.Status != storage.PlanAwaiting {
		return input, ErrPlanConflict
	}
	version, err := s.planRepo.GetVersion(ctx, chain.ID, expectedVersion)
	if err != nil {
		return input, err
	}
	verified, err := s.verifyPlanVersion(ctx, chain, version, "confirmation")
	if errors.Is(err, plan.ErrUnansweredQuestions) {
		return input, err
	}
	if err != nil {
		transitionErr := s.transition(ctx, chain.ID, storage.PlanAwaiting, storage.PlanNeedsUpdate, expectedVersion, chain.GenerationRunID)
		return input, errors.Join(err, transitionErr)
	}
	config := verified.config
	return storage.ConfirmPlanInput{
		PlanID: chain.ID, ExpectedVersion: expectedVersion, ExpectedRevision: chain.Revision,
		RunID: uuid.NewString(), ConversationID: chain.ConversationID, ProjectID: chain.ProjectID,
		ModelRef: config.ModelRef, EndpointID: config.EndpointID, PresetID: config.PresetID,
		WorkspacePath: version.WorkspacePath, WorkspaceMode: version.WorkspaceMode, ConfigJSON: version.ConfigJSON,
	}, nil
}

// 确认提交结果不确定时按版本回查，只有本次预留且尚待启动的 Run 才能交给工作者。
func (s *PlanService) reserveImplementation(op *lifecycle.Operation, input storage.ConfirmPlanInput) (bool, error) {
	started := time.Now()
	err := s.planRepo.ConfirmVersion(op.Context, input)
	s.logPlanPhase("plan.confirm_transaction_completed", started, input.PlanID, input.ExpectedVersion, input.RunID, err == nil)
	if err == nil {
		// 事务已提交且预期修订已核对，先发布确认状态，再让工作者继续启动复核。
		if input.ExpectedRevision > 0 {
			s.publishPlanChanged(input.ConversationID, input.RunID, input.PlanID, input.ExpectedVersion, storage.PlanConfirmed, input.ExpectedRevision+1)
		} else {
			s.emitPlanChanged(op.Context, input.PlanID)
		}
		return true, nil
	}
	existing, lookupErr := s.runRepo.GetPlanImplementation(op.FinishContext, input.PlanID, input.ExpectedVersion)
	switch {
	case lookupErr == nil:
		return existing.ID == input.RunID && existing.Status == storage.RunPending, nil
	case !errors.Is(lookupErr, storage.ErrNotFound):
		return false, fmt.Errorf("确认后无法查询实施记录: %w", errors.Join(err, lookupErr))
	case errors.Is(err, storage.ErrNotFound):
		return false, ErrPlanConflict
	default:
		return false, fmt.Errorf("无法确认计划: %w", err)
	}
}

func (s *PlanService) runImplementation(op *lifecycle.Operation, runCtx context.Context, cancel context.CancelFunc, planID string, version int, runID, conversationID string) {
	defer op.Done()
	defer cancel()
	defer s.implementationCancels.Delete(runID)
	finishCtx := op.FinishContext
	chain, err := s.planRepo.Get(finishCtx, planID)
	if err != nil {
		s.finishPendingImplementation(op, planID, version, runID, conversationID, "无法读取已确认计划，实施未启动，请检查本地存储后重试。", storage.RunStopTemporaryFailure, err)
		return
	}
	planVersion, err := s.planRepo.GetVersion(finishCtx, planID, version)
	if err != nil {
		s.finishPendingImplementation(op, planID, version, runID, conversationID, "无法读取已确认版本，实施未启动，请检查本地存储后重试。", storage.RunStopTemporaryFailure, err)
		return
	}
	verified, err := s.verifyPlanVersion(runCtx, chain, planVersion, "startup")
	if err != nil {
		reason, stopReason := classifyPlanStartupVerificationError(err)
		s.finishPendingImplementation(op, planID, version, runID, conversationID, reason, stopReason, err)
		return
	}
	conversation, effective, config := verified.conversation, verified.effective, verified.config
	workspaceIdentity, err := agent.TaskWorkspaceIdentity(effective.Path)
	if err != nil {
		s.finishPendingImplementation(op, planID, version, runID, conversationID, "无法校验工作区身份，实施未启动，请检查工作区目录后重试。", storage.RunStopTemporaryFailure, err)
		return
	}
	if s.engine.IsBusy(conversation.ID) {
		s.finishPendingImplementation(op, planID, version, runID, conversationID, "当前对话正在生成其他回复，实施未启动，请稍后重试。", storage.RunStopTemporaryFailure, errPlanConversationBusy)
		return
	}
	content := "请按已确认的计划实施：\n\n" + planVersion.Body
	validationCommands := make(map[string]string, len(verified.structured.Validations))
	for _, item := range verified.structured.Validations {
		validationCommands[item.ID] = item.Action
	}
	claimStarted := time.Now()
	prepared, err := s.runRepo.ClaimPendingWithMessages(runCtx, storage.ClaimPendingInput{
		RunID: runID, ConversationID: chain.ConversationID, Content: content, WorkspaceIdentity: workspaceIdentity,
		ProgressVersion: s.engine.ConversationProgressVersion(storage.RunSourcePlanImplementation),
	})
	s.logPlanPhase("plan.claim_transaction_completed", claimStarted, planID, version, runID, err == nil)
	if err != nil {
		s.finishPendingImplementation(op, planID, version, runID, conversationID, "无法初始化实施记录，实施未启动，请检查本地存储后重试。", storage.RunStopTemporaryFailure, err)
		return
	}
	s.emitPlanChanged(finishCtx, planID)
	preset, err := s.engine.ResolvePreset(runCtx, config.PresetID, conversation.PresetID)
	if err != nil {
		s.failBeforeStart(finishCtx, op, runCtx, prepared, planID, version, "implementation_not_started", "实施预设配置无效，实施未启动，请检查模型配置后重试。", storage.RunStopTemporaryFailure, err)
		return
	}
	presetCopy := *preset
	if len(validationCommands) > 0 {
		presetCopy.SystemPrompt += "\n\n执行已确认的 Shell 验证时，使用已授权的 shell_exec，将验证动作原样传入 command，并提供相应的 validationItemId。描述性验证项只在确有结果时说明已核实。"
	}
	presetCopy.Tools = make([]string, 0, len(config.Tools))
	ceilings := make(map[string]tools.ToolCeiling, len(config.Tools))
	for _, snapshot := range config.Tools {
		entry, ok := s.toolReg.Get(snapshot.Name)
		if !ok || entry.Disabled || entry.Identity != snapshot.Identity || entry.Version != snapshot.Version || string(entry.Risk) != snapshot.Risk {
			s.failBeforeStart(finishCtx, op, runCtx, prepared, planID, version, "implementation_not_started", "工具授权已变化，实施未启动，请核对权限后重试。", storage.RunStopTemporaryFailure, errPlanToolAuthChanged)
			return
		}
		presetCopy.Tools = append(presetCopy.Tools, entry.Name)
		ceilings[entry.Name] = tools.ToolCeiling{Identity: entry.Identity, Version: entry.Version, Revision: entry.Revision, Risk: entry.Risk}
	}
	providerID, modelID, err := agent.ParseModelRef(config.ModelRef)
	if err != nil {
		s.failBeforeStart(finishCtx, op, runCtx, prepared, planID, version, "implementation_not_started", "实施模型配置无效，实施未启动，请检查模型配置后重试。", storage.RunStopTemporaryFailure, err)
		return
	}
	validateWorkspace := func(ctx context.Context) error {
		current, err := s.resolver.Resolve(ctx, conversation.ID)
		if err != nil {
			return err
		}
		if current.Path != effective.Path || current.Mode != effective.Mode {
			return fmt.Errorf("%w: conversation path or mode changed", errPlanWorkspaceChanged)
		}
		identity, err := agent.TaskWorkspaceIdentity(current.Path)
		if err != nil {
			return fmt.Errorf("%w: %w", errPlanWorkspaceChanged, err)
		}
		if identity != workspaceIdentity {
			return fmt.Errorf("%w: workspace identity changed", errPlanWorkspaceChanged)
		}
		return nil
	}
	engineStarted := time.Now()
	_, _, done, err := s.engine.RunPrepared(runCtx, &agent.PreparedRun{
		RunID: runID, ModelRef: config.ModelRef, ProviderID: providerID, ModelID: modelID,
		Conversation: conversation, UserMessage: prepared.UserMessage, AssistantMessage: prepared.AssistantMessage,
		Preset: &presetCopy, Options: agent.RunOptions{
			Source: storage.RunSourcePlanImplementation, PlanID: planID, PlanVersion: version,
			WorkspaceOverride: true, Workspace: effective.Path, WorkspaceBound: true, WorkspaceMode: effective.Mode,
			ProjectID: effective.ProjectID, EndpointID: config.EndpointID, PinModel: true,
			ToolCeilings: ceilings, ApprovalMode: tools.PermissionMode(config.ApprovalMode),
			PermissionCeiling: tools.PermissionMode(config.PermissionMode), ValidateWorkspace: validateWorkspace,
			ValidationCommands: validationCommands,
		},
	})
	s.logPlanPhase("plan.engine_start_completed", engineStarted, planID, version, runID, err == nil)
	if err != nil {
		if errors.Is(err, errPlanWorkspaceChanged) {
			s.failBeforeStart(finishCtx, op, runCtx, prepared, planID, version, "implementation_not_started", "会话工作区已变化，实施未启动，请核对工作区后重试。", storage.RunStopScopeChanged, err)
		} else {
			s.failBeforeStart(finishCtx, op, runCtx, prepared, planID, version, "implementation_not_started", "实施启动检查未通过，实施未启动，请检查模型与工具配置后重试。", storage.RunStopTemporaryFailure, err)
		}
		return
	}
	result := <-done
	if op.Context.Err() != nil {
		interrupted, err := s.runRepo.MarkInterrupted(finishCtx, runID, chain.ConversationID, "应用停止，实施已中断，已有结果保留。")
		if err != nil {
			s.logger.Error("plan.shutdown_reconcile_failed", zap.String("run_id", runID), zap.String("plan_id", planID), zap.String("error_type", fmt.Sprintf("%T", err)))
			return
		}
		if interrupted {
			s.transition(finishCtx, planID, storage.PlanConfirmed, storage.PlanInterrupted, version, runID)
			return
		}
		// 停机可能发生在 Run 已提交终态之后，此时应保留已落库的结果。
	}
	s.transition(finishCtx, planID, storage.PlanConfirmed, plan.ImplementationStatus(result.Status), version, runID)
}

func (s *PlanService) finishPendingImplementation(op *lifecycle.Operation, planID string, version int, runID, conversationID, reason string, stopReason storage.RunStopReason, cause error) {
	s.logPlanStartFailure(planID, runID, cause)
	ctx := op.FinishContext
	var updated bool
	var err error
	if op.Context.Err() != nil {
		updated, err = s.planRepo.InterruptPendingImplementation(ctx, planID, version, runID, conversationID, "应用停止，实施尚未启动。")
	} else {
		updated, err = s.planRepo.FailPendingImplementation(ctx, planID, version, runID, conversationID, reason, stopReason)
	}
	if err != nil {
		s.logger.Error("plan.claim_finalize_failed", zap.String("run_id", runID), zap.String("plan_id", planID), zap.String("error_type", fmt.Sprintf("%T", err)))
		if s.bus != nil {
			s.bus.Publish("chat:event", events.StreamEvent{
				ConversationID: conversationID, RunID: runID, Type: events.EventError,
				Payload:   events.ErrorPayload{Code: "plan_claim_finalize_failed", Message: "实施未启动，暂时无法保存状态。重启应用后可查看恢复结果。"},
				Timestamp: time.Now().UnixMilli(),
			})
		}
	} else if updated {
		s.emitPlanChanged(ctx, planID)
	}
}

func (s *PlanService) logPlanStartFailure(planID, runID string, cause error) {
	if cause == nil || s.logger == nil {
		return
	}
	s.logger.Warn("plan.implementation_start_failed", zap.String("plan_id", planID), zap.String("run_id", runID),
		zap.String("error", storage.DiagnosticErrorText(cause)), zap.String("error_type", fmt.Sprintf("%T", cause)))
}

func classifyPlanStartupVerificationError(err error) (string, storage.RunStopReason) {
	switch {
	case errors.Is(err, errPlanWorkspaceChanged):
		return "计划基线工作区已变化，请更新计划并重新确认。", storage.RunStopScopeChanged
	case errors.Is(err, errPlanConfigChanged):
		return "模型或执行配置已变化，请更新计划并重新确认。", storage.RunStopTemporaryFailure
	case errors.Is(err, errPlanBaselineChanged):
		return "对话或计划基线已变化，请更新计划并重新确认。", storage.RunStopScopeChanged
	default:
		return "实施启动检查未通过，实施未启动，请检查模型与工具配置后重试。", storage.RunStopTemporaryFailure
	}
}

type verifiedPlanVersion struct {
	conversation *storage.Conversation
	effective    workspace.EffectiveWorkspace
	structured   *plan.StructuredPlan
	config       plan.ConfigSnapshot
}

func (s *PlanService) verifyPlanVersion(ctx context.Context, chain *storage.Plan, version *storage.PlanVersion, stage string) (_ *verifiedPlanVersion, err error) {
	started := time.Now()
	var workspaceDuration, baselineDuration, configDuration time.Duration
	defer func() {
		if s.logger == nil {
			return
		}
		s.logger.Info("plan.verification_completed",
			zap.String("stage", stage), zap.String("plan_id", chain.ID), zap.Int("version", version.Version),
			zap.Duration("workspace_duration", workspaceDuration), zap.Duration("baseline_duration", baselineDuration),
			zap.Duration("config_duration", configDuration), zap.Duration("total_duration", time.Since(started)),
			zap.Bool("succeeded", err == nil))
	}()
	conversation, effective, err := s.planWorkspace(ctx, chain.ConversationID)
	if err != nil {
		return nil, err
	}
	workspaceDuration = time.Since(started)
	if version.WorkspacePath != effective.Path || version.WorkspaceMode != effective.Mode {
		return nil, errPlanWorkspaceChanged
	}
	structured, err := plan.Decode([]byte(version.StructuredJSON))
	if err != nil {
		return nil, err
	}
	if err := structured.CheckImplementation(); err != nil {
		return nil, err
	}
	baselineStarted := time.Now()
	if err := verifyPlanBaseline(ctx, effective.Path, version.BaselineJSON, structured); err != nil {
		return nil, err
	}
	baselineDuration = time.Since(baselineStarted)
	configStarted := time.Now()
	config, err := s.verifiedConfig(ctx, conversation, effective, version.ConfigJSON)
	configDuration = time.Since(configStarted)
	if err != nil {
		return nil, err
	}
	return &verifiedPlanVersion{conversation: conversation, effective: effective, structured: structured, config: *config}, nil
}

func (s *PlanService) verifiedConfig(ctx context.Context, conversation *storage.Conversation, effective workspace.EffectiveWorkspace, raw string) (*plan.ConfigSnapshot, error) {
	var expected plan.ConfigSnapshot
	if err := json.Unmarshal([]byte(raw), &expected); err != nil {
		return nil, err
	}
	current, err := s.configSnapshot(ctx, conversation, effective, expected.ModelRef, expected.PresetID, tools.PermissionMode(expected.ApprovalMode))
	if err != nil {
		return nil, err
	}
	changes, err := plan.VerifyConfig(&expected, current)
	if err != nil {
		return nil, err
	}
	if len(changes) > 0 {
		return nil, fmt.Errorf("%w: %s", errPlanConfigChanged, changes[0].Detail)
	}
	return &expected, nil
}

func verifyPlanBaseline(ctx context.Context, root, raw string, structured *plan.StructuredPlan) error {
	var baseline plan.Baseline
	if err := json.Unmarshal([]byte(raw), &baseline); err != nil {
		return err
	}
	changes, err := plan.Verify(ctx, root, structured, &baseline)
	if err != nil {
		return err
	}
	if len(changes) > 0 {
		return fmt.Errorf("%w: %s", errPlanBaselineChanged, changes[0].Detail)
	}
	return nil
}

func (s *PlanService) finishUnstarted(ctx context.Context, prepared *storage.PreparedRunRecord, phase, reason string, stopReason storage.RunStopReason) error {
	if stopReason == "" {
		stopReason = storage.RunStopTemporaryFailure
	}
	return s.runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: prepared.Run.ConversationID,
		AssistantMessageID: prepared.AssistantMessage.ID, MessageStatus: storage.StatusError,
		FailurePhase: phase, FailureReason: reason, FailureCode: string(storage.RunFailureRunPrepareFailed),
		StopReason: stopReason,
	})
}

func (s *PlanService) finishCancelled(ctx context.Context, prepared *storage.PreparedRunRecord) error {
	return s.runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: prepared.Run.ConversationID,
		AssistantMessageID: prepared.AssistantMessage.ID, MessageStatus: storage.StatusCancelled,
	})
}

func (s *PlanService) failBeforeStart(ctx context.Context, op *lifecycle.Operation, runCtx context.Context, prepared *storage.PreparedRunRecord, planID string, version int, phase, reason string, stopReason storage.RunStopReason, cause error) {
	s.logPlanStartFailure(planID, prepared.Run.ID, cause)
	if op.Context.Err() != nil {
		if _, err := s.runRepo.MarkInterrupted(ctx, prepared.Run.ID, prepared.Run.ConversationID, "应用停止，实施尚未启动。"); err != nil {
			s.reportPlanPersistenceError(ctx, planID, prepared.Run.ID, err)
			return
		}
		s.transition(ctx, planID, storage.PlanConfirmed, storage.PlanInterrupted, version, prepared.Run.ID)
		return
	}
	if runCtx.Err() != nil {
		if err := s.finishCancelled(ctx, prepared); err != nil {
			s.reportPlanPersistenceError(ctx, planID, prepared.Run.ID, err)
			return
		}
		s.transition(ctx, planID, storage.PlanConfirmed, storage.PlanCancelled, version, prepared.Run.ID)
		return
	}
	if err := s.finishUnstarted(ctx, prepared, phase, reason, stopReason); err != nil {
		s.reportPlanPersistenceError(ctx, planID, prepared.Run.ID, err)
		return
	}
	s.transition(ctx, planID, storage.PlanConfirmed, storage.PlanNeedsUpdate, version, prepared.Run.ID)
}

// CancelPlan 取消计划链；实施中取消沿用 Engine 的 Run 取消入口。
func (s *PlanService) CancelPlan(planID string, expectedVersion int) (*PlanDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	chain, err := s.planRepo.Get(op.Context, planID)
	if err != nil {
		return nil, err
	}
	if chain.CurrentVersion != expectedVersion {
		return nil, ErrPlanConflict
	}
	switch chain.Status {
	case storage.PlanDraft, storage.PlanRefining:
		if err := s.transition(op.Context, planID, chain.Status, storage.PlanCancelled, chain.CurrentVersion, chain.GenerationRunID); err != nil {
			return nil, err
		}
		if chain.GenerationRunID != "" {
			s.engine.Cancel(chain.GenerationRunID)
		}
	case storage.PlanAwaiting, storage.PlanNeedsUpdate, storage.PlanInterrupted:
		if err := s.transition(op.Context, planID, chain.Status, storage.PlanCancelled, chain.CurrentVersion, chain.GenerationRunID); err != nil {
			return nil, err
		}
	case storage.PlanConfirmed:
		runs, err := s.runRepo.ListByPlanVersion(op.Context, planID, chain.CurrentVersion)
		if err != nil {
			return nil, err
		}
		for _, run := range runs {
			if run.Source != storage.RunSourcePlanImplementation {
				continue
			}
			switch run.Status {
			case storage.RunPending:
				cancelled, err := s.planRepo.CancelPendingImplementation(op.Context, planID, chain.CurrentVersion, run.ID, chain.ConversationID)
				if err != nil {
					return nil, err
				}
				if cancel, ok := s.implementationCancels.Load(run.ID); ok {
					cancel.(context.CancelFunc)()
				}
				if cancelled {
					s.emitPlanChanged(op.Context, planID)
				} else {
					s.engine.Cancel(run.ID)
				}
			case storage.RunRunning:
				if cancel, ok := s.implementationCancels.Load(run.ID); ok {
					cancel.(context.CancelFunc)()
				}
				s.engine.Cancel(run.ID)
			}
		}
	case storage.PlanDone, storage.PlanCancelled:
		return s.GetPlan(planID)
	default:
		return nil, ErrPlanConflict
	}
	return s.GetPlan(planID)
}

// CancelRun 按实施 Run ID 取消并核对计划归属。
func (s *PlanService) CancelRun(runID string) (*PlanDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	run, err := s.runRepo.Get(op.Context, runID)
	if err != nil {
		return nil, err
	}
	if run.Source != storage.RunSourcePlanImplementation || run.PlanID == "" {
		return nil, ErrPlanConflict
	}
	return s.CancelPlan(run.PlanID, run.PlanVersion)
}

// GetPlan 查询计划链、不可变版本和 Run 记录。
func (s *PlanService) GetPlan(planID string) (*PlanDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	chain, err := s.planRepo.Get(op.Context, planID)
	if err != nil {
		return nil, err
	}
	versions, err := s.planRepo.ListVersions(op.Context, planID)
	if err != nil {
		return nil, err
	}
	runs, err := s.runRepo.ListByPlan(op.Context, planID)
	if err != nil {
		return nil, err
	}
	dto := &PlanDTO{
		ID: chain.ID, ConversationID: chain.ConversationID, ProjectID: chain.ProjectID,
		CurrentVersion: chain.CurrentVersion, Status: chain.Status, GenerationRunID: chain.GenerationRunID,
		Revision: chain.Revision, CreatedAt: chain.CreatedAt, UpdatedAt: chain.UpdatedAt,
		Versions: make([]PlanVersionDTO, 0, len(versions)), Runs: make([]PlanRunDTO, 0, len(runs)),
	}
	for _, version := range versions {
		dto.Versions = append(dto.Versions, PlanVersionDTO{
			Version: version.Version, Body: version.Body, Structured: json.RawMessage(version.StructuredJSON),
			PlanningRunID: version.PlanningRunID, WorkspacePath: version.WorkspacePath, WorkspaceMode: version.WorkspaceMode,
			Baseline: json.RawMessage(version.BaselineJSON), Config: json.RawMessage(version.ConfigJSON), CreatedAt: version.CreatedAt,
		})
	}
	for _, run := range runs {
		dto.Runs = append(dto.Runs, PlanRunDTO{
			ID: run.ID, Source: run.Source, Status: run.Status, PlanVersion: run.PlanVersion,
			UserMessageID: run.UserMessageID, FailurePhase: run.FailurePhase, FailureReason: run.FailureReason, CreatedAt: run.CreatedAt,
			ClaimedAt: run.ClaimedAt, FinishedAt: run.FinishedAt,
		})
	}
	return dto, nil
}

// ListPlans 返回会话的全部计划链。
func (s *PlanService) ListPlans(conversationID string) ([]PlanDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	chains, err := s.planRepo.ListByConversation(op.Context, conversationID)
	if err != nil {
		return nil, err
	}
	out := make([]PlanDTO, 0, len(chains))
	for i := range chains {
		dto, err := s.GetPlan(chains[i].ID)
		if err != nil {
			return nil, err
		}
		out = append(out, *dto)
	}
	return out, nil
}

// GetActivePlan 返回会话当前未结束的计划链。
func (s *PlanService) GetActivePlan(conversationID string) (*PlanDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	chain, err := s.planRepo.GetActiveByConversation(op.Context, conversationID)
	if err != nil {
		return nil, err
	}
	return s.GetPlan(chain.ID)
}

func (s *PlanService) planWorkspace(ctx context.Context, conversationID string) (*storage.Conversation, workspace.EffectiveWorkspace, error) {
	conversation, err := s.convRepo.Get(ctx, conversationID)
	if err != nil {
		return nil, workspace.EffectiveWorkspace{}, err
	}
	if s.resolver == nil {
		return nil, workspace.EffectiveWorkspace{}, fmt.Errorf("workspace resolver is required")
	}
	effective, err := s.resolver.Resolve(ctx, conversationID)
	if err != nil {
		return nil, workspace.EffectiveWorkspace{}, err
	}
	if effective.Mode == storage.WorkspaceUnbound || effective.Path == "" {
		return nil, workspace.EffectiveWorkspace{}, fmt.Errorf("plan mode requires a bound workspace")
	}
	return conversation, effective, nil
}

func (s *PlanService) configSnapshot(ctx context.Context, conversation *storage.Conversation, effective workspace.EffectiveWorkspace, modelRef, presetID string, approvalMode tools.PermissionMode) (*plan.ConfigSnapshot, error) {
	if presetID == "" {
		presetID = conversation.PresetID
	}
	preset, err := s.engine.ResolvePreset(ctx, presetID, conversation.PresetID)
	if err != nil {
		return nil, err
	}
	if !preset.AllowsEntry(agent.PresetEntryPlan) {
		return nil, ErrPlanEntryDisabled
	}
	providerID, modelID, err := agent.ParseModelRef(modelRef)
	if err != nil {
		return nil, err
	}
	entries, err := s.toolReg.SnapshotWhitelist(preset.Tools)
	if err != nil {
		return nil, err
	}
	toolSnapshots := make([]plan.ToolSnapshot, 0, len(entries))
	for _, entry := range entries {
		toolSnapshots = append(toolSnapshots, plan.ToolSnapshot{Name: entry.Name, Identity: entry.Identity, Version: entry.Version, Risk: string(entry.Risk)})
	}
	endpointID := providerID
	if s.providerRepo != nil {
		provider, err := s.providerRepo.Get(ctx, providerID)
		if err != nil {
			return nil, err
		}
		endpointID = providerpkg.ProviderRouteIdentity(provider)
	}
	permissionMode := preset.PermissionMode
	if approvalMode != "" {
		permissionMode = approvalMode
	}
	config := &plan.ConfigSnapshot{
		ModelRef: modelRef, ProviderID: providerID, ModelID: modelID, EndpointID: endpointID,
		PresetID: preset.ID, PermissionMode: string(permissionMode), ApprovalMode: string(approvalMode), WorkspacePath: effective.Path,
		WorkspaceMode: effective.Mode, Tools: toolSnapshots, PinModel: true,
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	return config, nil
}

func (s *PlanService) transition(ctx context.Context, planID, from, to string, version int, runID string) error {
	if !plan.TransitionAllowed(from, to) {
		return ErrPlanConflict
	}
	if err := s.planRepo.Transition(ctx, planID, from, to, version, runID); err != nil {
		if !errors.Is(err, storage.ErrNotFound) && !errors.Is(err, ErrPlanConflict) {
			s.reportPlanPersistenceError(ctx, planID, runID, err)
		}
		return err
	}
	s.emitPlanChanged(ctx, planID)
	return nil
}

func (s *PlanService) reportPlanPersistenceError(ctx context.Context, planID, runID string, cause error) {
	if cause == nil {
		return
	}
	s.logger.Error("plan.finalize_failed", zap.String("plan_id", planID), zap.String("run_id", runID), zap.String("error_type", fmt.Sprintf("%T", cause)))
	conversationID := ""
	if chain, err := s.planRepo.Get(ctx, planID); err == nil {
		conversationID = chain.ConversationID
		if chain.Status == storage.PlanConfirmed {
			if _, err := s.planRepo.RecoverConfirmedFromRuns(ctx); err != nil {
				s.logger.Error("plan.reconcile_failed", zap.String("plan_id", planID), zap.String("run_id", runID), zap.String("error_type", fmt.Sprintf("%T", err)))
			} else {
				s.emitPlanChanged(ctx, planID)
			}
		}
	}
	if s.bus != nil {
		s.bus.Publish("chat:event", events.StreamEvent{
			ConversationID: conversationID, RunID: runID, Type: events.EventError,
			Payload: events.ErrorPayload{
				Code: "plan_finalize_failed", Message: "计划状态保存失败，请检查本地存储。",
				Retryable: true, FailureCode: string(storage.RunFailureInternal),
			},
			Timestamp: time.Now().UnixMilli(),
		})
	}
}

func (s *PlanService) logPlanPhase(event string, started time.Time, planID string, version int, runID string, succeeded bool) {
	if s.logger == nil {
		return
	}
	fields := []zap.Field{
		zap.String("plan_id", planID), zap.Int("version", version),
		zap.Duration("duration", time.Since(started)), zap.Bool("succeeded", succeeded),
	}
	if runID != "" {
		fields = append(fields, zap.String("run_id", runID))
	}
	s.logger.Info(event, fields...)
}

func (s *PlanService) publishPlanChanged(conversationID, runID, planID string, version int, status string, revision int64) {
	if s.bus == nil {
		return
	}
	s.bus.Publish("chat:event", events.StreamEvent{
		ConversationID: conversationID, RunID: runID, Type: events.EventPlanChanged,
		Payload: events.PlanChangedPayload{ConversationID: conversationID, RunID: runID,
			PlanID: planID, Version: version, Status: status, Revision: revision},
		Timestamp: time.Now().UnixMilli(),
	})
}

func (s *PlanService) emitPlanChanged(ctx context.Context, planID string) {
	if s.bus == nil {
		return
	}
	chain, err := s.planRepo.Get(ctx, planID)
	if err != nil {
		return
	}
	runID := chain.GenerationRunID
	if runs, err := s.runRepo.ListByPlanVersion(ctx, chain.ID, chain.CurrentVersion); err == nil {
		for _, run := range runs {
			if run.Source == storage.RunSourcePlanImplementation {
				runID = run.ID
				break
			}
		}
	}
	s.publishPlanChanged(chain.ConversationID, runID, chain.ID, chain.CurrentVersion, chain.Status, chain.Revision)
}
