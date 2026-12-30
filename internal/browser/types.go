package browser

import (
	"context"
	"time"
)

// Tab 是桌面侧边栏可安全展示的受管浏览器标签页摘要。
type Tab struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	Loading   bool      `json:"loading"`
	CanGoBack bool      `json:"canGoBack"`
	ErrorCode string    `json:"errorCode,omitempty"`
	Message   string    `json:"message,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Page 是当前标签页的只读页面快照；正文与截图不持久化。
type Page struct {
	TabID             string    `json:"tabId"`
	URL               string    `json:"url"`
	Title             string    `json:"title"`
	Text              string    `json:"text"`
	Truncated         bool      `json:"truncated"`
	ScreenshotDataURL string    `json:"screenshotDataUrl,omitempty"`
	PreviewAvailable  bool      `json:"previewAvailable"`
	CapturedAt        time.Time `json:"capturedAt"`
}

// Snapshot 汇总浏览器生命周期与标签页状态，事件只携带该摘要，不携带页面正文或截图。
type Snapshot struct {
	Status      Status `json:"status"`
	Tabs        []Tab  `json:"tabs"`
	ActiveTabID string `json:"activeTabId,omitempty"`
	Revision    uint64 `json:"revision"`
}

// Controller 限定应用与服务只依赖受管浏览器能力，不接触 CDP 或进程实现。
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
	ReadPage(context.Context, string) (Page, error)
}
