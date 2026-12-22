package agent

import (
	"context"
	"sync"
)

type conversationConfigEntry struct {
	mu   sync.Mutex
	refs int
}

// ConversationConfigGate 串行化同一会话的预设读取、执行登记与预设切换。
type ConversationConfigGate struct {
	mu      sync.Mutex
	entries map[string]*conversationConfigEntry
}

// NewConversationConfigGate 创建会话配置门控。
func NewConversationConfigGate() *ConversationConfigGate {
	return &ConversationConfigGate{entries: make(map[string]*conversationConfigEntry)}
}

// Lock 锁定指定会话的配置准备区，返回的释放函数必须调用一次。
func (g *ConversationConfigGate) Lock(ctx context.Context, conversationID string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if g == nil {
		return func() {}, nil
	}
	g.mu.Lock()
	entry := g.entries[conversationID]
	if entry == nil {
		entry = &conversationConfigEntry{}
		g.entries[conversationID] = entry
	}
	entry.refs++
	g.mu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		g.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(g.entries, conversationID)
		}
		g.mu.Unlock()
	}, nil
}
