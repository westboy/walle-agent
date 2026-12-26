// Package trajectory 将 chat:event 中可记录的诊断事件追加到运行轨迹。
package trajectory

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"

	"go.uber.org/zap"
)

// Recorder 订阅事件总线并记录运行轨迹。
type Recorder struct {
	logger   *zap.Logger
	trajRepo *storage.TrajectoryRepo

	enabled atomic.Bool // 内存级开关（启动时从 settings 读，运行期可切）

	mu       sync.Mutex
	unsub    func()
	done     chan struct{}
	stopOnce sync.Once
}

// NewRecorder 创建记录器；enabled 缺省 true。
func NewRecorder(trajRepo *storage.TrajectoryRepo, enabled bool, logger *zap.Logger) *Recorder {
	r := &Recorder{logger: logger, trajRepo: trajRepo}
	r.enabled.Store(enabled)
	return r
}

// SetEnabled 运行期开关（下一次事件生效）。
func (r *Recorder) SetEnabled(enabled bool) { r.enabled.Store(enabled) }

// Enabled 返回当前开关状态。
func (r *Recorder) Enabled() bool { return r.enabled.Load() }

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
			if !r.Enabled() {
				continue
			}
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

// record 落一条事件。
func (r *Recorder) record(ev events.StreamEvent) {
	switch ev.Type {
	case events.EventRunMetrics, events.EventConversationProgressChanged, events.EventConversationObservabilityChanged, events.EventRunFileChanged:
		return
	}
	if ev.OmitDiagnostics {
		if _, safeUsage := ev.Payload.(events.UsagePayload); ev.Type != events.EventUsage || !safeUsage {
			return
		}
	}
	ctx := context.Background()

	payload, err := json.Marshal(ev.Payload)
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
