package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workspace"
)

// DTO：前后端数据结构。
type (
	ConversationDTO struct {
		ID                 string    `json:"id"`
		Title              string    `json:"title"`
		ModelRef           string    `json:"modelRef"`
		SystemPrompt       string    `json:"systemPrompt"`
		ProjectID          string    `json:"projectId"`
		WorkspacePath      string    `json:"workspacePath"`
		WorkspaceMode      string    `json:"workspaceMode"`
		EffectiveWorkspace string    `json:"effectiveWorkspace"`
		WorkspaceError     string    `json:"workspaceError,omitempty"`
		PresetID           string    `json:"presetId"`
		Pinned             bool      `json:"pinned"`
		CreatedAt          time.Time `json:"createdAt"`
		UpdatedAt          time.Time `json:"updatedAt"`
	}
	// ConversationSummaryDTO 只包含侧栏与导航所需字段，不触发工作区解析。
	ConversationSummaryDTO struct {
		ID                 string    `json:"id"`
		Title              string    `json:"title"`
		ModelRef           string    `json:"modelRef"`
		ProjectID          string    `json:"projectId"`
		WorkspacePath      string    `json:"workspacePath"`
		WorkspaceMode      string    `json:"workspaceMode"`
		EffectiveWorkspace string    `json:"effectiveWorkspace"`
		WorkspaceError     string    `json:"workspaceError,omitempty"`
		PresetID           string    `json:"presetId"`
		Pinned             bool      `json:"pinned"`
		UpdatedAt          time.Time `json:"updatedAt"`
		LatestTaskID       string    `json:"latestTaskId,omitempty"`
		LatestTaskStatus   string    `json:"latestTaskStatus,omitempty"`
		LatestTaskRevision int64     `json:"latestTaskRevision,omitempty"`
	}
	// ConversationPageRequest 描述侧栏或搜索的一次游标分页查询。
	ConversationPageRequest struct {
		Scope      string   `json:"scope"`
		ProjectID  string   `json:"projectId,omitempty"`
		ProjectIDs []string `json:"projectIds,omitempty"`
		Query      string   `json:"query,omitempty"`
		Cursor     string   `json:"cursor,omitempty"`
		Limit      int      `json:"limit,omitempty"`
	}
	// ConversationPageDTO 返回一页轻量会话摘要与下一页游标。
	ConversationPageDTO struct {
		Items      []ConversationSummaryDTO `json:"items"`
		NextCursor string                   `json:"nextCursor"`
		HasMore    bool                     `json:"hasMore"`
	}
	PartDTO struct {
		Seq     int    `json:"seq"`
		Type    string `json:"type"`
		Content string `json:"content"`
	}
	MessageDTO struct {
		AutoContinuation          bool                     `json:"autoContinuation,omitempty"`
		Attachments               []storage.AttachmentInfo `json:"attachments,omitempty"`
		PlanGenerationID          string                   `json:"planGenerationId,omitempty"`
		PlanImplementationVersion int                      `json:"planImplementationVersion,omitempty"`
		GoalID                    string                   `json:"goalId,omitempty"`
		GoalTurn                  int                      `json:"goalTurn,omitempty"`
		GoalSystemTurn            bool                     `json:"goalSystemTurn,omitempty"`
		FailureCode               string                   `json:"failureCode,omitempty"`
		ID                        string                   `json:"id"`
		Role                      string                   `json:"role"`
		Status                    string                   `json:"status"`
		RunID                     string                   `json:"runId"`
		CreatedAt                 time.Time                `json:"createdAt"`
		Parts                     []PartDTO                `json:"parts"`
		Progress                  *MessageProgressDTO      `json:"progress,omitempty"`
	}
	SendResult struct {
		UserMessageID      string `json:"userMessageId"`
		AssistantMessageID string `json:"assistantMessageId"`
		RunID              string `json:"runId"`
		replayed           bool
	}
)

// ChatService 会话与对话 API（T5）。
type ChatService struct {
	engine        *agent.Engine
	convRepo      *storage.ConversationRepo
	msgRepo       *storage.MessageRepo
	resolver      *workspace.Resolver
	planRepo      *storage.PlanRepo
	goalRepo      *storage.GoalRepo
	lifecycle     *lifecycle.Manager
	fullAccess    *fullAccessState
	taskRepo      *storage.ConversationTaskRepo
	runRepo       *storage.RunRepo
	taskBus       *eventbus.Bus
	usageRepo     *storage.UsageRepo
	models        observabilityModelCatalog
	desktopRunner *agent.DesktopChatRunner
	queueRepo     *storage.ChatInputQueueRepo
	queueManager  *agent.ChatQueueManager
}

// ConfigureDesktopChatRunner 仅由应用装配入口注入受信桌面执行能力。
func ConfigureDesktopChatRunner(chat *ChatService, runner *agent.DesktopChatRunner) {
	if chat != nil {
		chat.desktopRunner = runner
	}
}

// ConfigureChatGoalGuard 注入目标存储，供预设切换守卫复核未结束目标。
func ConfigureChatGoalGuard(chat *ChatService, goalRepo *storage.GoalRepo) {
	if chat != nil {
		chat.goalRepo = goalRepo
	}
}

// NewChatService 创建 ChatService。
func NewChatService(engine *agent.Engine, convRepo *storage.ConversationRepo, msgRepo *storage.MessageRepo, resolvers ...*workspace.Resolver) *ChatService {
	var resolver *workspace.Resolver
	if len(resolvers) > 0 {
		resolver = resolvers[0]
	}
	return &ChatService{engine: engine, convRepo: convRepo, msgRepo: msgRepo, resolver: resolver}
}

// NewChatServiceWithPlanGuard 创建带未结束计划保护的聊天服务。
func NewChatServiceWithPlanGuard(engine *agent.Engine, convRepo *storage.ConversationRepo, msgRepo *storage.MessageRepo, resolver *workspace.Resolver, planRepo *storage.PlanRepo, managers ...*lifecycle.Manager) *ChatService {
	service := &ChatService{engine: engine, convRepo: convRepo, msgRepo: msgRepo, resolver: resolver, planRepo: planRepo}
	if len(managers) > 0 {
		service.lifecycle = managers[0]
	}
	return service
}

var errPresetNotSelectable = errors.New("该预设不可直接选择，请从能力预设列表选择")

func validateSelectablePresetID(presetID string) error {
	preset, ok := agent.FindBuiltinPreset(presetID)
	if !ok || !preset.Selectable {
		return errPresetNotSelectable
	}
	return nil
}

// ActivePlanError 表示普通发送被会话内未结束计划阻止。
type ActivePlanError struct {
	PlanID  string
	Version int
	Status  string
}

func (e *ActivePlanError) Error() string {
	return fmt.Sprintf("当前对话有未结束的计划（版本 %d，状态 %s），请补充计划、取消计划或从新对话发起", e.Version, e.Status)
}

func toConversationDTO(ctx context.Context, c *storage.Conversation, resolver *workspace.Resolver) ConversationDTO {
	dto := ConversationDTO{
		ID:            c.ID,
		Title:         c.Title,
		ModelRef:      c.ModelID,
		SystemPrompt:  c.SystemPrompt,
		ProjectID:     c.ProjectID,
		WorkspacePath: c.WorkspacePath,
		WorkspaceMode: c.WorkspaceMode,
		PresetID:      c.PresetID,
		Pinned:        c.Pinned,
		CreatedAt:     c.CreatedAt,
		UpdatedAt:     c.UpdatedAt,
	}
	if resolver != nil {
		effective, err := resolver.Resolve(ctx, c.ID)
		if err != nil {
			dto.WorkspaceError = err.Error()
		} else {
			dto.EffectiveWorkspace = effective.Path
		}
	}
	return dto
}

func toConversationSummaryDTO(c *storage.Conversation) ConversationSummaryDTO {
	return ConversationSummaryDTO{
		ID:                 c.ID,
		Title:              c.Title,
		ModelRef:           c.ModelID,
		ProjectID:          c.ProjectID,
		WorkspacePath:      c.WorkspacePath,
		WorkspaceMode:      c.WorkspaceMode,
		PresetID:           c.PresetID,
		Pinned:             c.Pinned,
		UpdatedAt:          c.UpdatedAt,
		LatestTaskID:       c.LatestTaskID,
		LatestTaskStatus:   c.LatestTaskStatus,
		LatestTaskRevision: c.LatestTaskRevision,
	}
}

// ListConversations 返回会话列表（置顶优先、时间倒序）。
func (s *ChatService) ListConversations() ([]ConversationDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	convs, err := s.convRepo.List(op.Context)
	if err != nil {
		return nil, err
	}
	out := make([]ConversationDTO, 0, len(convs))
	for i := range convs {
		out = append(out, toConversationDTO(op.Context, &convs[i], s.resolver))
	}
	return out, nil
}

// ListConversationPage 按范围读取轻量会话摘要，避免侧栏逐条解析工作区。
func (s *ChatService) ListConversationPage(request ConversationPageRequest) (ConversationPageDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return ConversationPageDTO{}, err
	}
	defer op.Done()

	request.Scope = strings.TrimSpace(request.Scope)
	request.ProjectID = strings.TrimSpace(request.ProjectID)
	request.Query = strings.TrimSpace(request.Query)
	if request.Limit == 0 {
		request.Limit = storage.DefaultConversationPageLimit
	}
	if request.Limit < 1 || request.Limit > storage.MaxConversationPageLimit {
		return ConversationPageDTO{}, fmt.Errorf("会话分页条数必须在 1 到 %d 之间", storage.MaxConversationPageLimit)
	}
	page, err := s.convRepo.ListPage(op.Context, storage.ConversationPageFilter{
		Scope:      request.Scope,
		ProjectID:  request.ProjectID,
		ProjectIDs: request.ProjectIDs,
		Query:      request.Query,
		Cursor:     request.Cursor,
		Limit:      request.Limit,
	})
	if err != nil {
		return ConversationPageDTO{}, err
	}
	items := make([]ConversationSummaryDTO, 0, len(page.Items))
	for i := range page.Items {
		items = append(items, toConversationSummaryDTO(&page.Items[i]))
	}
	return ConversationPageDTO{Items: items, NextCursor: page.NextCursor, HasMore: page.HasMore}, nil
}

// ListConversationSummaries 返回全部轻量会话摘要，不触发工作区解析。
func (s *ChatService) ListConversationSummaries() ([]ConversationSummaryDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	conversations, err := s.convRepo.ListSummaries(op.Context)
	if err != nil {
		return nil, err
	}
	out := make([]ConversationSummaryDTO, 0, len(conversations))
	for i := range conversations {
		out = append(out, toConversationSummaryDTO(&conversations[i]))
	}
	return out, nil
}

// GetConversation 读取单个会话的完整导航与工作区详情。
func (s *ChatService) GetConversation(id string) (*ConversationDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	conversation, err := s.convRepo.Get(op.Context, id)
	if err != nil {
		return nil, err
	}
	dto := toConversationDTO(op.Context, conversation, s.resolver)
	return &dto, nil
}

// CreateConversation 在独立对话区打开新对话：已有空对话时复用，否则创建会话。presetID 为空时使用标准预设。
func (s *ChatService) CreateConversation(modelRef, presetID string) (*ConversationDTO, error) {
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
	c := &storage.Conversation{
		Title:         "新对话",
		ModelID:       modelRef,
		PresetID:      presetID,
		WorkspaceMode: storage.WorkspaceUnbound,
	}
	conversation, err := s.convRepo.CreateOrReuseEmpty(op.Context, c)
	if err != nil {
		return nil, err
	}
	dto := toConversationDTO(op.Context, conversation, s.resolver)
	return &dto, nil
}

// GetConversationTitle 首次提交后仅回读所属会话标题，避免重新解析整个列表的工作区。
func (s *ChatService) GetConversationTitle(id string) (string, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return "", err
	}
	defer op.Done()
	c, err := s.convRepo.Get(op.Context, id)
	if err != nil {
		return "", err
	}
	return c.Title, nil
}

// RenameConversation 重命名会话。
func (s *ChatService) RenameConversation(id, title string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	return s.convRepo.Rename(op.Context, id, title)
}

// SetConversationPreset 保存会话默认能力预设，单次审批选择仍只作用于 Run。
func (s *ChatService) SetConversationPreset(conversationID, presetID string) error {
	if strings.TrimSpace(presetID) == "" {
		return errors.New("请选择对话的能力预设")
	}
	if err := validateSelectablePresetID(presetID); err != nil {
		return err
	}
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	releaseConfig, err := s.engine.LockConversationConfig(op.Context, conversationID)
	if err != nil {
		return err
	}
	defer releaseConfig()
	if _, err := s.convRepo.Get(op.Context, conversationID); err != nil {
		return err
	}
	if s.engine.IsBusy(conversationID) {
		return errors.New("本轮执行结束后再切换能力预设")
	}
	if err := s.requireNoActivePlan(op.Context, conversationID); err != nil {
		return err
	}
	if err := s.requireNoUnfinishedGoal(op.Context, conversationID); err != nil {
		return err
	}
	return s.convRepo.SetPreset(op.Context, conversationID, presetID)
}

// SetConversationPinned 置顶/取消置顶。
func (s *ChatService) SetConversationPinned(id string, pinned bool) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	return s.convRepo.SetPinned(op.Context, id, pinned)
}

// DeleteConversation 删除会话（级联消息）。
func (s *ChatService) DeleteConversation(id string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	if access := s.fullAccess; access != nil {
		if err := access.stopMatching(nil, func(run FullAccessRunDTO) bool { return run.ConversationID == id }, "conversation_deleted"); err != nil {
			return err
		}
	}
	if err := s.convRepo.Delete(op.Context, id); err != nil {
		return err
	}
	s.engine.Approval().ClearSessionAllow(id)
	return nil
}

// ListMessages 返回会话的全部消息（含片段）。
func (s *ChatService) ListMessages(conversationID string) ([]MessageDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	all, err := s.msgRepo.ListByConversationWithProgress(op.Context, conversationID)
	if err != nil {
		return nil, err
	}
	out := make([]MessageDTO, 0, len(all))
	for _, mwp := range all {
		parts := make([]PartDTO, 0, len(mwp.Parts))
		for _, p := range mwp.Parts {
			// 旧版错误片段可能含上游原文。保留序号，展示由 failureCode 和 Run ID 驱动。
			if p.Type == storage.PartError {
				p.Content = "本轮执行失败。"
			} else if p.Type == storage.PartText && mwp.Message.Role == storage.RoleUser && mwp.GoalTurn == 1 && mwp.GoalObjective != "" {
				// 首轮 Goal 的持久输入包含内部执行指令，界面只保留用户目标原话。
				p.Content = mwp.GoalObjective
			}
			parts = append(parts, PartDTO{Seq: p.Seq, Type: p.Type, Content: p.Content})
		}
		out = append(out, MessageDTO{
			AutoContinuation:          mwp.AutoContinuation,
			Attachments:               mwp.Attachments,
			PlanGenerationID:          mwp.PlanGenerationID,
			PlanImplementationVersion: mwp.PlanImplementationVersion,
			GoalID:                    mwp.GoalID,
			GoalTurn:                  mwp.GoalTurn,
			GoalSystemTurn:            mwp.GoalSystemTurn,
			FailureCode:               mwp.FailureCode,
			ID:                        mwp.Message.ID,
			Role:                      mwp.Message.Role,
			Status:                    mwp.Message.Status,
			RunID:                     mwp.Message.RunID,
			CreatedAt:                 mwp.Message.CreatedAt,
			Parts:                     parts,
			Progress:                  toMessageProgressDTO(mwp.Progress),
		})
	}
	return out, nil
}

// SendMessage 发送用户消息并触发流式生成。
// 同步返回消息 ID，后续流式事件通过 chat:event 推送。
// 未指定审批档位时沿用所选预设的默认审批规则。
func (s *ChatService) SendMessage(conversationID, content, modelRef, presetID, reasoningEffort string) (*SendResult, error) {
	return s.sendMessage(conversationID, content, modelRef, presetID, reasoningEffort, "", nil)
}

// SendMessageWithApproval 为本轮对话选择审批档位，不修改会话或预设的默认值。
func (s *ChatService) SendMessageWithApproval(conversationID, content, modelRef, presetID, reasoningEffort, approvalMode string) (*SendResult, error) {
	if approvalMode != "" && s.fullAccess != nil {
		if err := s.fullAccess.stopMatching(nil, func(run FullAccessRunDTO) bool { return run.ConversationID == conversationID }, "permission_mode_changed"); err != nil {
			return nil, err
		}
	}
	return s.sendMessage(conversationID, content, modelRef, presetID, reasoningEffort, tools.PermissionMode(approvalMode), nil)
}

func (s *ChatService) sendMessage(conversationID, content, modelRef, presetID, reasoningEffort string, approvalMode tools.PermissionMode, attachmentIDs []string) (*SendResult, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if strings.TrimSpace(content) == "" && len(attachmentIDs) == 0 {
		return nil, errEmptyContent
	}
	if err := s.requireNoActivePlan(op.Context, conversationID); err != nil {
		return nil, err
	}
	// 准入 Operation 仅覆盖本次调用；Run 由 Engine 的生命周期独立取消。
	userMsg, assistantMsg, _, err := s.runDesktop(context.WithoutCancel(op.Context), conversationID, content, modelRef, presetID, agent.RunOptions{
		ReasoningEffort: reasoningEffort, ApprovalMode: approvalMode, AllowTitleSummary: true,
		AttachmentIDs: attachmentIDs,
	})
	if err != nil {
		return nil, err
	}
	s.publishTaskForRun(conversationID, assistantMsg.RunID)
	return &SendResult{
		UserMessageID:      userMsg.ID,
		AssistantMessageID: assistantMsg.ID,
		RunID:              assistantMsg.RunID,
	}, nil
}

func (s *ChatService) runDesktop(ctx context.Context, conversationID, content, modelRef, presetID string, options agent.RunOptions) (*storage.Message, *storage.Message, <-chan agent.RunResult, error) {
	if s.desktopRunner != nil {
		return s.desktopRunner.Run(ctx, conversationID, content, modelRef, presetID, options)
	}
	return s.engine.RunWithOptions(ctx, conversationID, content, modelRef, presetID, options)
}

// CancelRun 取消一次生成；若会话仍有待执行队列项，先持久暂停队列再取消（§5.12）。
func (s *ChatService) CancelRun(runID string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	if s.queueRepo != nil && s.runRepo != nil && runID != "" {
		if run, runErr := s.runRepo.Get(op.Context, runID); runErr == nil {
			if snap, pauseErr := s.queueRepo.PauseIfWaiting(op.Context, run.ConversationID, "user_cancelled"); pauseErr == nil && snap.Paused && s.queueManager != nil {
				s.queueManager.PublishSnapshotChange(op.Context, run.ConversationID, "", "user_cancelled")
			}
		}
	}
	if access := s.fullAccess; access != nil {
		if err := access.stop(runID, "revoked", "cancelled"); err != nil {
			return err
		}
	}
	s.engine.Cancel(runID)
	return nil
}

func (s *ChatService) requireNoActivePlan(ctx context.Context, conversationID string) error {
	if s.planRepo == nil {
		return nil
	}
	active, err := s.planRepo.GetActiveByConversation(ctx, conversationID)
	if err == nil {
		return &ActivePlanError{PlanID: active.ID, Version: active.CurrentVersion, Status: active.Status}
	}
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	return err
}

func (s *ChatService) requireNoUnfinishedGoal(ctx context.Context, conversationID string) error {
	if s.goalRepo == nil {
		return nil
	}
	goals, err := s.goalRepo.ListByConversation(ctx, conversationID)
	if err != nil {
		return err
	}
	for _, goal := range goals {
		switch goal.Status {
		case storage.GoalActive, storage.GoalPaused, storage.GoalBlocked, storage.GoalAwaitingReview:
			return errors.New("请先完成或终止当前目标")
		}
	}
	return nil
}

// ResolveApproval 前端提交工具审批决策（T6 审批流入口）。
func (s *ChatService) ResolveApproval(toolCallID string, allow, remember bool) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	return s.engine.Approval().Resolve(toolCallID, tools.ApprovalDecision{Allow: allow, Remember: remember})
}

// IsGenerating 返回会话是否正在生成。
func (s *ChatService) IsGenerating(conversationID string) bool {
	return s.engine.IsBusy(conversationID)
}

// GetRunMessageStatus 返回指定会话 Run 的助手消息状态，供后台对账做窄查询。
func (s *ChatService) GetRunMessageStatus(conversationID, runID string) (string, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return "", err
	}
	defer op.Done()
	if s.runRepo == nil {
		return "", errors.New("运行记录未配置")
	}
	return s.runRepo.GetMessageStatus(op.Context, conversationID, runID)
}
