// Package lifecycle 提供应用级 Operation 登记、取消与停机等待。
package lifecycle

import (
	"context"
	"errors"
	"sync"
)

// ErrStopping 表示应用已进入停机状态，不再接受新 Operation。
var ErrStopping = errors.New("application is stopping")

// State 是应用 Operation 生命周期状态。
type State string

const (
	StateRunning  State = "running"
	StateStopping State = "stopping"
	StateStopped  State = "stopped"
)

type operation struct {
	cancel context.CancelFunc
}

// Operation 是一次已登记的应用操作。
type Operation struct {
	// Context 随用户取消或应用停机取消。
	Context context.Context
	// FinishContext 用于取消后的收尾落库，在停机截止时间到达时取消。
	FinishContext context.Context

	releaseOnce sync.Once
	release     func()
}

// Done 标记 Operation 完成并释放登记，重复调用安全。
func (o *Operation) Done() {
	if o == nil {
		return
	}
	o.releaseOnce.Do(func() {
		if o.release != nil {
			o.release()
		}
	})
}

// Manager 统一管理应用 Operation 的准入、取消和等待。
type Manager struct {
	mu            sync.Mutex
	state         State
	operations    map[uint64]*operation
	nextID        uint64
	done          chan struct{}
	cleanupCtx    context.Context
	cleanupCancel context.CancelFunc
	stopDeadline  func() bool
}

// New 创建运行中的应用 Operation 管理器。
func New() *Manager {
	cleanupCtx, cleanupCancel := context.WithCancel(context.Background())
	return &Manager{
		state:         StateRunning,
		operations:    make(map[uint64]*operation),
		done:          make(chan struct{}),
		cleanupCtx:    cleanupCtx,
		cleanupCancel: cleanupCancel,
	}
}

// State 返回当前生命周期状态。
func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// Begin 登记一个 Operation；停机开始后拒绝新操作。
func (m *Manager) Begin(ctx context.Context) (*Operation, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	opCtx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	if m.state != StateRunning {
		m.mu.Unlock()
		cancel()
		return nil, ErrStopping
	}
	m.nextID++
	id := m.nextID
	m.operations[id] = &operation{cancel: cancel}
	m.mu.Unlock()

	op := &Operation{Context: opCtx, FinishContext: m.cleanupCtx}
	op.release = func() {
		cancel()
		m.mu.Lock()
		delete(m.operations, id)
		if m.state == StateStopping && len(m.operations) == 0 {
			m.finishStoppedLocked()
		}
		m.mu.Unlock()
	}
	return op, nil
}

// BeginStop 进入停机状态并取消所有已登记 Operation，可重复调用。
// 第一次调用传入的 ctx 用于限制收尾上下文。
func (m *Manager) BeginStop(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	if m.state != StateRunning {
		m.mu.Unlock()
		return
	}
	m.state = StateStopping
	m.stopDeadline = context.AfterFunc(ctx, m.cleanupCancel)
	for _, op := range m.operations {
		op.cancel()
	}
	if len(m.operations) == 0 {
		m.finishStoppedLocked()
	}
	m.mu.Unlock()
}

// Wait 等待所有 Operation 完成。超时后管理器仍保持 stopping，可稍后继续等待。
func (m *Manager) Wait(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	m.BeginStop(ctx)
	select {
	case <-m.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Stop 进入停机并等待所有 Operation 完成。
func (m *Manager) Stop(ctx context.Context) error { return m.Wait(ctx) }

func (m *Manager) finishStoppedLocked() {
	if m.state == StateStopped {
		return
	}
	m.state = StateStopped
	if m.stopDeadline != nil {
		m.stopDeadline()
	}
	m.cleanupCancel()
	close(m.done)
}
