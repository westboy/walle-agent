// Package webview2poc 提供 Windows WebView2 多标签原生核心，用于验证隔离 Environment、
// 受管 Controller、安全事件拦截与只读页面能力；包内实现不开放远程调试端口。
package webview2poc

import (
	"errors"
	"time"
)

// ErrUnsupported 表示当前平台未实现 WebView2 原型。
var ErrUnsupported = errors.New("当前平台不支持 WebView2 原型")

// ErrBusy 表示原型正在启动或停止。
var ErrBusy = errors.New("WebView2 原型正在启动或停止")

// ErrNotRunning 表示原型尚未就绪。
var ErrNotRunning = errors.New("WebView2 原型尚未就绪")

// ErrPageNotFound 表示标签页不存在或已经关闭。
var ErrPageNotFound = errors.New("WebView2 标签页不存在")

// ErrTabLimit 表示受管标签页数量已达到上限。
var ErrTabLimit = errors.New("WebView2 标签页数量已达到上限")

// MaxManagedPages 是单个 WebView2 运行时允许的最大受管标签页数。
const MaxManagedPages = 12

// ErrInvalidURL 表示导航地址不符合 WebView2 受管页面的安全策略。
var ErrInvalidURL = errors.New("WebView2 导航地址不被允许")

// State 是原型的生命周期状态。
type State string

const (
	StateStopped  State = "stopped"
	StateStarting State = "starting"
	StateRunning  State = "running"
	StateStopping State = "stopping"
	StateFailed   State = "failed"
)

// Rect 描述父窗口客户端坐标中的 WebView2 区域。
type Rect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// RuntimeConfig 描述正式多标签运行时的原生宿主配置；InvokeSync 必须同步执行 UI 线程任务。
type RuntimeConfig struct {
	Parent         uintptr
	Bounds         Rect
	ProfileDir     string
	InvokeSync     func(func())
	PrecreatePages int
}

// Status 是可安全展示的 POC 状态，不包含配置路径、PID 或调试端点。
type Status struct {
	State          State     `json:"state"`
	Ready          bool      `json:"ready"`
	Visible        bool      `json:"visible"`
	URL            string    `json:"url,omitempty"`
	Title          string    `json:"title,omitempty"`
	RuntimeVersion string    `json:"runtimeVersion,omitempty"`
	Message        string    `json:"message"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// Page 是 POC 页面读取结果，不持久化。
type Page struct {
	URL       string `json:"url"`
	Title     string `json:"title"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
	DOM       string `json:"dom"`
}

// PageInfo 是受管标签页的可展示摘要，不包含页面正文、截图或宿主路径。
type PageInfo struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	Loading   bool      `json:"loading"`
	CanGoBack bool      `json:"canGoBack"`
	Active    bool      `json:"active"`
	Visible   bool      `json:"visible"`
	ErrorCode string    `json:"errorCode,omitempty"`
	Message   string    `json:"message,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// PageChangeKind 表示运行时摘要发生的变化类型。
type PageChangeKind string

const (
	// PageOpened 表示创建了新的受管标签页。
	PageOpened PageChangeKind = "opened"
	// PageClosed 表示关闭了受管标签页。
	PageClosed PageChangeKind = "closed"
	// PageActivated 表示活动标签页发生变化。
	PageActivated PageChangeKind = "activated"
	// PageUpdated 表示标签页导航、标题或历史状态发生变化。
	PageUpdated PageChangeKind = "updated"
	// RuntimeStarted 表示共享 WebView2 Environment 已就绪。
	RuntimeStarted PageChangeKind = "started"
	// RuntimeStopped 表示共享 WebView2 Environment 已停止。
	RuntimeStopped PageChangeKind = "stopped"
)

// PageChange 是标签页变化通知，只携带摘要，不携带页面正文或截图。
type PageChange struct {
	Kind         PageChangeKind `json:"kind"`
	Pages        []PageInfo     `json:"pages"`
	ActivePageID string         `json:"activePageId,omitempty"`
	Revision     uint64         `json:"revision"`
}

// ChangeHandler 接收标签页摘要变化；回调不在 Host 锁内执行，但不得同步重入 Host 生命周期方法。
type ChangeHandler func(PageChange)

// SecurityReport 用于验证不可信页面没有获得 Wails 宿主能力。
type SecurityReport struct {
	WailsBindingPresent   bool `json:"wailsBindingPresent"`
	RuntimeBindingPresent bool `json:"runtimeBindingPresent"`
	HostObjectPresent     bool `json:"hostObjectPresent"`
	WebViewBridgePresent  bool `json:"webViewBridgePresent"`
	WebMessageEnabled     bool `json:"webMessageEnabled"`
	DevToolsEnabled       bool `json:"devToolsEnabled"`
	HostObjectsAllowed    bool `json:"hostObjectsAllowed"`
}

// Metrics 是 POC 资源测量结果，用于与 Edge+CDP 方案做同条件对比。
type Metrics struct {
	StartDurationMS  int64   `json:"startDurationMs"`
	BrowserProcessID uint32  `json:"browserProcessId"`
	ProcessCount     int     `json:"processCount"`
	WorkingSetBytes  uint64  `json:"workingSetBytes"`
	CPUPercent       float64 `json:"cpuPercent"`
}

// TestPageHTML 是 POC 内置测试页，覆盖标题、正文、点击、输入和宿主隔离检查。
const TestPageHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Walle WebView2 POC</title>
<style>
  :root { color-scheme: light dark; font-family: system-ui, sans-serif; }
  body { max-width: 760px; margin: 0 auto; padding: 32px 24px 80px; line-height: 1.6; background: #fff; color: #111; }
  h1 { margin-bottom: 8px; }
  .card { margin-top: 24px; padding: 20px; border: 1px solid #8886; border-radius: 12px; }
  button, input { font: inherit; padding: 8px 10px; margin: 8px 8px 8px 0; }
  #result { min-height: 1.6em; font-weight: 600; }
  code { overflow-wrap: anywhere; }
</style>
</head>
<body>
  <h1>Walle WebView2 POC</h1>
  <p>这是独立 WebView2 控件中的本地测试页。可验证真实渲染、鼠标、键盘、中文输入法和 Agent 控制。</p>
  <section class="card">
    <h2>交互测试</h2>
    <button id="counter" type="button">点击 +1</button>
    <span id="result" role="status">0</span>
    <label>输入测试 <input id="echo" type="text" placeholder="请输入中文或文本"></label>
    <p>输入内容：<code id="echo-result">空</code></p>
  </section>
  <section class="card">
    <h2>来源与隔离</h2>
    <p>当前地址：<code id="location">about:blank</code></p>
    <p>Wails 绑定：<code id="binding">未检测</code></p>
  </section>
  <script>
    let count = 0;
    const result = document.getElementById('result');
    const echo = document.getElementById('echo');
    const echoResult = document.getElementById('echo-result');
    document.getElementById('counter').addEventListener('click', () => { result.textContent = String(++count); });
    echo.addEventListener('input', () => { echoResult.textContent = echo.value || '空'; });
    document.getElementById('location').textContent = location.href;
    const hasBinding = typeof window._wails !== 'undefined' || typeof window.runtime !== 'undefined' || typeof window.go !== 'undefined';
    document.getElementById('binding').textContent = hasBinding ? '检测到宿主绑定' : '未检测';
  </script>
</body>
</html>`
