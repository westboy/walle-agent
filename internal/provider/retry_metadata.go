package provider

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RetryMetadata 只在单次模型逻辑生成内传递服务端等待提示，不保存响应头或请求信息。
type RetryMetadata struct {
	mu         sync.Mutex
	retryAfter time.Duration
}

type retryMetadataContextKey struct{}

// NewRetryMetadata 创建一次 Run 共用的等待提示容器；每次决策后取走最新值。
func NewRetryMetadata() *RetryMetadata {
	return &RetryMetadata{}
}

// WithRetryMetadata 将等待提示容器绑定到模型请求上下文。
func WithRetryMetadata(ctx context.Context, metadata *RetryMetadata) context.Context {
	if metadata == nil {
		return ctx
	}
	return context.WithValue(ctx, retryMetadataContextKey{}, metadata)
}

// RetryMetadataFromContext 返回当前模型请求的等待提示容器。
func RetryMetadataFromContext(ctx context.Context) *RetryMetadata {
	if ctx == nil {
		return nil
	}
	metadata, _ := ctx.Value(retryMetadataContextKey{}).(*RetryMetadata)
	return metadata
}

// ObserveResponse 从真实响应提取 Retry-After；缺失或非法值不覆盖已有提示。
func (m *RetryMetadata) ObserveResponse(response *http.Response) {
	if m == nil || response == nil {
		return
	}
	delay, ok := ParseRetryAfter(response.Header.Get("Retry-After"), time.Now())
	if !ok {
		return
	}
	m.mu.Lock()
	m.retryAfter = delay
	m.mu.Unlock()
}

// TakeRetryAfter 取走最近一次服务端等待提示，避免污染后续逻辑生成。
func (m *RetryMetadata) TakeRetryAfter() time.Duration {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delay := m.retryAfter
	m.retryAfter = 0
	return delay
}

// ParseRetryAfter 接受非负秒数或 HTTP 日期；过去日期按零等待处理。
func ParseRetryAfter(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds < 0 || seconds > int64(time.Duration(1<<63-1)/time.Second) {
			return 0, false
		}
		return time.Duration(seconds) * time.Second, true
	}
	when, err := http.ParseTime(value)
	if err != nil {
		return 0, false
	}
	delay := when.Sub(now)
	if delay < 0 {
		delay = 0
	}
	return delay, true
}
