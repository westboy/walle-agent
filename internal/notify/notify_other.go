//go:build !windows

package notify

// show 非 Windows 平台 no-op：本任务范围仅 Windows 落地 OS 通知
// （macOS osascript / Linux notify-send 方案见设计文档 M6 D7，留后续里程碑）。
func show(title, body string) error { return nil }

// available 非 Windows 平台无通知能力。
func available() bool { return false }
