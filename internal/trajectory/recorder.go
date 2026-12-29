package trajectory

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"

	"go.uber.org/zap"
)

// RetentionDays 是本地诊断轨迹的默认保留期；业务记录不受影响。
const RetentionDays = 90

// Recorder 订阅事件总线并记录运行轨迹。
type Recorder struct {
	logger   *zap.Logger
	trajRepo *storage.TrajectoryRepo

	mu       sync.Mutex
	unsub    func()
	done     chan struct{}
	stopOnce sync.Once
}

// NewRecorder 创建默认启用的本地诊断记录器。
func NewRecorder(trajRepo *storage.TrajectoryRepo, logger *zap.Logger) *Recorder {
	return &Recorder{logger: logger, trajRepo: trajRepo}
}

// Start 订阅 chat:event 并保存诊断轨迹。
func (r *Recorder) Start(bus *eventbus.Bus) func() {
	ch, unsub := bus.Subscribe("chat:event")
	done := make(chan struct{})
	r.mu.Lock()
	r.unsub = unsub
	r.done = done
	r.mu.Unlock()
	go func() {
		defer close(done)
		for payload := range ch {
			ev, ok := payload.(events.StreamEvent)
			if !ok || ev.RunID == "" {
				continue
			}
			r.record(ev)
		}
	}()
	return unsub
}

// Stop 停止接收事件并等待已接收事件处理完成。
func (r *Recorder) Stop(ctx context.Context) error {
	r.mu.Lock()
	unsub := r.unsub
	done := r.done
	r.mu.Unlock()
	if unsub != nil {
		r.stopOnce.Do(unsub)
	}
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// shouldRecordDiagnosticEvent 只允许具有长期诊断价值的事件进入轨迹。
// 未知事件默认拒绝，避免新增业务通知再次演变为逐 token 消息日志。
func shouldRecordDiagnosticEvent(eventType events.EventType) bool {
	switch eventType {
	case events.EventToolCall,
		events.EventToolResult,
		events.EventError,
		events.EventInterrupt,
		events.EventSubagentStart,
		events.EventSubagentEnd,
		events.EventModelRetry,
		events.EventModelFailover,
		events.EventUsage,
		events.EventDone:
		return true
	default:
		return false
	}
}

// record 落一条事件；仅清理明确凭据，保留命令、路径、退出码和错误正文。
func (r *Recorder) record(ev events.StreamEvent) {
	if !shouldRecordDiagnosticEvent(ev.Type) {
		return
	}
	if ev.OmitDiagnostics {
		if _, safeUsage := ev.Payload.(events.UsagePayload); ev.Type != events.EventUsage || !safeUsage {
			return
		}
	}
	ctx := context.Background()

	payload, err := json.Marshal(SanitizePayload(ev.Payload))
	if err != nil {
		r.logger.Warn("trajectory.encode_failed", zap.String("run_id", ev.RunID), zap.Int64("seq", ev.Seq), zap.String("error_type", fmt.Sprintf("%T", err)))
		payload = []byte("{}")
	}

	if err := r.trajRepo.Append(ctx, &storage.RunEvent{
		RunID:   ev.RunID,
		Seq:     ev.Seq,
		Type:    string(ev.Type),
		Payload: payload,
	}); err != nil {
		r.logger.Error("trajectory.append_failed", zap.String("run_id", ev.RunID), zap.Int64("seq", ev.Seq), zap.String("error_type", fmt.Sprintf("%T", err)))
	}
}
