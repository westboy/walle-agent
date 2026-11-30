package eventbus

import (
	"log"
	"sync"
)

// Bus 是进程内 topic pub/sub 事件总线。
// 发布不阻塞：慢订阅者的缓冲区满时丢弃并计数，防止 Agent 循环被 UI 拖慢。
type Bus struct {
	mu          sync.RWMutex
	subscribers map[string][]chan any
	bufferSize  int
	dropped     map[string]int64
}

// New 创建事件总线，bufferSize 为每个订阅者通道缓冲。
func New(bufferSize int) *Bus {
	if bufferSize <= 0 {
		bufferSize = 256
	}
	return &Bus{
		subscribers: make(map[string][]chan any),
		bufferSize:  bufferSize,
		dropped:     make(map[string]int64),
	}
}

// Publish 向 topic 的所有订阅者投递 payload。
func (b *Bus) Publish(topic string, payload any) {
	b.mu.RLock()
	subs := b.subscribers[topic]
	b.mu.RUnlock()
	for _, ch := range subs {
		select {
		case ch <- payload:
		default:
			b.mu.Lock()
			b.dropped[topic]++
			b.mu.Unlock()
			log.Printf("[eventbus] dropped event on topic %q (slow subscriber)", topic)
		}
	}
}

// Subscribe 订阅 topic，返回事件通道与退订函数。退订幂等。
func (b *Bus) Subscribe(topic string) (<-chan any, func()) {
	ch := make(chan any, b.bufferSize)
	b.mu.Lock()
	b.subscribers[topic] = append(b.subscribers[topic], ch)
	b.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			subs := b.subscribers[topic]
			for i, c := range subs {
				if c == ch {
					b.subscribers[topic] = append(subs[:i], subs[i+1:]...)
					break
				}
			}
			close(ch)
		})
	}
	return ch, unsubscribe
}

// Dropped 返回某 topic 丢弃的事件数（可观测）。
func (b *Bus) Dropped(topic string) int64 {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.dropped[topic]
}
