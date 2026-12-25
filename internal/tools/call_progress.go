package tools

import (
	"context"
	"errors"
	"time"

	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/compose"
)

// ErrConversationProgress 仅保留为历史兼容哨兵；按 §5.8 展示进度失败一律降级，绝不携带“停止本轮”语义。
var ErrConversationProgress = errors.New("对话执行进度展示保存已降级")

// ErrProgressDisplay denotes a delayed display update failure after the business result is already known.
var ErrProgressDisplay = errors.New("对话进度展示更新已降级")

// ErrProgressCallUnavailable denotes a model request that cannot be associated with a committed batch.
var ErrProgressCallUnavailable = errors.New("工具调用没有可核实的批次归属，未执行")

// ProgressCallIdentity is created by the engine before ADK dispatches the call.
type ProgressCallIdentity struct{ BatchID, CallID string }

type ProgressObserver interface {
	BindCall(upstreamID, toolName string) (ProgressCallIdentity, error)
	UpdateCall(storage.ProgressCallUpdate) error
}

type progressCallKey struct{}
type nestedProgressKey struct{}

type toolCallProgress struct {
	observer    ProgressObserver
	identity    ProgressCallIdentity
	start       time.Time
	reason      string
	operationID string
	receipt     storage.TaskOperationStatus
	notStarted  bool
}

// WithoutToolCallProgress prevents an inner PTC tool from borrowing its parent model call's display identity.
func WithoutToolCallProgress(ctx context.Context) context.Context {
	return context.WithValue(ctx, nestedProgressKey{}, true)
}

func attachToolCallProgress(ctx context.Context, rc *RunContext, entry Entry) (context.Context, *toolCallProgress, error) {
	if rc.Progress == nil || ctx.Value(nestedProgressKey{}) == true {
		return ctx, nil, nil
	}
	identity, err := rc.Progress.BindCall(compose.GetToolCallID(ctx), entry.Name)
	if err != nil {
		return ctx, nil, err
	}
	call := &toolCallProgress{observer: rc.Progress, identity: identity}
	return context.WithValue(ctx, progressCallKey{}, call), call, nil
}

func progressCallFrom(ctx context.Context) *toolCallProgress {
	if ctx.Value(nestedProgressKey{}) == true {
		return nil
	}
	call, _ := ctx.Value(progressCallKey{}).(*toolCallProgress)
	return call
}

// ProgressCallIdentityFromContext exposes the parent display slot to task tools.
func ProgressCallIdentityFromContext(ctx context.Context) (ProgressCallIdentity, bool) {
	call := progressCallFrom(ctx)
	if call == nil {
		return ProgressCallIdentity{}, false
	}
	return call.identity, true
}

func (p *toolCallProgress) update(state, reason string, duration *int64) error {
	if p == nil || p.observer == nil {
		return nil
	}
	// 工具过程展示（running/waiting/终态回执）只影响界面呈现；写失败由上层进度对象自行降级记日志，
	// 绝不向工具守卫冒泡错误而阻断或杀掉工具执行（§5.8）。
	_ = p.observer.UpdateCall(storage.ProgressCallUpdate{
		BatchID: p.identity.BatchID, CallID: p.identity.CallID, State: state, Reason: reason,
		OperationID: p.operationID, DurationMS: duration,
	})
	return nil
}

func (p *toolCallProgress) block(reason string) {
	if p != nil {
		p.reason = reason
	}
}

func (p *toolCallProgress) started() error {
	if p == nil {
		return nil
	}
	// 先记录本地起点时间，保证后续回执与耗时统计不受展示写失败影响。
	p.start = time.Now()
	return p.update(storage.ProgressCallRunning, "", nil)
}

func (p *toolCallProgress) recordReceipt(status storage.TaskOperationStatus, operationID string) {
	if p != nil && !p.start.IsZero() {
		p.receipt, p.operationID = status, operationID
	}
}

func (p *toolCallProgress) recordNotStarted(notStarted bool) {
	if p != nil {
		p.notStarted = notStarted
	}
}

func (p *toolCallProgress) finish(ctx context.Context, effect ToolEffectMode, resultErr error) error {
	if p == nil {
		return nil
	}
	if p.start.IsZero() {
		reason := p.reason
		if reason == "" {
			switch {
			case ctx.Err() != nil:
				reason = "cancelled_before_start"
			case errors.Is(resultErr, ErrToolNotStarted):
				reason = storage.ProgressReasonNotStarted
			case errors.Is(resultErr, ErrConversationProgress), errors.Is(resultErr, ErrOperationEvidence):
				reason = storage.ProgressReasonRunFailed
			default:
				reason = "blocked"
			}
		}
		return p.update(storage.ProgressCallNotExecuted, reason, nil)
	}
	state, reason := storage.ProgressCallUnknown, "unknown"
	switch p.receipt {
	case storage.TaskOperationSucceeded:
		state, reason = storage.ProgressCallSucceeded, ""
	case storage.TaskOperationFailed:
		if p.notStarted {
			return p.update(storage.ProgressCallNotExecuted, "not_started", nil)
		}
		state, reason = storage.ProgressCallFailed, "failed"
	case storage.TaskOperationStatus("rejected"):
		return p.update(storage.ProgressCallNotExecuted, "rejected", nil)
	case "":
		if effect == EffectNone && !errors.Is(resultErr, ErrOperationOutcome) {
			switch {
			case resultErr == nil:
				state, reason = storage.ProgressCallSucceeded, ""
			case errors.Is(resultErr, ErrToolRejected):
				state, reason = storage.ProgressCallNotExecuted, "rejected"
			case errors.Is(resultErr, ErrToolNotStarted), errors.Is(resultErr, ErrToolInput):
				state, reason = storage.ProgressCallNotExecuted, storage.ProgressReasonNotStarted
			case errors.Is(resultErr, context.Canceled), errors.Is(resultErr, context.DeadlineExceeded):
				state, reason = storage.ProgressCallStopped, "interrupted"
			default:
				state, reason = storage.ProgressCallFailed, "failed"
			}
		}
	}
	duration := time.Since(p.start).Milliseconds()
	return p.update(state, reason, &duration)
}
