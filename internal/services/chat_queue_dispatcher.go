package services

import (
	"context"
	"errors"

	"walle-agent/internal/agent"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

// chatQueueDispatcher 复用桌面 Runner、任务续作和完全访问会话授权，实现 agent 定义的窄接口。
type chatQueueDispatcher struct {
	chat *ChatService
}

func newChatQueueDispatcher(chat *ChatService) *chatQueueDispatcher {
	return &chatQueueDispatcher{chat: chat}
}

func (d *chatQueueDispatcher) Dispatch(ctx context.Context, reservation *agent.ForegroundReservation, claim storage.ChatQueueClaim) (*storage.ChatQueueDispatchResult, error) {
	s := d.chat
	if s == nil || s.engine == nil || s.desktopRunner == nil || s.queueRepo == nil {
		return nil, &agent.ChatQueueRejectError{ReasonCode: "run_prepare_failed", Err: errors.New("desktop runner is not configured")}
	}
	fresh, err := s.queueRepo.GetItem(ctx, claim.ConversationID, claim.ItemID)
	if err != nil {
		return nil, err
	}
	item := *fresh
	if item.LeaseToken != claim.LeaseToken || item.State != storage.ChatQueueItemStarting {
		return nil, &agent.ChatQueueRetryError{ReasonCode: "queue_item_locked", Err: storage.ErrQueueState}
	}
	queueClaim := &storage.ChatQueueRunClaim{ConversationID: item.ConversationID, ItemID: claim.ItemID, LeaseToken: claim.LeaseToken}

	if err := s.requireNoActivePlan(ctx, item.ConversationID); err != nil {
		return nil, &agent.ChatQueueRetryError{ReasonCode: "special_mode_active", Err: err}
	}

	continuation, err := d.continuationFor(ctx, item)
	if err != nil {
		return nil, err
	}
	queueClaimPtr := queueClaim

	if item.FullAccessSessionID != "" {
		if !s.hasActiveFullAccessSession(item.ConversationID, item.FullAccessSessionID) {
			return nil, &agent.ChatQueueRejectError{ReasonCode: "full_access_session_unavailable"}
		}
		faInput := FullAccessSessionInput{
			ConversationID: item.ConversationID, SessionID: item.FullAccessSessionID, RequestID: item.RequestID,
			Content: item.Content, ModelRef: item.ModelRef, PresetID: item.PresetID, ReasoningEffort: item.ReasoningEffort,
			AttachmentIDs: append([]string(nil), item.AttachmentIDs()...),
		}
		if continuation != nil {
			faInput.TaskID = continuation.TaskID
			faInput.LegacyRunID = continuation.LegacyRunID
			faInput.Action = continuation.Action
			faInput.ExpectedRevision = continuation.ExpectedRevision
		}
		result, err := s.sendWithFullAccessSessionInternal(faInput, reservation, queueClaimPtr)
		if err != nil {
			return nil, mapChatQueueDispatchError(item, err)
		}
		return &storage.ChatQueueDispatchResult{RunID: result.RunID, UserMessageID: result.UserMessageID, AssistantMessageID: result.AssistantMessageID}, nil
	}

	// 普通审批档位在真正启动时生效，不在入队阶段撤销当前会话授权。
	if item.ApprovalMode != "" && s.fullAccess != nil {
		if err := s.fullAccess.stopMatching(nil, func(run FullAccessRunDTO) bool { return run.ConversationID == item.ConversationID }, "permission_mode_changed"); err != nil {
			return nil, mapChatQueueDispatchError(item, err)
		}
	}
	user, assistant, _, err := s.desktopRunner.RunReserved(ctx, reservation, queueClaimPtr, item.ConversationID, item.Content, item.ModelRef, item.PresetID, agent.RunOptions{
		ReasoningEffort: item.ReasoningEffort, ApprovalMode: tools.PermissionMode(item.ApprovalMode),
		AllowTitleSummary: true, TaskContinuation: continuation, AttachmentIDs: item.AttachmentIDs(),
	})
	if err != nil {
		return nil, mapChatQueueDispatchError(item, err)
	}
	s.publishTaskForRun(item.ConversationID, assistant.RunID)
	return &storage.ChatQueueDispatchResult{RunID: assistant.RunID, UserMessageID: user.ID, AssistantMessageID: assistant.ID}, nil
}

// continuationFor 决定普通排队、显式任务关联与插话的续作对象；任务状态与操作政策由准备事务最终裁定。
func (d *chatQueueDispatcher) continuationFor(ctx context.Context, item storage.ChatQueueItem) (*agent.RunTaskContinuation, error) {
	s := d.chat
	if item.TaskAction == "new" {
		return nil, nil
	}
	if item.TaskID != "" {
		if s.taskRepo == nil {
			return nil, &agent.ChatQueueRejectError{ReasonCode: "task_review_required"}
		}
		task, err := s.taskRepo.Get(ctx, item.ConversationID, item.TaskID)
		if err != nil || task.Source != storage.ConversationTaskSourceChat && task.Source != storage.ConversationTaskSourceLegacy {
			return nil, &agent.ChatQueueRejectError{ReasonCode: "task_review_required", Err: err}
		}
		if item.TaskAction == string(storage.TaskContinuationActionContinue) || item.TaskAction == string(storage.TaskContinuationActionSupplement) || item.TaskAction == "" {
			return &agent.RunTaskContinuation{
				TaskID: task.ID, RequestID: item.RequestID, ExpectedRevision: task.Revision,
				Action: taskActionOrDefault(item.TaskAction),
			}, nil
		}
		return nil, nil
	}
	if item.Delivery != storage.ChatQueueDeliverySteer {
		return nil, nil
	}
	// 插话默认补充原目标任务；同批次后续插话可能在前序插话 Run 结束后找不到 targetRunID 的最新关联，需查批次最近 Run。
	candidates := []string{item.TargetRunID}
	if lastRunID, err := s.queueRepo.LastBatchRunID(ctx, item.ConversationID, item.SteerBatchID); err == nil && lastRunID != "" {
		candidates = append(candidates, lastRunID)
	}
	for _, runID := range candidates {
		if runID == "" || s.taskRepo == nil {
			continue
		}
		task, err := s.taskRepo.GetByRun(ctx, item.ConversationID, runID)
		if err != nil {
			continue
		}
		if task.Source != storage.ConversationTaskSourceChat && task.Source != storage.ConversationTaskSourceLegacy {
			return nil, &agent.ChatQueueRejectError{ReasonCode: "task_review_required"}
		}
		if task.State == storage.ConversationTaskCompleted || task.State == storage.ConversationTaskEnded {
			// 上一插话已按领域规则自然结束当前任务：后续插话共享会话历史按新 Run 继续，而非永久阻塞。
			return nil, nil
		}
		return &agent.RunTaskContinuation{
			TaskID: task.ID, RequestID: item.RequestID, ExpectedRevision: task.Revision,
			Action: storage.TaskContinuationActionSupplement,
		}, nil
	}
	// 纯问答或无可续任务：以普通新 Run 接续，历史消息仍完整携带。
	return nil, nil
}

func taskActionOrDefault(action string) string {
	if action == "" {
		return storage.TaskContinuationActionContinue
	}
	return action
}

func mapChatQueueDispatchError(item storage.ChatQueueItem, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, agent.ErrConversationBusy) {
		return &agent.ChatQueueRetryError{ReasonCode: "busy", Err: err}
	}
	if item.FullAccessSessionID != "" && (errors.Is(err, errFullAccessSession) || errors.Is(err, errFullAccessUnavailable) || errors.Is(err, tools.ErrFullAccessScopeChanged)) {
		return &agent.ChatQueueRejectError{ReasonCode: "full_access_session_unavailable", Err: err}
	}
	if errors.Is(err, storage.ErrTaskNeedsReview) {
		return &agent.ChatQueueRejectError{ReasonCode: "task_review_required", Err: err}
	}
	if errors.Is(err, storage.ErrTaskConflict) {
		return &agent.ChatQueueRejectError{ReasonCode: "task_state_conflict", Err: err}
	}
	if item.FullAccessSessionID != "" {
		// 完全访问模型/预设/范围漂移必须阻塞，不得静默降级成普通审批执行。
		return &agent.ChatQueueRejectError{ReasonCode: "full_access_session_unavailable", Err: err}
	}
	return &agent.ChatQueueRejectError{ReasonCode: "run_prepare_failed", Err: err}
}

func (d *chatQueueDispatcher) CancelTarget(ctx context.Context, conversationID, runID string) error {
	s := d.chat
	if s == nil || s.engine == nil || runID == "" {
		return nil
	}
	if s.runRepo != nil {
		run, err := s.runRepo.Get(ctx, runID)
		if err == nil {
			if run.ConversationID != conversationID {
				return nil
			}
			if run.Source != "" && run.Source != storage.RunSourceChat || run.PlanID != "" || run.GoalID != "" {
				// 队列内部让位不得取消 Plan/Goal 专属运行；用户主动停止走公开 CancelRun。
				return nil
			}
		}
	}
	var stopErr error
	if access := s.fullAccess; access != nil {
		stopErr = access.stop(runID, "revoked", "cancelled")
	}
	// 无论授权回执写入是否成功，都必须向下传递 Run 取消信号。
	s.engine.Cancel(runID)
	return stopErr
}
