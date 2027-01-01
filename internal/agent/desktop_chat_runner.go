package agent

import (
	"context"
	"errors"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

// runOrigin 标识执行入口是否经过桌面受信装配。零值不代表桌面来源。
type runOrigin uint8

const (
	originNonDesktop runOrigin = iota
	originDesktop
)

// DesktopChatRunner 是桌面聊天服务专用入口；通用 Engine 入口不能复制其来源标记。
type DesktopChatRunner struct {
	engine *Engine
}

// NewDesktopChatRunner 将受信桌面入口绑定到指定 Engine 实例。
func NewDesktopChatRunner(engine *Engine) *DesktopChatRunner {
	return &DesktopChatRunner{engine: engine}
}

// Run 执行一次桌面用户指令，并在同一 Run 内装配任务分段推进能力。
func (r *DesktopChatRunner) Run(ctx context.Context, conversationID, content, modelRef, presetID string, options RunOptions) (*storage.Message, *storage.Message, <-chan RunResult, error) {
	if r == nil || r.engine == nil {
		return nil, nil, nil, errors.New("desktop chat runner is not configured")
	}
	options.origin = originDesktop
	options.segmentController = r.engine.newDesktopSegmentController()
	return r.engine.RunWithOptions(ctx, conversationID, content, modelRef, presetID, options)
}

// RunReserved 采用已持有的前台预留执行桌面普通聊天，并显式返回是否命中了已有 Run。
func (r *DesktopChatRunner) RunReserved(ctx context.Context, reservation *ForegroundReservation, queueClaim *storage.ChatQueueRunClaim, conversationID, content, modelRef, presetID string, options RunOptions) (*storage.Message, *storage.Message, <-chan RunResult, bool, error) {
	if r == nil || r.engine == nil || reservation == nil {
		return nil, nil, nil, false, errors.New("desktop chat runner reservation is not configured")
	}
	replayed := false
	options.chatQueueClaim = queueClaim
	options.replayed = &replayed
	options.origin = originDesktop
	options.segmentController = r.engine.newDesktopSegmentController()
	options.foregroundReservation = reservation
	user, assistant, done, err := r.engine.run(ctx, conversationID, content, modelRef, presetID, nil, options, false)
	return user, assistant, done, replayed, err
}

// RunFullAccessReserved 在已持有的前台预留与可选队列认领下执行会话完全访问 Run。
func (r *DesktopChatRunner) RunFullAccessReserved(ctx context.Context, reservation *ForegroundReservation, queueClaim *storage.ChatQueueRunClaim,
	content string, attachmentIDs []string, scope *FullAccessScope, authorization storage.FullAccessAuthorization,
	finalizeAttachments func([]storage.RunAttachmentRefInput) (string, error),
	validateScope func(context.Context) error, onScopeChanged func(), continuation *RunTaskContinuation,
) (*storage.Message, *storage.Message, <-chan RunResult, *tools.FullAccessGrant, bool, error) {
	if r == nil || r.engine == nil {
		return nil, nil, nil, nil, false, errors.New("desktop chat runner is not configured")
	}
	return r.engine.runFullAccessWithControl(ctx, reservation, queueClaim, content, attachmentIDs, scope, authorization, finalizeAttachments, validateScope, onScopeChanged, continuation)
}

// RunFullAccess 执行已由桌面服务确认的会话授权 Run；通用 Engine 不暴露该入口。
func (r *DesktopChatRunner) RunFullAccess(ctx context.Context, content string, attachmentIDs []string, scope *FullAccessScope, authorization storage.FullAccessAuthorization,
	finalizeAttachments func([]storage.RunAttachmentRefInput) (string, error),
	validateScope func(context.Context) error, onScopeChanged func(), continuations ...*RunTaskContinuation,
) (*storage.Message, *storage.Message, <-chan RunResult, *tools.FullAccessGrant, bool, error) {
	if r == nil || r.engine == nil {
		return nil, nil, nil, nil, false, errors.New("desktop chat runner is not configured")
	}
	return r.engine.runFullAccess(ctx, content, attachmentIDs, scope, authorization, finalizeAttachments, validateScope, onScopeChanged, continuations...)
}

// newDesktopSegmentController 只推进同一桌面 Run 中仍有可执行待办且产生真实进展的任务。
func (e *Engine) newDesktopSegmentController() *runSegmentController {
	progress := &taskSegmentProgressTracker{}
	return &runSegmentController{
		MaxSegments:          1000,
		RetryFirstGeneration: true,
		ShouldContinue: func(ctx context.Context, input segmentDecisionInput) (bool, error) {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			if input.After == nil || input.After.Task == nil {
				return false, nil
			}
			task := input.After.Task
			if task.Source != storage.ConversationTaskSourceChat && task.Source != storage.ConversationTaskSourceLegacy {
				return false, nil
			}
			if task.State != storage.ConversationTaskRunning || task.ActiveRunID != input.RunID || task.LatestRunID != input.RunID {
				return false, nil
			}
			if e.workTasks != nil {
				review, err := e.workTasks.ReviewOperationsForRun(ctx, input.ConversationID, input.RunID)
				if err != nil {
					return false, err
				}
				if review.DispatchBlocked || review.CircuitBreaker != "" {
					return false, nil
				}
			}
			remaining := false
			for _, item := range input.After.Items {
				if item.NeedsReview {
					return false, nil
				}
				if item.Status == storage.WorkItemPending || item.Status == storage.WorkItemInProgress {
					remaining = true
				}
			}
			if !remaining {
				return false, nil
			}
			return progress.advanced(captureTaskSegmentFacts(input.Before), captureTaskSegmentFacts(input.After)), nil
		},
	}
}
