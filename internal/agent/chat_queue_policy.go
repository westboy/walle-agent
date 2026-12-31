package agent

import (
	"strings"

	"walle-agent/internal/storage"
)

// ChatQueueRejectError 表示队列派发前的确定性准入或配置拒绝；ReasonCode 用于前端稳定中文映射。
type ChatQueueRejectError struct {
	ReasonCode string
	Err        error
}

func (e *ChatQueueRejectError) Error() string {
	if e.Err != nil {
		return e.ReasonCode + ": " + e.Err.Error()
	}
	return e.ReasonCode
}

// Unwrap 只暴露单一诊断原因，不合并分类链（§4.1）。
func (e *ChatQueueRejectError) Unwrap() error { return e.Err }

// ChatQueueRetryError 表示前台或模式暂被占用，队项应退回 queued 等待后续唤醒，不算业务失败。
type ChatQueueRetryError struct {
	ReasonCode string
	Err        error
}

func (e *ChatQueueRetryError) Error() string { return "chat queue dispatch deferred: " + e.ReasonCode }
func (e *ChatQueueRetryError) Unwrap() error { return e.Err }

// ChatQueuePreview 生成队列托盘使用的单行安全摘要。
func ChatQueuePreview(content string) string {
	fields := strings.Fields(content)
	text := strings.Join(fields, " ")
	runes := []rune(text)
	if len(runes) > 80 {
		return string(runes[:80]) + "…"
	}
	return text
}

// ChatQueueAllowedActions 由队项状态统一计算允许操作，前端不自建状态机。
func ChatQueueAllowedActions(state storage.ChatQueueItemState) []string {
	switch state {
	case storage.ChatQueueItemQueued:
		return []string{"up", "down", "top", "edit", "delete"}
	case storage.ChatQueueItemBlocked:
		return []string{"up", "down", "top", "edit", "delete"}
	default:
		return []string{}
	}
}
