// Package trajectory 实现运行轨迹记录：
// 作为事件总线订阅者，把 chat:event 全量 append-only 落盘，
// 并按需把 usage 事件转换为 usage_records。
package trajectory

import (
	"context"
	"encoding/json"
	"log"
	"sync"
	"sync/atomic"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
)

// Recorder 轨迹与用量记录器（事件总线订阅者）。
type Recorder struct {
	trajRepo  *storage.TrajectoryRepo
	usageRepo *storage.UsageRepo

	enabled atomic.Bool // 内存级开关（启动时从 settings 读，运行期可切）

	mu       sync.Mutex
	unsub    func()
	done     chan struct{}
	stopOnce sync.Once
}

// NewRecorder 创建记录器；enabled 缺省 true。
func NewRecorder(trajRepo *storage.TrajectoryRepo, usageRepo *storage.UsageRepo, enabled bool) *Recorder {
	r := &Recorder{trajRepo: trajRepo, usageRepo: usageRepo}
	r.enabled.Store(enabled)
	return r
}

// SetEnabled 运行期开关（下一次事件生效）。
func (r *Recorder) SetEnabled(enabled bool) { r.enabled.Store(enabled) }

// Enabled 返回当前开关状态。
func (r *Recorder) Enabled() bool { return r.enabled.Load() }

// Start 订阅 chat:event：轨迹事件落盘；usage 事件转用量记录。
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
	if ev.Type == events.EventRunMetrics || ev.Type == events.EventConversationProgressChanged {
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
		payload = []byte("{}")
	}

	if err := r.trajRepo.Append(ctx, &storage.RunEvent{
		RunID:   ev.RunID,
		Seq:     ev.Seq,
		Type:    string(ev.Type),
		Payload: payload,
	}); err != nil {
		log.Printf("[trajectory] append failed: %v", err)
		return
	}

	// usage 事件额外转用量记录（Goal 预算与成本统计的数据源）
	if ev.Type == events.EventUsage {
		u, ok := ev.Payload.(events.UsagePayload)
		if !ok || (u.InputTokens == 0 && u.OutputTokens == 0) {
			return
		}
		if err := r.usageRepo.Create(ctx, &storage.UsageRecord{
			RunID:        ev.RunID,
			ProviderID:   u.ProviderID,
			Model:        u.Model,
			InputTokens:  u.InputTokens,
			OutputTokens: u.OutputTokens,
			CostEstimate: 0, // 价格表在 M5 用量报表补齐
		}); err != nil {
			log.Printf("[trajectory] usage record failed: %v", err)
		}
	}
}
