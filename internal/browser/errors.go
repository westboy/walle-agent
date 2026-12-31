package browser

import (
	"context"
	"errors"
)

var (
	// ErrUnavailable 表示当前平台没有找到可用的受管浏览器。
	ErrUnavailable = errors.New("browser unavailable")
	// ErrBusy 表示已有浏览器启动或停止操作正在进行。
	ErrBusy = errors.New("browser busy")
	// ErrStartFailed 表示浏览器进程或配置目录启动失败。
	ErrStartFailed = errors.New("browser start failed")
	// ErrStartTimeout 表示浏览器未在期限内完成启动。
	ErrStartTimeout = errors.New("browser start timeout")
	// ErrConnectFailed 表示 WebView2 运行时连接或握手不符合安全要求。
	ErrConnectFailed = errors.New("browser connect failed")
	// ErrStopFailed 表示浏览器进程树未能在期限内确认停止。
	ErrStopFailed = errors.New("browser stop failed")
	// ErrCancelled 表示浏览器启动或停止请求被取消。
	ErrCancelled = errors.New("browser operation cancelled")
	// ErrNotRunning 表示当前没有可用的受管浏览器会话。
	ErrNotRunning = errors.New("browser not running")
	// ErrTabNotFound 表示标签页不存在或已被关闭。
	ErrTabNotFound = errors.New("browser tab not found")
	// ErrTabOperationFailed 表示 WebView2 标签页操作失败。
	ErrTabOperationFailed = errors.New("browser tab operation failed")
	// ErrInvalidURL 表示页面地址不符合只读导航白名单。
	ErrInvalidURL = errors.New("browser url invalid")
	// ErrInvalidZoomFactor 表示网页比例超出允许范围或不是有限数值。
	ErrInvalidZoomFactor = errors.New("browser zoom factor invalid")
	// ErrNavigationFailed 表示页面导航或加载失败。
	ErrNavigationFailed = errors.New("browser navigation failed")
	// ErrTabLimit 表示受管浏览器标签页数量达到上限。
	ErrTabLimit = errors.New("browser tab limit reached")
	// ErrWindowUnavailable 表示受管浏览器主窗口尚不可用。
	ErrWindowUnavailable = errors.New("browser window unavailable")
)

// Error 是面向调用方的安全错误；诊断根因只通过 DiagnosticCause 暴露。
// 不实现 Unwrap，避免底层取消或进程错误穿透成其他业务分类。
type Error struct {
	kind    error
	code    string
	message string
	cause   error
}

// Error 返回可展示的中文说明，不包含宿主路径、URL 或原始诊断输出。
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.message
}

// Is 只匹配本层浏览器错误分类。
func (e *Error) Is(target error) bool {
	return e != nil && errors.Is(e.kind, target)
}

// DiagnosticCause 返回供本机诊断遍历器使用的原始根因。
func (e *Error) DiagnosticCause() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// Code 返回固定机器可读分类，供后续诊断投影使用。
func (e *Error) Code() string {
	if e == nil {
		return ""
	}
	return e.code
}

func newBrowserError(kind error, code, message string, cause error) error {
	return &Error{kind: kind, code: code, message: message, cause: cause}
}

func notRunningBrowserError() error {
	return newBrowserError(ErrNotRunning, "browser_not_running", "内嵌网页尚未启动", nil)
}

func cancelledBrowserError(ctx context.Context) error {
	return newBrowserError(ErrCancelled, "browser_cancelled", "浏览器操作已取消", ctx.Err())
}

func startContextError(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return newBrowserError(ErrStartTimeout, "browser_start_timeout", "等待浏览器启动超时", ctx.Err())
	}
	return cancelledBrowserError(ctx)
}
