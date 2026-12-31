package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/google/uuid"
)

// ErrConversationBusy 标识会话前台槽位已被占用；调用方用 errors.Is 判定，不得解析错误文本。
var ErrConversationBusy = errors.New("conversation is already generating")

// ForegroundChange 是会话前台占用的变化提示，只用于唤醒对账，不作为业务状态来源。
type ForegroundChange struct {
	ConversationID string
	RunID          string
	Running        bool
}

// ForegroundReservation 是覆盖 Run 准备与执行的会话前台占用令牌；预留期间即可取消。
type ForegroundReservation struct {
	ConversationID string
	RunID          string
	Token          string

	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once
}

// Context 返回预留关联的可取消上下文；Run 准备与执行均应派生自该上下文。
func (r *ForegroundReservation) Context() context.Context {
	if r == nil || r.ctx == nil {
		return context.Background()
	}
	return r.ctx
}

// ReserveForeground 原子预留会话前台槽位；忙时返回 ErrConversationBusy。
func (e *Engine) ReserveForeground(ctx context.Context, conversationID string) (*ForegroundReservation, error) {
	return e.reserveForeground(ctx, conversationID, newRunID())
}

func (e *Engine) reserveForeground(ctx context.Context, conversationID, runID string) (*ForegroundReservation, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if conversationID == "" || runID == "" {
		return nil, errors.New("conversation ID and run ID are required")
	}
	resCtx, cancel := context.WithCancel(ctx)
	res := &ForegroundReservation{
		ConversationID: conversationID, RunID: runID, Token: uuid.NewString(),
		ctx: resCtx, cancel: cancel,
	}

	e.mu.Lock()
	e.initForegroundMapsLocked()
	if _, busy := e.active[conversationID]; busy {
		e.mu.Unlock()
		cancel()
		return nil, fmt.Errorf("%w: %s", ErrConversationBusy, conversationID)
	}
	e.active[conversationID] = runID
	e.activeTokens[conversationID] = res.Token
	e.activeReservations[conversationID] = res
	// 在唤醒任何观察者之前登记取消句柄，消除启动即取消找不到句柄的窗口。
	e.cancels.Store(runID, cancel)
	e.mu.Unlock()

	e.notifyForeground(conversationID, runID, true)
	return res, nil
}

func (e *Engine) adoptOrReserveForeground(ctx context.Context, conversationID string, existing *ForegroundReservation) (*ForegroundReservation, error) {
	if existing == nil {
		return e.reserveForeground(ctx, conversationID, newRunID())
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if existing.ConversationID != conversationID || e.active[conversationID] != existing.RunID ||
		e.activeTokens[conversationID] != existing.Token {
		return nil, fmt.Errorf("%w: reservation does not own conversation slot", ErrConversationBusy)
	}
	return existing, nil
}

// ReleaseForeground 幂等释放预留；仅当槽位仍属于该令牌时才删除，绝不误删后续 Run 的占用。
func (e *Engine) ReleaseForeground(res *ForegroundReservation) {
	if res == nil {
		return
	}
	res.once.Do(func() {
		released := false
		e.mu.Lock()
		if e.activeTokens[res.ConversationID] == res.Token {
			delete(e.active, res.ConversationID)
			delete(e.activeTokens, res.ConversationID)
			delete(e.activeReservations, res.ConversationID)
			released = true
		}
		e.mu.Unlock()

		res.cancel()
		if released {
			e.cancels.Delete(res.RunID)
			e.notifyForeground(res.ConversationID, res.RunID, false)
		}
	})
}

// ForegroundRunID 返回会话当前预留或运行中的前台 Run ID。
func (e *Engine) ForegroundRunID(conversationID string) (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	runID, ok := e.active[conversationID]
	return runID, ok && runID != ""
}

// SubscribeForeground 订阅前台占用变化。通知非阻塞发送且可能合并，消费者必须回查事实。
func (e *Engine) SubscribeForeground(buffer int) (<-chan ForegroundChange, func()) {
	if buffer < 16 {
		buffer = 16
	}
	ch := make(chan ForegroundChange, buffer)
	e.mu.Lock()
	e.initForegroundMapsLocked()
	id := e.nextForegroundSub
	e.nextForegroundSub++
	e.foregroundSubs[id] = ch
	e.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			e.mu.Lock()
			delete(e.foregroundSubs, id)
			e.mu.Unlock()
		})
	}
}

func (e *Engine) initForegroundMapsLocked() {
	if e.active == nil {
		e.active = make(map[string]string)
	}
	if e.activeTokens == nil {
		e.activeTokens = make(map[string]string)
	}
	if e.activeReservations == nil {
		e.activeReservations = make(map[string]*ForegroundReservation)
	}
	if e.foregroundSubs == nil {
		e.foregroundSubs = make(map[int]chan ForegroundChange)
	}
}

func (e *Engine) notifyForeground(conversationID, runID string, running bool) {
	change := ForegroundChange{ConversationID: conversationID, RunID: runID, Running: running}
	e.mu.Lock()
	subs := make([]chan ForegroundChange, 0, len(e.foregroundSubs))
	for _, ch := range e.foregroundSubs {
		subs = append(subs, ch)
	}
	e.mu.Unlock()
	for _, ch := range subs {
		select {
		case ch <- change:
		default:
		}
	}
}
