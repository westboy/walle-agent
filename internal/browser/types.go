package browser

import (
	"context"
	"math"
	"time"

	"walle-agent/internal/browser/webview2poc"
)

// Tab 是桌面侧边栏可安全展示的受管浏览器标签页摘要。
type Tab struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	URL        string    `json:"url"`
	Loading    bool      `json:"loading"`
	CanGoBack  bool      `json:"canGoBack"`
	ZoomFactor float64   `json:"zoomFactor"`
	ErrorCode  string    `json:"errorCode,omitempty"`
	Message    string    `json:"message,omitempty"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// Snapshot 汇总浏览器生命周期与标签页状态，事件只携带该摘要，不携带页面正文或截图。
type Snapshot struct {
	Status      Status `json:"status"`
	Tabs        []Tab  `json:"tabs"`
	ActiveTabID string `json:"activeTabId,omitempty"`
	Revision    uint64 `json:"revision"`
}

// SurfaceRect 描述 WebView2 在原生表面客户端坐标中的显示区域。
type SurfaceRect struct {
	X      int
	Y      int
	Width  int
	Height int
}

// HostConfig 是应用层向浏览器核心注入的宿主配置，不包含 Wails 类型或窗口业务语义。
type HostConfig struct {
	Parent     uintptr
	Bounds     SurfaceRect
	InvokeSync func(func())
}

// Controller 限定应用与服务只依赖受管浏览器能力，不接触 WebView2 COM 或原生表面实现。
type Controller interface {
	Status() Status
	Start(context.Context) (Status, error)
	Stop(context.Context) (Status, error)
	Workspace(context.Context) (Snapshot, error)
	OpenTab(context.Context, string) (Snapshot, error)
	ActivateTab(context.Context, string) (Snapshot, error)
	CloseTab(context.Context, string) (Snapshot, error)
	Navigate(context.Context, string, string) (Snapshot, error)
	Reload(context.Context, string) (Snapshot, error)
	GoBack(context.Context, string) (Snapshot, error)
	SetZoomFactor(context.Context, string, float64) (Snapshot, error)
}

const (
	// DefaultTabZoomFactor 是新建标签页与用户重置比例时使用的默认值。
	DefaultTabZoomFactor = webview2poc.DefaultZoomFactor
	// MinTabZoomFactor 与 MaxTabZoomFactor 限定用户可设置的网页比例范围。
	MinTabZoomFactor = webview2poc.MinZoomFactor
	MaxTabZoomFactor = webview2poc.MaxZoomFactor
)

func validateTabZoomFactor(factor float64) error {
	if math.IsNaN(factor) || math.IsInf(factor, 0) || factor < MinTabZoomFactor || factor > MaxTabZoomFactor {
		return newBrowserError(ErrInvalidZoomFactor, "browser_zoom_invalid", "网页比例需在 25% 到 500% 之间", nil)
	}
	return nil
}
