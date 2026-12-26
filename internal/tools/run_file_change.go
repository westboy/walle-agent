// Package tools 提供工具准入、守卫与执行上下文；本文件只定义不参与业务判定的展示通知。
package tools

import "context"

// RunFileChange 是文件真实写入后的轻量展示摘要，不作为操作结果或撤销资格的事实来源。
type RunFileChange struct {
	Path     string
	Source   string
	State    string
	Added    int
	Removed  int
	Recorded bool
	BatchID  string
	CallID   string
}

// NotifyRunFileChanged 通知界面刷新；缺少身份、回调或调用归属时静默跳过，绝不改变工具结果。
func NotifyRunFileChanged(ctx context.Context, change RunFileChange) {
	rc, ok := RunContextFrom(ctx)
	if !ok || rc == nil || rc.RunID == "" || rc.NotifyRunFileChanged == nil || change.Path == "" {
		return
	}
	if identity, ok := ProgressCallIdentityFromContext(ctx); ok {
		if change.BatchID == "" {
			change.BatchID = identity.BatchID
		}
		if change.CallID == "" {
			change.CallID = identity.CallID
		}
	}
	rc.NotifyRunFileChanged(change)
}
