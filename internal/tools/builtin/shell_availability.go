package builtin

import (
	"errors"
	"sync"
	"time"
)

// FullAccessShellStatus 描述受管 Shell 的安全探测结果；Err 仅供本机诊断，不进入前端 DTO。
type FullAccessShellStatus struct {
	Available  bool
	ReasonCode string
	Message    string
	Retryable  bool
	CheckedAt  time.Time
	Err        error
}

// fullAccessShellFailure 把可公开的原因与底层错误分开，避免将系统错误原文直接暴露给界面。
type fullAccessShellFailure struct {
	reasonCode string
	message    string
	retryable  bool
	cause      error
}

func (e *fullAccessShellFailure) Error() string { return e.message }
func (e *fullAccessShellFailure) Unwrap() error { return e.cause }

func newFullAccessShellFailure(reasonCode, message string, retryable bool, cause error) error {
	return &fullAccessShellFailure{reasonCode: reasonCode, message: message, retryable: retryable, cause: cause}
}

// fullAccessShellProbeCache 只缓存成功结果；瞬时失败允许下次查询重试，并由互斥锁合并并发探测。
type fullAccessShellProbeCache struct {
	mu        sync.Mutex
	probe     func() error
	available bool
}

func newFullAccessShellProbeCache(probe func() error) *fullAccessShellProbeCache {
	return &fullAccessShellProbeCache{probe: probe}
}

func (c *fullAccessShellProbeCache) inspect() FullAccessShellStatus {
	c.mu.Lock()
	defer c.mu.Unlock()

	checkedAt := time.Now().UTC()
	if c.available {
		return FullAccessShellStatus{Available: true, CheckedAt: checkedAt}
	}
	if err := c.probe(); err != nil {
		var failure *fullAccessShellFailure
		if errors.As(err, &failure) {
			return FullAccessShellStatus{
				ReasonCode: failure.reasonCode,
				Message:    failure.message,
				Retryable:  failure.retryable,
				CheckedAt:  checkedAt,
				Err:        err,
			}
		}
		return FullAccessShellStatus{
			ReasonCode: "shell_probe_failed",
			Message:    "完全访问暂不可用，请稍后重试",
			Retryable:  true,
			CheckedAt:  checkedAt,
			Err:        err,
		}
	}
	c.available = true
	return FullAccessShellStatus{Available: true, CheckedAt: checkedAt}
}
