package browser

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"walle-agent/internal/browser/webview2poc"
)

// State 是受管浏览器的生命周期状态。
type State string

const (
	// StateStopped 表示没有运行中的受管浏览器。
	StateStopped State = "stopped"
	// StateStarting 表示正在创建 WebView2 运行时。
	StateStarting State = "starting"
	// StateRunning 表示 WebView2 运行时已就绪。
	StateRunning State = "running"
	// StateStopping 表示正在关闭 WebView2 运行时。
	StateStopping State = "stopping"
	// StateFailed 表示最近一次启动失败，尚未成功运行。
	StateFailed State = "failed"
)

// Status 是可安全展示的浏览器状态，不包含配置路径、PID、窗口句柄或调试端点。
type Status struct {
	State     State     `json:"state"`
	Available bool      `json:"available"`
	Browser   string    `json:"browser,omitempty"`
	Connected bool      `json:"connected"`
	Product   string    `json:"product,omitempty"`
	Message   string    `json:"message"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type webViewRuntime interface {
	Configure(webview2poc.RuntimeConfig) error
	StartRuntime(context.Context) error
	Stop(context.Context) error
	SetBounds(webview2poc.Rect) error
	SetVisible(bool) error
	OpenPage(context.Context, string) (string, error)
	ActivatePage(context.Context, string) error
	ClosePage(context.Context, string) error
	NavigatePage(context.Context, string, string) error
	ReloadPage(context.Context, string) error
	GoBackPage(context.Context, string) error
	SetPageZoomFactor(context.Context, string, float64) error
	Pages() []webview2poc.PageInfo
	Status() webview2poc.Status
	SetChangeHandler(webview2poc.ChangeHandler)
}

// Manager 管理唯一一份 WebView2 受管浏览器运行时；启动和停止均幂等。
type Manager struct {
	profileRoot string
	logger      *zap.Logger

	hostProvider   func() (HostConfig, error)
	hostFactory    func(string, *zap.Logger) webViewRuntime
	detectRuntime  func() (string, error)
	now            func() time.Time
	startupTimeout time.Duration

	opMu sync.Mutex
	mu   sync.Mutex

	state      State
	status     Status
	host       webViewRuntime
	hostConfig HostConfig
	revision   uint64
	onChange   func(Snapshot)
}

// NewManager 创建尚未启动的浏览器管理器；构造过程不探测、不创建目录、不启动运行时。
func NewManager(profileRoot string, logger *zap.Logger) *Manager {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Manager{
		profileRoot:    profileRoot,
		logger:         logger,
		hostFactory:    func(profile string, log *zap.Logger) webViewRuntime { return webview2poc.NewHost(profile, log) },
		detectRuntime:  webview2poc.DetectRuntime,
		now:            time.Now,
		startupTimeout: 20 * time.Second,
		state:          StateStopped,
		status:         Status{State: StateStopped, Message: "浏览器未启动"},
	}
}

// SetHostProvider 注入应用层原生表面配置提供者；未配置时 Start 返回明确错误。
func (m *Manager) SetHostProvider(provider func() (HostConfig, error)) {
	m.mu.Lock()
	m.hostProvider = provider
	m.mu.Unlock()
}

// ConfigureHost 更新原生表面几何；运行时未启动时仅保存配置，运行中只允许更新 bounds。
func (m *Manager) ConfigureHost(config HostConfig) error {
	if config.Parent == 0 || config.Bounds.Width <= 0 || config.Bounds.Height <= 0 || config.InvokeSync == nil {
		return newBrowserError(ErrStartFailed, "browser_host_invalid", "网页宿主配置无效", nil)
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	if m.host != nil && m.hostConfig.Parent != 0 && m.hostConfig.Parent != config.Parent {
		m.mu.Unlock()
		return newBrowserError(ErrStartFailed, "browser_host_changed", "网页宿主已变化，请重启浏览器", nil)
	}
	m.hostConfig = config
	host := m.host
	m.mu.Unlock()
	if host != nil {
		if err := host.SetBounds(webview2poc.Rect{X: config.Bounds.X, Y: config.Bounds.Y, Width: config.Bounds.Width, Height: config.Bounds.Height}); err != nil {
			return wrapRuntimeError(ErrTabOperationFailed, "browser_bounds_failed", "无法同步网页显示区域", err)
		}
	}
	return nil
}

// SetVisible 控制当前活动网页的原生表面可见性。
func (m *Manager) SetVisible(visible bool) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	host := m.host
	m.mu.Unlock()
	if host == nil {
		return notRunningBrowserError()
	}
	if err := host.SetVisible(visible); err != nil {
		return wrapRuntimeError(ErrTabOperationFailed, "browser_visibility_failed", "无法切换网页显示状态", err)
	}
	return nil
}

// RefreshBounds 在主窗口移动或尺寸变化后重新同步当前 WebView2 区域。
func (m *Manager) RefreshBounds() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	host := m.host
	config := m.hostConfig
	m.mu.Unlock()
	if host == nil {
		return notRunningBrowserError()
	}
	if err := host.SetBounds(webview2poc.Rect{X: config.Bounds.X, Y: config.Bounds.Y, Width: config.Bounds.Width, Height: config.Bounds.Height}); err != nil {
		return wrapRuntimeError(ErrTabOperationFailed, "browser_bounds_failed", "无法同步网页显示区域", err)
	}
	return nil
}

// Status 返回当前状态，并在空闲时检查 WebView2 Runtime 可发现性。
func (m *Manager) Status() Status {
	m.mu.Lock()
	status := m.status
	host := m.host
	state := m.state
	m.mu.Unlock()
	if status.State == "" {
		status.State = StateStopped
	}
	if host != nil {
		runtimeStatus := host.Status()
		status.State = State(runtimeStatus.State)
		status.Connected = runtimeStatus.State == webview2poc.StateRunning
		status.Product = runtimeStatus.RuntimeVersion
		status.Message = runtimeStatus.Message
		status.UpdatedAt = runtimeStatus.UpdatedAt
		if status.State == StateRunning {
			status.Available = true
			status.Browser = "WebView2"
		}
	}
	if state == StateStopped || state == StateFailed {
		version, err := m.detectRuntime()
		if err == nil {
			status.Available = true
			status.Browser = "WebView2"
			status.Product = version
			if state == StateStopped {
				status.Message = "浏览器未启动"
			}
		} else {
			status.Available = false
			status.Browser = ""
			status.Product = ""
			if state == StateStopped {
				status.Message = "当前平台暂不支持内嵌网页，将使用系统浏览器"
			}
		}
	}
	if status.UpdatedAt.IsZero() {
		status.UpdatedAt = m.now()
	}
	return status
}

// Start 创建共享 WebView2 Environment；已有运行会话时直接返回当前状态。
func (m *Manager) Start(ctx context.Context) (Status, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	return m.startLocked(ctx)
}

func (m *Manager) startLocked(ctx context.Context) (Status, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return m.Status(), cancelledBrowserError(ctx)
	}
	m.mu.Lock()
	if m.state == StateRunning && m.host != nil {
		status := m.status
		m.mu.Unlock()
		return status, nil
	}
	if m.state == StateStarting || m.state == StateStopping {
		status := m.status
		m.mu.Unlock()
		return status, newBrowserError(ErrBusy, "browser_busy", "浏览器正在启动或停止，请稍后再试", nil)
	}
	m.state = StateStarting
	m.status = Status{State: StateStarting, Message: "正在启动 WebView2", UpdatedAt: m.now()}
	m.mu.Unlock()

	config, err := m.resolveHostConfig()
	if err != nil {
		return m.failStartLocked(ErrStartFailed, "browser_host_unavailable", "无法创建网页宿主", err)
	}
	profileDir, err := ensureProfileDir(m.profileRoot)
	if err != nil {
		return m.failStartLocked(ErrStartFailed, "browser_profile_failed", "浏览器配置目录不可用", err)
	}
	host := m.hostFactory(profileDir, m.logger)
	if host == nil {
		return m.failStartLocked(ErrStartFailed, "browser_runtime_missing", "浏览器运行时未正确创建", nil)
	}
	if err := host.Configure(webview2poc.RuntimeConfig{
		Parent:         config.Parent,
		Bounds:         webview2poc.Rect{X: config.Bounds.X, Y: config.Bounds.Y, Width: config.Bounds.Width, Height: config.Bounds.Height},
		ProfileDir:     profileDir,
		InvokeSync:     config.InvokeSync,
		PrecreatePages: 1,
	}); err != nil {
		return m.failStartLocked(ErrStartFailed, "browser_runtime_config_failed", "浏览器运行时配置失败", err)
	}
	host.SetChangeHandler(func(webview2poc.PageChange) { m.publishChange() })
	m.mu.Lock()
	m.host = host
	m.hostConfig = config
	m.mu.Unlock()

	startCtx, cancel := context.WithTimeout(ctx, m.startupTimeout)
	defer cancel()
	if err := host.StartRuntime(startCtx); err != nil {
		_ = host.Stop(context.Background())
		m.mu.Lock()
		if m.host == host {
			m.host = nil
		}
		m.mu.Unlock()
		if errors.Is(err, webview2poc.ErrUnsupported) {
			return m.failStartLocked(ErrUnavailable, "browser_unsupported", "当前平台暂不支持内嵌网页，将使用系统浏览器", err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return m.failStartLocked(ErrStartTimeout, "browser_start_timeout", "等待网页运行时启动超时", err)
		}
		if errors.Is(err, context.Canceled) {
			return m.failStartLocked(ErrCancelled, "browser_cancelled", "浏览器启动已取消", err)
		}
		return m.failStartLocked(ErrStartFailed, "browser_start_failed", "无法启动内嵌网页", err)
	}

	runtimeStatus := host.Status()
	m.mu.Lock()
	m.state = StateRunning
	m.status = Status{
		State:     StateRunning,
		Available: true,
		Browser:   "WebView2",
		Connected: true,
		Product:   runtimeStatus.RuntimeVersion,
		Message:   "内嵌网页已就绪",
		UpdatedAt: m.now(),
	}
	status := m.status
	m.mu.Unlock()
	m.publishChange()
	return status, nil
}

func (m *Manager) failStartLocked(kind error, code, message string, cause error) (Status, error) {
	m.mu.Lock()
	m.state = StateFailed
	m.status = Status{State: StateFailed, Message: message, UpdatedAt: m.now()}
	m.mu.Unlock()
	m.publishChange()
	return m.Status(), newBrowserError(kind, code, message, cause)
}

func (m *Manager) resolveHostConfig() (HostConfig, error) {
	m.mu.Lock()
	if m.hostConfig.Parent != 0 && m.hostConfig.InvokeSync != nil {
		config := m.hostConfig
		m.mu.Unlock()
		return config, nil
	}
	provider := m.hostProvider
	m.mu.Unlock()
	if provider == nil {
		return HostConfig{}, errors.New("browser host provider is not configured")
	}
	config, err := provider()
	if err != nil {
		return HostConfig{}, err
	}
	if config.Parent == 0 || config.Bounds.Width <= 0 || config.Bounds.Height <= 0 || config.InvokeSync == nil {
		return HostConfig{}, newBrowserError(ErrStartFailed, "browser_host_invalid", "网页宿主配置无效", nil)
	}
	m.mu.Lock()
	m.hostConfig = config
	m.mu.Unlock()
	return config, nil
}

// Stop 关闭全部 WebView2 Controller 与共享 Environment；重复调用安全。
func (m *Manager) Stop(ctx context.Context) (Status, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	if m.state == StateStopped && m.host == nil {
		status := m.status
		m.mu.Unlock()
		return status, nil
	}
	m.state = StateStopping
	m.status.State = StateStopping
	m.status.Connected = false
	m.status.Message = "正在停止内嵌网页"
	m.status.UpdatedAt = m.now()
	host := m.host
	m.mu.Unlock()

	var stopErr error
	if host != nil {
		stopErr = host.Stop(ctx)
	}
	m.mu.Lock()
	m.host = nil
	m.state = StateStopped
	m.status = Status{
		State:     StateStopped,
		Available: m.status.Available,
		Browser:   m.status.Browser,
		Message:   "内嵌网页已停止",
		UpdatedAt: m.now(),
	}
	status := m.status
	m.mu.Unlock()
	m.publishChange()
	if stopErr != nil {
		return status, wrapRuntimeError(ErrStopFailed, "browser_stop_failed", "无法停止内嵌网页", stopErr)
	}
	return status, nil
}

// Workspace 返回当前生命周期与标签页摘要。
func (m *Manager) Workspace(ctx context.Context) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, cancelledBrowserError(ctx)
	}
	return m.snapshot(), nil
}

// OpenTab 创建并激活一个受管标签页；浏览器未运行时先完成启动链路。
func (m *Manager) OpenTab(ctx context.Context, rawURL string) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	pageURL, err := normalizePageURL(rawURL)
	if err != nil {
		return m.snapshot(), err
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if _, err := m.startLocked(ctx); err != nil {
		return m.snapshot(), err
	}
	m.mu.Lock()
	host := m.host
	m.mu.Unlock()
	if host == nil {
		return m.snapshot(), notRunningBrowserError()
	}
	if len(host.Pages()) >= maxManagedTabs {
		return m.snapshot(), newBrowserError(ErrTabLimit, "browser_tab_limit", "网页标签页过多，请先关闭部分标签页", nil)
	}
	if _, err := host.OpenPage(ctx, pageURL); err != nil {
		if errors.Is(err, webview2poc.ErrTabLimit) {
			return m.snapshot(), newBrowserError(ErrTabLimit, "browser_tab_limit", "网页标签页过多，请先关闭部分标签页", nil)
		}
		return m.snapshot(), wrapRuntimeError(ErrTabOperationFailed, "browser_tab_create_failed", "无法创建网页标签页", err)
	}
	m.publishChange()
	return m.snapshot(), nil
}

// ActivateTab 将指定受管标签页设为当前标签。
func (m *Manager) ActivateTab(ctx context.Context, tabID string) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	host := m.host
	running := m.state == StateRunning
	m.mu.Unlock()
	if !running || host == nil {
		return m.snapshot(), notRunningBrowserError()
	}
	if err := host.ActivatePage(ctx, strings.TrimSpace(tabID)); err != nil {
		return m.snapshot(), wrapRuntimeError(ErrTabOperationFailed, "browser_tab_activate_failed", "无法切换网页标签页", err)
	}
	m.publishChange()
	return m.snapshot(), nil
}

// CloseTab 关闭指定标签页；关闭当前标签后自动选择相邻标签。
func (m *Manager) CloseTab(ctx context.Context, tabID string) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	host := m.host
	running := m.state == StateRunning
	m.mu.Unlock()
	if !running || host == nil {
		return m.snapshot(), notRunningBrowserError()
	}
	if err := host.ClosePage(ctx, strings.TrimSpace(tabID)); err != nil {
		return m.snapshot(), wrapRuntimeError(ErrTabOperationFailed, "browser_tab_close_failed", "无法关闭网页标签页", err)
	}
	m.publishChange()
	return m.snapshot(), nil
}

// Navigate 在当前标签页打开新的 HTTP 或 HTTPS 地址。
func (m *Manager) Navigate(ctx context.Context, tabID, rawURL string) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	pageURL, err := normalizePageURL(rawURL)
	if err != nil {
		return m.snapshot(), err
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	host := m.host
	running := m.state == StateRunning
	m.mu.Unlock()
	if !running || host == nil {
		return m.snapshot(), notRunningBrowserError()
	}
	if err := host.NavigatePage(ctx, strings.TrimSpace(tabID), pageURL); err != nil {
		return m.snapshot(), wrapRuntimeError(ErrNavigationFailed, "browser_navigate_failed", "无法打开该网页", err)
	}
	m.publishChange()
	return m.snapshot(), nil
}

// Reload 重新加载当前标签页。
func (m *Manager) Reload(ctx context.Context, tabID string) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	host := m.host
	running := m.state == StateRunning
	m.mu.Unlock()
	if !running || host == nil {
		return m.snapshot(), notRunningBrowserError()
	}
	if err := host.ReloadPage(ctx, strings.TrimSpace(tabID)); err != nil {
		return m.snapshot(), wrapRuntimeError(ErrNavigationFailed, "browser_reload_failed", "无法刷新当前网页", err)
	}
	m.publishChange()
	return m.snapshot(), nil
}

// GoBack 导航到当前标签页历史中的上一条记录。
func (m *Manager) GoBack(ctx context.Context, tabID string) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	host := m.host
	running := m.state == StateRunning
	m.mu.Unlock()
	if !running || host == nil {
		return m.snapshot(), notRunningBrowserError()
	}
	if err := host.GoBackPage(ctx, strings.TrimSpace(tabID)); err != nil {
		return m.snapshot(), wrapRuntimeError(ErrNavigationFailed, "browser_back_failed", "无法返回上一个网页", err)
	}
	m.publishChange()
	return m.snapshot(), nil
}

// SetZoomFactor 调整指定标签页的网页内容比例；导航和标签切换不重置该比例。
func (m *Manager) SetZoomFactor(ctx context.Context, tabID string, zoomFactor float64) (Snapshot, error) {
	if err := validateTabZoomFactor(zoomFactor); err != nil {
		return m.snapshot(), err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return m.snapshot(), cancelledBrowserError(ctx)
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	host := m.host
	running := m.state == StateRunning
	m.mu.Unlock()
	if !running || host == nil {
		return m.snapshot(), notRunningBrowserError()
	}
	err := host.SetPageZoomFactor(ctx, strings.TrimSpace(tabID), zoomFactor)
	m.publishChange()
	if err != nil {
		return m.snapshot(), wrapRuntimeError(ErrTabOperationFailed, "browser_zoom_failed", "无法调整网页比例", err)
	}
	return m.snapshot(), nil
}

// SetChangeHandler 注册浏览器摘要变更回调；页面内容不进入回调。
func (m *Manager) SetChangeHandler(handler func(Snapshot)) {
	m.mu.Lock()
	m.onChange = handler
	m.mu.Unlock()
}

func (m *Manager) publishChange() {
	m.mu.Lock()
	m.revision++
	snapshot := m.snapshotLocked()
	handler := m.onChange
	m.mu.Unlock()
	if handler != nil {
		handler(snapshot)
	}
}

func wrapRuntimeError(kind error, code, message string, err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, webview2poc.ErrPageNotFound):
		kind = ErrTabNotFound
		code = "browser_tab_not_found"
		message = "网页标签页不存在或已关闭"
	case errors.Is(err, webview2poc.ErrInvalidURL):
		kind = ErrInvalidURL
		code = "browser_url_rejected"
		message = "仅支持打开 HTTP 或 HTTPS 网页"
	case errors.Is(err, webview2poc.ErrInvalidZoomFactor):
		kind = ErrInvalidZoomFactor
		code = "browser_zoom_invalid"
		message = "网页比例需在 25% 到 500% 之间"
	case errors.Is(err, webview2poc.ErrNotRunning):
		kind = ErrNotRunning
		code = "browser_not_running"
		message = "内嵌网页尚未启动"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		kind = ErrCancelled
		code = "browser_cancelled"
		message = "网页操作已取消"
	}
	return newBrowserError(kind, code, message, fmt.Errorf("%s: %w", message, err))
}
