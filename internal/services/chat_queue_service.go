package services

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
)

// ChatInputSubmitInput 是桌面普通聊天统一提交入口的输入。
type ChatInputSubmitInput struct {
	ConversationID       string   `json:"conversationId"`
	RequestID            string   `json:"requestId"`
	Delivery             string   `json:"delivery"` // auto / steer
	Content              string   `json:"content"`
	ModelRef             string   `json:"modelRef"`
	PresetID             string   `json:"presetId"`
	ReasoningEffort      string   `json:"reasoningEffort"`
	ApprovalMode         string   `json:"approvalMode"`
	AttachmentIDs        []string `json:"attachmentIds,omitempty"`
	ExpectedActiveRunID  string   `json:"expectedActiveRunId,omitempty"`
	TaskID               string   `json:"taskId,omitempty"`
	TaskAction           string   `json:"taskAction,omitempty"` // continue / supplement / new
	ExpectedTaskRevision int64    `json:"expectedTaskRevision,omitempty"`
	FullAccessSessionID  string   `json:"fullAccessSessionId,omitempty"`
}

// ChatInputSubmitResultDTO 同时表达立即启动和已入队两种回执；OK=true 表示输入已持久接收。
type ChatInputSubmitResultDTO struct {
	OK                 bool          `json:"ok"`
	Disposition        string        `json:"disposition,omitempty"` // started / queued / rejected
	ErrorCode          string        `json:"errorCode,omitempty"`
	Message            string        `json:"message,omitempty"`
	Snapshot           *ChatQueueDTO `json:"snapshot,omitempty"`
	ItemID             string        `json:"itemId,omitempty"`
	RunID              string        `json:"runId,omitempty"`
	UserMessageID      string        `json:"userMessageId,omitempty"`
	AssistantMessageID string        `json:"assistantMessageId,omitempty"`
	Revision           int64         `json:"revision"`
}

// ChatQueueItemDTO 是队列托盘的轻量行视图，正文仅暴露截断摘要。
type ChatQueueItemDTO struct {
	ID              string   `json:"id"`
	Delivery        string   `json:"delivery"`
	State           string   `json:"state"`
	Position        int      `json:"position"`
	Revision        int64    `json:"revision"`
	ContentPreview  string   `json:"contentPreview"`
	AttachmentCount int      `json:"attachmentCount"`
	ModelRef        string   `json:"modelRef,omitempty"`
	PresetID        string   `json:"presetId,omitempty"`
	ReasoningEffort string   `json:"reasoningEffort,omitempty"`
	ApprovalMode    string   `json:"approvalMode,omitempty"`
	TaskID          string   `json:"taskId,omitempty"`
	TaskAction      string   `json:"taskAction,omitempty"`
	TargetRunID     string   `json:"targetRunId,omitempty"`
	RunID           string   `json:"runId,omitempty"`
	ReasonCode      string   `json:"reasonCode,omitempty"`
	AllowedActions  []string `json:"allowedActions"`
	CreatedAt       int64    `json:"createdAt"`
}

// ChatQueueAttachmentDTO 是队列项附件的安全元数据。
type ChatQueueAttachmentDTO struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	Size      int    `json:"size"`
	Source    string `json:"source"`
}

// ChatQueueItemDetailDTO 供编辑按需读取完整正文、附件及读取时的队列修订。
type ChatQueueItemDetailDTO struct {
	Item          ChatQueueItemDTO         `json:"item"`
	Content       string                   `json:"content"`
	Attachments   []ChatQueueAttachmentDTO `json:"attachments"`
	QueueRevision int64                    `json:"queueRevision"`
}

// ChatQueueDTO 是某会话当前队列的一致快照。
type ChatQueueDTO struct {
	ConversationID      string             `json:"conversationId"`
	Revision            int64              `json:"revision"`
	Paused              bool               `json:"paused"`
	PauseReason         string             `json:"pauseReason,omitempty"`
	ActiveItemID        string             `json:"activeItemId,omitempty"`
	ActiveRunID         string             `json:"activeRunId,omitempty"`
	ActiveMessageID     string             `json:"activeMessageId,omitempty"`
	Items               []ChatQueueItemDTO `json:"items"`
	CanSubmit           bool               `json:"canSubmit"`
	CanSteer            bool               `json:"canSteer"`
	CanQueueAttachments bool               `json:"canQueueAttachments"`
}

// ChatQueueMutationResultDTO 以稳定错误码返回预期业务冲突。
type ChatQueueMutationResultDTO struct {
	OK        bool          `json:"ok"`
	ErrorCode string        `json:"errorCode,omitempty"`
	Message   string        `json:"message,omitempty"`
	Snapshot  *ChatQueueDTO `json:"snapshot,omitempty"`
}

// UpdateChatQueueItemInput 编辑未启动队项的正文、附件与模型参数。
type UpdateChatQueueItemInput struct {
	ConversationID        string   `json:"conversationId"`
	ItemID                string   `json:"itemId"`
	ExpectedQueueRevision int64    `json:"expectedQueueRevision"`
	ExpectedItemRevision  int64    `json:"expectedItemRevision"`
	Content               string   `json:"content"`
	AttachmentIDs         []string `json:"attachmentIds,omitempty"`
	ModelRef              string   `json:"modelRef"`
	PresetID              string   `json:"presetId"`
	ReasoningEffort       string   `json:"reasoningEffort"`
	ReasoningEffortSet    bool     `json:"reasoningEffortSet"`
	ApprovalMode          string   `json:"approvalMode"`
	ApprovalModeSet       bool     `json:"approvalModeSet"`
}

// MoveChatQueueItemInput 调整队项顺序。
type MoveChatQueueItemInput struct {
	ConversationID        string `json:"conversationId"`
	ItemID                string `json:"itemId"`
	ExpectedQueueRevision int64  `json:"expectedQueueRevision"`
	ExpectedItemRevision  int64  `json:"expectedItemRevision"`
	Direction             string `json:"direction"`
}

// DeleteChatQueueItemInput 删除未启动队项。
type DeleteChatQueueItemInput struct {
	ConversationID        string `json:"conversationId"`
	ItemID                string `json:"itemId"`
	ExpectedQueueRevision int64  `json:"expectedQueueRevision"`
	ExpectedItemRevision  int64  `json:"expectedItemRevision"`
}

// ClearChatQueueInput 清空可编辑等待项。
type ClearChatQueueInput struct {
	ConversationID        string `json:"conversationId"`
	ExpectedQueueRevision int64  `json:"expectedQueueRevision"`
	Confirm               bool   `json:"confirm"`
}

// SetChatQueuePausedInput 暂停或恢复队列自动派发。
type SetChatQueuePausedInput struct {
	ConversationID        string `json:"conversationId"`
	ExpectedQueueRevision int64  `json:"expectedQueueRevision"`
	Paused                bool   `json:"paused"`
}

// StopChatQueueCurrentInput 停止当前运行并暂停待执行队列。
type StopChatQueueCurrentInput struct {
	ConversationID        string `json:"conversationId"`
	ExpectedQueueRevision int64  `json:"expectedQueueRevision"`
	ExpectedActiveRunID   string `json:"expectedActiveRunId,omitempty"`
}

// ConfigureChatQueue 由应用装配入口注入持久队列仓储和调度器。
func ConfigureChatQueue(chat *ChatService, repo *storage.ChatInputQueueRepo, manager *agent.ChatQueueManager) {
	if chat != nil {
		chat.queueRepo = repo
		chat.queueManager = manager
	}
}

// ConfigureChatQueueService 完成桌面普通聊天队列、调度器与受信 Dispatcher 的装配。
func ConfigureChatQueueService(chat *ChatService, repo *storage.ChatInputQueueRepo, runRepo *storage.RunRepo, planRepo *storage.PlanRepo, goalRepo *storage.GoalRepo, lc *lifecycle.Manager, bus *eventbus.Bus, loggers ...*zap.Logger) *agent.ChatQueueManager {
	logger := zap.NewNop()
	if len(loggers) > 0 && loggers[0] != nil {
		logger = loggers[0].Named("chat_queue")
	}
	manager := agent.NewChatQueueManager(agent.ChatQueueManagerDeps{
		Repo: repo, RunRepo: runRepo, PlanRepo: planRepo, GoalRepo: goalRepo,
		Engine: chat.engine, Dispatcher: newChatQueueDispatcher(chat), Lifecycle: lc, Bus: bus, Logger: logger,
	})
	ConfigureChatQueue(chat, repo, manager)
	return manager
}

// SubmitChatInput 统一接收桌面普通聊天输入：先幂等落库，再按状态立即启动或排队。
func (s *ChatService) SubmitChatInput(input ChatInputSubmitInput) (*ChatInputSubmitResultDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if s.queueRepo == nil {
		return nil, errors.New("对话输入队列未配置")
	}
	ctx := op.Context
	delivery := strings.TrimSpace(input.Delivery)
	if delivery == "" {
		delivery = string(storage.ChatQueueDeliveryAuto)
	}
	if delivery != string(storage.ChatQueueDeliveryAuto) && delivery != string(storage.ChatQueueDeliverySteer) {
		return s.rejectedSubmit(ctx, input.ConversationID, "queue_invalid_input"), nil
	}
	if strings.TrimSpace(input.Content) == "" && len(input.AttachmentIDs) == 0 {
		return s.rejectedSubmit(ctx, input.ConversationID, "empty_content"), nil
	}
	conv, err := s.convRepo.Get(ctx, input.ConversationID)
	if err != nil {
		return nil, err
	}
	requestID := strings.TrimSpace(input.RequestID)
	if requestID == "" {
		requestID = uuid.NewString()
	}
	rawInput := storage.SubmitChatQueueItemInput{
		ConversationID: input.ConversationID, RequestID: requestID, Delivery: delivery,
		Content: input.Content, ModelRef: input.ModelRef, PresetID: input.PresetID, ReasoningEffort: input.ReasoningEffort,
		ApprovalMode: input.ApprovalMode, FullAccessSessionID: input.FullAccessSessionID,
		TaskID: input.TaskID, TaskAction: input.TaskAction, ExpectedTaskRevision: input.ExpectedTaskRevision,
		AttachmentIDs: append([]string(nil), input.AttachmentIDs...),
	}
	if delivery == string(storage.ChatQueueDeliverySteer) {
		rawInput.TargetRunID = input.ExpectedActiveRunID
	}
	requestDigest := storage.ChatQueueRequestInputDigest(rawInput)
	legacyExisting := false
	if existing, getErr := s.queueRepo.GetByRequestID(ctx, input.ConversationID, requestID); getErr == nil {
		if strings.HasPrefix(existing.RequestDigest, "v2:") {
			rawInput.RequestDigest = requestDigest
			sub, submitErr := s.queueRepo.Submit(ctx, rawInput)
			if submitErr != nil {
				if code := chatQueueRepoErrorCode(submitErr); code != "" {
					return s.rejectedSubmit(ctx, input.ConversationID, code), nil
				}
				return nil, submitErr
			}
			return s.queueSubmitResult(ctx, sub)
		}
		// 旧摘要只包含解析后的默认参数，继续走兼容路径，避免升级后把原请求误判为冲突。
		requestDigest = ""
		legacyExisting = true
	} else if !errors.Is(getErr, storage.ErrNotFound) {
		return nil, getErr
	}
	modelRef := strings.TrimSpace(input.ModelRef)
	if modelRef == "" {
		modelRef = conv.ModelID
	}
	presetID := input.PresetID
	if presetID == "" {
		presetID = conv.PresetID
	}
	taskAction := strings.TrimSpace(input.TaskAction)
	taskID := strings.TrimSpace(input.TaskID)
	expectedTaskRevision := input.ExpectedTaskRevision
	if taskAction != "" && taskAction != "new" && taskAction != storage.TaskContinuationActionContinue && taskAction != storage.TaskContinuationActionSupplement {
		return s.rejectedSubmit(ctx, input.ConversationID, "queue_invalid_input"), nil
	}
	if taskID != "" {
		if s.taskRepo == nil {
			return s.rejectedSubmit(ctx, input.ConversationID, "task_review_required"), nil
		}
		task, err := s.taskRepo.Get(ctx, input.ConversationID, taskID)
		if err != nil || task.Source != storage.ConversationTaskSourceChat && task.Source != storage.ConversationTaskSourceLegacy {
			return s.rejectedSubmit(ctx, input.ConversationID, "task_review_required"), nil
		}
		if expectedTaskRevision <= 0 {
			expectedTaskRevision = task.Revision
		}
		if taskAction == "" {
			taskAction = storage.TaskContinuationActionContinue
		}
	}

	if legacyExisting {
		sub, submitErr := s.queueRepo.Submit(ctx, storage.SubmitChatQueueItemInput{
			ConversationID: input.ConversationID, RequestID: requestID, Delivery: delivery,
			Content: input.Content, ModelRef: modelRef, PresetID: presetID, ReasoningEffort: input.ReasoningEffort,
			ApprovalMode: input.ApprovalMode, FullAccessSessionID: strings.TrimSpace(input.FullAccessSessionID),
			TargetRunID: func() string {
				if delivery == string(storage.ChatQueueDeliverySteer) {
					return input.ExpectedActiveRunID
				}
				return ""
			}(),
			TaskID: taskID, TaskAction: taskAction, ExpectedTaskRevision: expectedTaskRevision,
			AttachmentIDs: append([]string(nil), input.AttachmentIDs...),
		})
		if submitErr != nil {
			if code := chatQueueRepoErrorCode(submitErr); code != "" {
				return s.rejectedSubmit(ctx, input.ConversationID, code), nil
			}
			return nil, submitErr
		}
		return s.queueSubmitResult(ctx, sub)
	}

	fullAccessSessionID := strings.TrimSpace(input.FullAccessSessionID)
	if fullAccessSessionID != "" && !s.hasActiveFullAccessSession(input.ConversationID, fullAccessSessionID) {
		return s.rejectedSubmit(ctx, input.ConversationID, "full_access_session_unavailable"), nil
	}

	if delivery == string(storage.ChatQueueDeliverySteer) {
		expected := strings.TrimSpace(input.ExpectedActiveRunID)
		if expected == "" {
			return s.rejectedSubmit(ctx, input.ConversationID, "steer_target_required"), nil
		}
		activeID, busy := s.engine.ForegroundRunID(input.ConversationID)
		if !busy {
			return s.rejectedSubmit(ctx, input.ConversationID, "steer_target_required"), nil
		}
		if activeID != expected {
			return s.rejectedSubmit(ctx, input.ConversationID, "steer_target_changed"), nil
		}
	}

	sub, err := s.queueRepo.Submit(ctx, storage.SubmitChatQueueItemInput{
		ConversationID: input.ConversationID, RequestID: requestID, Delivery: delivery,
		Content: input.Content, ModelRef: modelRef, PresetID: presetID, ReasoningEffort: input.ReasoningEffort,
		ApprovalMode: input.ApprovalMode, FullAccessSessionID: fullAccessSessionID,
		TargetRunID: func() string {
			if delivery == string(storage.ChatQueueDeliverySteer) {
				return input.ExpectedActiveRunID
			}
			return ""
		}(),
		TaskID: taskID, TaskAction: taskAction, ExpectedTaskRevision: expectedTaskRevision,
		AttachmentIDs: append([]string(nil), input.AttachmentIDs...), RequestDigest: requestDigest,
	})
	if err != nil {
		if code := chatQueueRepoErrorCode(err); code != "" {
			return s.rejectedSubmit(ctx, input.ConversationID, code), nil
		}
		return nil, err
	}

	// 原请求重试只读取当前队项，不恢复暂停、不发布变更，也不触发新的派发。
	if !sub.Existing && s.queueManager != nil {
		s.queueManager.PublishSnapshotChange(ctx, input.ConversationID, sub.Item.ID, "")
	}

	result, err := s.queueSubmitResult(ctx, sub)
	if err != nil {
		return nil, err
	}

	// 普通 auto 提交同步尝试空闲快速派发；steer 交由 worker 异步执行安全取消与接续，避免 RPC 阻塞。
	if delivery == string(storage.ChatQueueDeliveryAuto) && !sub.Existing && s.queueManager != nil && !sub.Snapshot.Paused {
		wasIdle := !s.engine.IsBusy(input.ConversationID)
		tryResult, _, tryErr := s.queueManager.TryStart(ctx, input.ConversationID)
		if tryErr != nil && s.lifecycle != nil && s.lifecycle.State() != "running" {
			return result, nil
		}
		itemAfter, getErr := s.waitClaimedQueueItem(ctx, input.ConversationID, sub.Item.ID, wasIdle)
		if getErr == nil {
			if tryResult != nil && tryResult.RunID != "" {
				itemAfter = &storage.ChatQueueItem{ID: sub.Item.ID, State: storage.ChatQueueItemStarted, RunID: tryResult.RunID}
			}
			if itemAfter != nil && itemAfter.State == storage.ChatQueueItemStarted && itemAfter.RunID != "" {
				if run, runErr := s.runRepo.Get(ctx, itemAfter.RunID); runErr == nil {
					result.Disposition = "started"
					result.RunID = run.ID
					result.UserMessageID = run.UserMessageID
					result.AssistantMessageID = run.AssistantMessageID
				}
			}
			if itemAfter != nil && itemAfter.State == storage.ChatQueueItemBlocked {
				result.ErrorCode = itemAfter.ReasonCode
				result.Message = chatQueueReasonMessage(itemAfter.ReasonCode)
			}
		}
		if latest, snapErr := s.queueRepo.GetSnapshot(ctx, input.ConversationID); snapErr == nil {
			if refreshed, dtoErr := s.queueDTO(ctx, latest); dtoErr == nil {
				result.Snapshot = refreshed
				result.Revision = refreshed.Revision
			}
		}
	}
	if result.Disposition == "queued" && result.Message == "" && result.Snapshot != nil && result.Snapshot.Paused {
		result.Message = "消息已加入暂停中的队列，点击「继续队列」后开始执行。"
	}
	return result, nil
}

func (s *ChatService) queueSubmitResult(ctx context.Context, sub *storage.ChatQueueSubmitResult) (*ChatInputSubmitResultDTO, error) {
	snapDTO, err := s.queueDTO(ctx, sub.Snapshot)
	if err != nil {
		return nil, err
	}
	result := &ChatInputSubmitResultDTO{
		OK: true, Disposition: "queued", Snapshot: snapDTO, ItemID: sub.Item.ID, Revision: sub.Snapshot.Revision,
	}
	if sub.Existing && sub.Item.State == storage.ChatQueueItemStarted && sub.Item.RunID != "" && s.runRepo != nil {
		if run, runErr := s.runRepo.Get(ctx, sub.Item.RunID); runErr == nil {
			result.Disposition = "started"
			result.RunID = run.ID
			result.UserMessageID = run.UserMessageID
			result.AssistantMessageID = run.AssistantMessageID
		}
	}
	return result, nil
}

// waitClaimedQueueItem 在空闲首条消息等待 worker 认领并提交准备事务；忙碌队列立即返回，避免拉长提交延迟。
func (s *ChatService) waitClaimedQueueItem(ctx context.Context, conversationID, itemID string, waitForClaim bool) (*storage.ChatQueueItem, error) {
	status, err := s.queueRepo.GetQueueStatus(ctx, conversationID, itemID)
	if err != nil {
		return nil, err
	}
	item := &storage.ChatQueueItem{ID: itemID, State: status.ItemState, LeaseToken: status.LeaseToken, RunID: status.RunID, ReasonCode: status.ReasonCode}
	deadline := time.Now().Add(2 * time.Second)
	delay := 10 * time.Millisecond
	for time.Now().Before(deadline) {
		switch item.State {
		case storage.ChatQueueItemStarted, storage.ChatQueueItemBlocked, storage.ChatQueueItemCancelled:
			return item, nil
		case storage.ChatQueueItemQueued:
			if status.Paused || !waitForClaim {
				return item, nil
			}
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return item, ctx.Err()
		case <-timer.C:
		}
		status, err = s.queueRepo.GetQueueStatus(ctx, conversationID, itemID)
		if err != nil {
			return item, err
		}
		item.State, item.LeaseToken, item.RunID, item.ReasonCode = status.ItemState, status.LeaseToken, status.RunID, status.ReasonCode
		if delay < 100*time.Millisecond {
			delay *= 2
		}
	}
	return item, nil
}

func (s *ChatService) rejectedSubmit(ctx context.Context, conversationID, code string) *ChatInputSubmitResultDTO {
	out := &ChatInputSubmitResultDTO{OK: false, Disposition: "rejected", ErrorCode: code, Message: chatQueueReasonMessage(code)}
	if s.queueRepo != nil && code != "empty_content" {
		if snap, err := s.queueRepo.GetSnapshot(ctx, conversationID); err == nil {
			if dto, dtoErr := s.queueDTO(ctx, snap); dtoErr == nil {
				out.Snapshot = dto
				out.Revision = dto.Revision
			}
		}
	}
	return out
}

// GetChatQueue 查询指定会话的队列快照与当前活跃前台 Run。
func (s *ChatService) GetChatQueue(conversationID string) (*ChatQueueDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if s.queueRepo == nil {
		return nil, errors.New("对话输入队列未配置")
	}
	snap, err := s.queueRepo.GetSnapshot(op.Context, conversationID)
	if err != nil {
		return nil, err
	}
	return s.queueDTO(op.Context, snap)
}

// GetChatQueueItem 按需读取单条队项完整正文与附件列表。
func (s *ChatService) GetChatQueueItem(conversationID, itemID string) (*ChatQueueItemDetailDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	detail, err := s.queueRepo.GetItemDetail(op.Context, conversationID, itemID)
	if err != nil {
		return nil, err
	}
	attachments := make([]ChatQueueAttachmentDTO, 0, len(detail.Attachments))
	for _, a := range detail.Attachments {
		attachments = append(attachments, ChatQueueAttachmentDTO{ID: a.ID, Name: a.Name, MediaType: a.MediaType, Size: a.Size, Source: a.Source})
	}
	return &ChatQueueItemDetailDTO{Item: toChatQueueItemDTO(detail.Item), Content: detail.Content, Attachments: attachments, QueueRevision: detail.QueueRevision}, nil
}

// UpdateChatQueueItem 编辑未启动队项。
func (s *ChatService) UpdateChatQueueItem(input UpdateChatQueueItemInput) (*ChatQueueMutationResultDTO, error) {
	return s.mutateChatQueue(input.ConversationID, func(ctx context.Context) (*storage.ChatQueueSnapshot, error) {
		return s.queueRepo.UpdateItem(ctx, storage.UpdateChatQueueItemInput{
			ConversationID: input.ConversationID, ItemID: input.ItemID, ExpectedQueueRevision: input.ExpectedQueueRevision,
			ExpectedItemRevision: input.ExpectedItemRevision, Content: input.Content, AttachmentIDs: input.AttachmentIDs,
			ModelRef: input.ModelRef, PresetID: input.PresetID, ReasoningEffort: input.ReasoningEffort,
			ReasoningEffortSet: input.ReasoningEffortSet, ApprovalMode: input.ApprovalMode, ApprovalModeSet: input.ApprovalModeSet,
		})
	})
}

// MoveChatQueueItem 移动未启动队项。
func (s *ChatService) MoveChatQueueItem(input MoveChatQueueItemInput) (*ChatQueueMutationResultDTO, error) {
	return s.mutateChatQueue(input.ConversationID, func(ctx context.Context) (*storage.ChatQueueSnapshot, error) {
		return s.queueRepo.MoveItem(ctx, storage.MoveChatQueueItemInput{
			ConversationID: input.ConversationID, ItemID: input.ItemID, ExpectedQueueRevision: input.ExpectedQueueRevision,
			ExpectedItemRevision: input.ExpectedItemRevision, Direction: input.Direction,
		})
	})
}

// DeleteChatQueueItem 删除未启动队项并释放独占新附件。
func (s *ChatService) DeleteChatQueueItem(input DeleteChatQueueItemInput) (*ChatQueueMutationResultDTO, error) {
	return s.mutateChatQueue(input.ConversationID, func(ctx context.Context) (*storage.ChatQueueSnapshot, error) {
		return s.queueRepo.DeleteItem(ctx, storage.DeleteChatQueueItemInput{
			ConversationID: input.ConversationID, ItemID: input.ItemID, ExpectedQueueRevision: input.ExpectedQueueRevision,
			ExpectedItemRevision: input.ExpectedItemRevision,
		})
	})
}

// ClearChatQueue 清空可编辑等待项；必须显式 confirm。
func (s *ChatService) ClearChatQueue(input ClearChatQueueInput) (*ChatQueueMutationResultDTO, error) {
	if !input.Confirm {
		return s.queueMutationError(context.Background(), input.ConversationID, "queue_confirm_required", nil)
	}
	return s.mutateChatQueue(input.ConversationID, func(ctx context.Context) (*storage.ChatQueueSnapshot, error) {
		return s.queueRepo.Clear(ctx, storage.ClearChatQueueInput{ConversationID: input.ConversationID, ExpectedQueueRevision: input.ExpectedQueueRevision})
	})
}

// SetChatQueuePaused 暂停或恢复队列自动派发。
func (s *ChatService) SetChatQueuePaused(input SetChatQueuePausedInput) (*ChatQueueMutationResultDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if s.queueManager != nil {
		snap, err := s.queueManager.SetPaused(op.Context, storage.SetChatQueuePausedInput{
			ConversationID: input.ConversationID, ExpectedQueueRevision: input.ExpectedQueueRevision, Paused: input.Paused,
		})
		if err != nil {
			return s.queueMutationError(op.Context, input.ConversationID, chatQueueRepoErrorCode(err), err)
		}
		dto, err := s.queueDTO(op.Context, snap)
		if err != nil {
			return nil, err
		}
		return &ChatQueueMutationResultDTO{OK: true, Snapshot: dto}, nil
	}
	return s.mutateChatQueue(input.ConversationID, func(ctx context.Context) (*storage.ChatQueueSnapshot, error) {
		return s.queueRepo.SetPaused(ctx, storage.SetChatQueuePausedInput{ConversationID: input.ConversationID, ExpectedQueueRevision: input.ExpectedQueueRevision, Paused: input.Paused})
	})
}

// StopChatQueueCurrent 实现用户主动停止：先暂停非空队列，再精确取消目标 Run。
func (s *ChatService) StopChatQueueCurrent(input StopChatQueueCurrentInput) (*ChatQueueMutationResultDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if s.queueManager == nil {
		if err := s.CancelRun(input.ExpectedActiveRunID); err != nil {
			return nil, err
		}
		return s.GetChatQueueMutationSnapshot(op.Context, input.ConversationID)
	}
	snap, conflictCode, err := s.queueManager.PauseAndCancelCurrent(op.Context, input.ConversationID, input.ExpectedActiveRunID)
	if err != nil {
		return s.queueMutationError(op.Context, input.ConversationID, chatQueueRepoErrorCode(err), err)
	}
	dto, err := s.queueDTO(op.Context, snap)
	if err != nil {
		return nil, err
	}
	if conflictCode != "" {
		return &ChatQueueMutationResultDTO{OK: false, ErrorCode: conflictCode, Message: chatQueueReasonMessage(conflictCode), Snapshot: dto}, nil
	}
	return &ChatQueueMutationResultDTO{OK: true, Snapshot: dto}, nil
}

// GetChatQueueMutationSnapshot 读取当前队列 DTO，供兼容路径复用。
func (s *ChatService) GetChatQueueMutationSnapshot(ctx context.Context, conversationID string) (*ChatQueueMutationResultDTO, error) {
	snap, err := s.queueRepo.GetSnapshot(ctx, conversationID)
	if err != nil {
		return nil, err
	}
	dto, err := s.queueDTO(ctx, snap)
	if err != nil {
		return nil, err
	}
	return &ChatQueueMutationResultDTO{OK: true, Snapshot: dto}, nil
}

func (s *ChatService) mutateChatQueue(conversationID string, fn func(context.Context) (*storage.ChatQueueSnapshot, error)) (*ChatQueueMutationResultDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if s.queueRepo == nil {
		return nil, errors.New("对话输入队列未配置")
	}
	snap, err := fn(op.Context)
	if err != nil {
		return s.queueMutationError(op.Context, conversationID, chatQueueRepoErrorCode(err), err)
	}
	if s.queueManager != nil {
		s.queueManager.PublishSnapshotChange(op.Context, conversationID, "", "")
	}
	dto, err := s.queueDTO(op.Context, snap)
	if err != nil {
		return nil, err
	}
	return &ChatQueueMutationResultDTO{OK: true, Snapshot: dto}, nil
}

func (s *ChatService) queueMutationError(ctx context.Context, conversationID, code string, cause error) (*ChatQueueMutationResultDTO, error) {
	if code == "" {
		return nil, cause
	}
	out := &ChatQueueMutationResultDTO{OK: false, ErrorCode: code, Message: chatQueueReasonMessage(code)}
	if s.queueRepo != nil {
		if snap, err := s.queueRepo.GetSnapshot(ctx, conversationID); err == nil {
			if dto, dtoErr := s.queueDTO(ctx, snap); dtoErr == nil {
				out.Snapshot = dto
			}
		}
	}
	return out, nil
}

func (s *ChatService) queueDTO(ctx context.Context, snap *storage.ChatQueueSnapshot) (*ChatQueueDTO, error) {
	items := make([]ChatQueueItemDTO, 0, len(snap.Items))
	for _, item := range snap.Items {
		dto := toChatQueueItemDTO(item)
		dto.AllowedActions = chatQueuePositionActions(snap.Items, item)
		items = append(items, dto)
	}
	dto := &ChatQueueDTO{
		ConversationID: snap.ConversationID, Revision: snap.Revision, Paused: snap.Paused, PauseReason: snap.PauseReason,
		ActiveItemID: snap.ActiveItemID, Items: items, CanSubmit: len(snap.Items) < storage.MaxChatQueuePendingItems,
		CanQueueAttachments: true,
	}
	if s.engine != nil {
		if activeRunID, ok := s.engine.ForegroundRunID(snap.ConversationID); ok {
			dto.ActiveRunID = activeRunID
			dto.CanSteer = true
			if s.runRepo != nil {
				if run, err := s.runRepo.Get(ctx, activeRunID); err == nil {
					dto.ActiveMessageID = run.AssistantMessageID
				}
			}
		}
	}
	return dto, nil
}

func toChatQueueItemDTO(item storage.ChatQueueItem) ChatQueueItemDTO {
	attachmentCount := item.AttachmentCount
	if len(item.Attachments) > attachmentCount {
		attachmentCount = len(item.Attachments)
	}
	allowed := agent.ChatQueueAllowedActions(item.State)
	return ChatQueueItemDTO{
		ID: item.ID, Delivery: string(item.Delivery), State: string(item.State), Position: item.Position,
		Revision: item.Revision, ContentPreview: agent.ChatQueuePreview(item.Content), AttachmentCount: attachmentCount,
		ModelRef: item.ModelRef, PresetID: item.PresetID, ReasoningEffort: item.ReasoningEffort, ApprovalMode: item.ApprovalMode,
		TaskID: item.TaskID, TaskAction: item.TaskAction,
		TargetRunID: item.TargetRunID, RunID: item.RunID, ReasonCode: item.ReasonCode,
		AllowedActions: allowed, CreatedAt: item.CreatedAt.UnixMilli(),
	}
}

// chatQueuePositionActions 按与 MoveItem 相同的 delivery 分组口径裁剪移动按钮，
// 避免只有一条消息或已在本组首尾时仍展示点了不改变顺序的上移/下移/置顶。
func chatQueuePositionActions(items []storage.ChatQueueItem, target storage.ChatQueueItem) []string {
	base := agent.ChatQueueAllowedActions(target.State)
	if len(base) == 0 {
		return base
	}
	groupSize, groupIndex := 0, -1
	for _, item := range items {
		if item.Delivery != target.Delivery {
			continue
		}
		switch item.State {
		case storage.ChatQueueItemQueued, storage.ChatQueueItemInterrupting, storage.ChatQueueItemStarting, storage.ChatQueueItemBlocked:
			if item.ID == target.ID {
				groupIndex = groupSize
			}
			groupSize++
		}
	}
	out := make([]string, 0, len(base))
	for _, action := range base {
		switch action {
		case "up", "top":
			if groupIndex > 0 {
				out = append(out, action)
			}
		case "down":
			if groupIndex >= 0 && groupIndex+1 < groupSize {
				out = append(out, action)
			}
		default:
			out = append(out, action)
		}
	}
	return out
}

func chatQueueRepoErrorCode(err error) string {
	switch {
	case errors.Is(err, storage.ErrQueueFull):
		return "queue_full"
	case errors.Is(err, storage.ErrQueueRevision), errors.Is(err, storage.ErrTaskConflict):
		return "queue_revision_conflict"
	case errors.Is(err, storage.ErrQueueRequestConflict):
		return "request_conflict"
	case errors.Is(err, storage.ErrQueueItemLocked):
		return "queue_item_locked"
	case errors.Is(err, storage.ErrQueueState):
		return "queue_item_locked"
	case errors.Is(err, storage.ErrQueueAttachment):
		return "attachment_unavailable"
	case errors.Is(err, storage.ErrQueueInvalid):
		return "queue_invalid_input"
	case errors.Is(err, storage.ErrNotFound):
		return "queue_item_not_found"
	default:
		return ""
	}
}

func chatQueueReasonMessage(code string) string {
	switch code {
	case "queue_full":
		return "当前对话待执行消息已达上限，请先处理部分消息。"
	case "queue_revision_conflict":
		return "队列已更新，请刷新后重试。"
	case "request_conflict":
		return "同一请求标识已用于不同内容，请重新提交。"
	case "steer_target_required":
		return "当前没有可插话的运行，请使用普通发送。"
	case "steer_target_changed":
		return "当前运行已变化，未停止新的运行，请刷新后再选择。"
	case "queue_item_locked":
		return "该消息正在启动或停止，暂时不能修改。"
	case "queue_item_not_found":
		return "该队列消息已不存在或已启动。"
	case "queue_paused":
		return "队列已暂停，请先继续队列。"
	case "queue_confirm_required":
		return "请确认后再清空待执行消息。"
	case "queue_invalid_input", "empty_content":
		return "请输入消息内容后再发送。"
	case "special_mode_active":
		return "当前计划或目标尚未结束，消息会在可执行时继续。"
	case "full_access_session_unavailable":
		return "完全访问会话授权已失效，请重新确认或改用普通审批。"
	case "task_review_required":
		return "当前任务有操作需要核对，请先处理。"
	case "task_state_conflict":
		return "任务状态已变化，请核对后再继续队列。"
	case "workspace_changed":
		return "工作区已变化，请重新核对后再继续。"
	case "attachment_unavailable":
		return "附件已失效或已被其他队列消息占用，请重新添加。"
	case "model_route_changed":
		return "模型配置已变化，请重新选择。"
	case "steer_cancel_failed":
		return "停止当前运行失败，队列已暂停，请重试。"
	case "run_failed":
		return "上一条消息执行失败，队列已暂停。"
	default:
		return "消息启动失败，队列已暂停，请查看详情后重试。"
	}
}
