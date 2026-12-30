//go:build !windows

package webview2poc

import (
	"context"
	"time"

	"go.uber.org/zap"
)

// Host 是非 Windows 平台的占位实现，确保多标签 API 不破坏跨平台构建。
type Host struct{}

// DetectRuntime 在非 Windows 平台返回不支持错误。
func DetectRuntime() (string, error) { return "", ErrUnsupported }

// NewHost 创建占位宿主。
func NewHost(string, *zap.Logger) *Host { return &Host{} }

// Configure 在非 Windows 平台返回不支持错误。
func (h *Host) Configure(RuntimeConfig) error { return ErrUnsupported }

// StartRuntime 在非 Windows 平台返回不支持错误。
func (h *Host) StartRuntime(context.Context) error { return ErrUnsupported }

// Start 在非 Windows 平台返回明确的不支持错误。
func (h *Host) Start(context.Context, uintptr, Rect, func(func())) error { return ErrUnsupported }

// Stop 在非 Windows 平台按幂等成功处理。
func (h *Host) Stop(context.Context) error { return nil }

// SetBounds 在非 Windows 平台返回不支持错误。
func (h *Host) SetBounds(Rect) error { return ErrUnsupported }

// SetVisible 在非 Windows 平台返回不支持错误。
func (h *Host) SetVisible(bool) error { return ErrUnsupported }

// OpenPage 在非 Windows 平台返回不支持错误。
func (h *Host) OpenPage(context.Context, string) (string, error) { return "", ErrUnsupported }

// ActivatePage 在非 Windows 平台返回不支持错误。
func (h *Host) ActivatePage(context.Context, string) error { return ErrUnsupported }

// ClosePage 在非 Windows 平台返回不支持错误。
func (h *Host) ClosePage(context.Context, string) error { return ErrUnsupported }

// NavigatePage 在非 Windows 平台返回不支持错误。
func (h *Host) NavigatePage(context.Context, string, string) error { return ErrUnsupported }

// ReloadPage 在非 Windows 平台返回不支持错误。
func (h *Host) ReloadPage(context.Context, string) error { return ErrUnsupported }

// GoBackPage 在非 Windows 平台返回不支持错误。
func (h *Host) GoBackPage(context.Context, string) error { return ErrUnsupported }

// Navigate 在非 Windows 平台返回不支持错误。
func (h *Host) Navigate(context.Context, string) error { return ErrUnsupported }

// NavigateToString 在非 Windows 平台返回不支持错误。
func (h *Host) NavigateToString(context.Context, string) error { return ErrUnsupported }

// Eval 在非 Windows 平台返回不支持错误。
func (h *Host) Eval(context.Context, string) (string, error) { return "", ErrUnsupported }

// CallDevToolsProtocolMethod 在非 Windows 平台返回不支持错误。
func (h *Host) CallDevToolsProtocolMethod(context.Context, string, string) (string, error) {
	return "", ErrUnsupported
}

// ReadPage 在非 Windows 平台返回不支持错误。
func (h *Host) ReadPage(context.Context) (Page, error) { return Page{}, ErrUnsupported }

// ReadPageByID 在非 Windows 平台返回不支持错误。
func (h *Host) ReadPageByID(context.Context, string) (Page, error) { return Page{}, ErrUnsupported }

// Screenshot 在非 Windows 平台返回不支持错误。
func (h *Host) Screenshot(context.Context) (string, error) { return "", ErrUnsupported }

// ScreenshotByID 在非 Windows 平台返回不支持错误。
func (h *Host) ScreenshotByID(context.Context, string) (string, error) { return "", ErrUnsupported }

// SecurityReport 在非 Windows 平台返回不支持错误。
func (h *Host) SecurityReport(context.Context) (SecurityReport, error) {
	return SecurityReport{}, ErrUnsupported
}

// Metrics 在非 Windows 平台返回不支持错误。
func (h *Host) Metrics(context.Context) (Metrics, error) { return Metrics{}, ErrUnsupported }

// Pages 在非 Windows 平台返回空列表。
func (h *Host) Pages() []PageInfo { return nil }

// SetChangeHandler 在非 Windows 平台忽略回调注册。
func (h *Host) SetChangeHandler(ChangeHandler) {}

// Status 返回非 Windows 平台的停止状态。
func (h *Host) Status() Status {
	return Status{State: StateStopped, Message: "当前平台不支持 WebView2 原型", UpdatedAt: time.Now()}
}
