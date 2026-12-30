package app

import (
	"context"
	"errors"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
	"go.uber.org/zap"

	"walle-agent/internal/browser"
	"walle-agent/internal/services"
	"walle-agent/internal/storage"
)

type browserSurfaceScreenRect struct {
	X      int
	Y      int
	Width  int
	Height int
}

type browserSurfaceGeometryFunc func(services.BrowserSurfaceRectDTO) (uintptr, browserSurfaceScreenRect, error)

// browserSurfaceController 只管理 Walle 自有原生表面与几何；WebView2 Controller 由 browser.Manager 直接以该表面为父窗口创建。
type browserSurfaceController struct {
	browser  *browser.Manager
	geometry browserSurfaceGeometryFunc
	logger   *zap.Logger
	onUI     func(func())

	mu         sync.Mutex
	state      services.BrowserSurfaceDTO
	lastRect   services.BrowserSurfaceRectDTO
	surface    uintptr
	attached   bool
	visible    bool
	cancelBind func()
}

func newBrowserSurfaceController(source *browser.Manager, geometry browserSurfaceGeometryFunc, logger *zap.Logger) *browserSurfaceController {
	if logger == nil {
		logger = zap.NewNop()
	}
	controller := &browserSurfaceController{
		browser:  source,
		geometry: geometry,
		logger:   logger,
		onUI:     application.InvokeSync,
		state: services.BrowserSurfaceDTO{
			State: "detached", Supported: browserSurfaceSupported(), Message: "侧边栏网页尚未打开",
		},
	}
	if !browserSurfaceSupported() {
		controller.state.State = "unsupported"
		controller.state.Message = "当前平台暂不支持内嵌网页，聊天链接将在系统浏览器打开"
	}
	if source != nil {
		source.SetHostProvider(controller.EnsureHost)
	}
	return controller
}

// EnsureHost lazily creates the hidden native surface used by every WebView2 tab.
func (c *browserSurfaceController) EnsureHost() (browser.HostConfig, error) {
	if !browserSurfaceSupported() {
		return browser.HostConfig{}, errors.New("browser surface unsupported")
	}
	if c.geometry == nil {
		return browser.HostConfig{}, errors.New("browser surface geometry unavailable")
	}

	c.mu.Lock()
	surface := c.surface
	rect := c.lastRect
	c.mu.Unlock()
	if !validBrowserSurfaceRect(rect) {
		rect = defaultBrowserSurfaceRect()
	}

	owner, screenRect, err := c.geometry(rect)
	if err != nil {
		return browser.HostConfig{}, err
	}
	if surface == 0 {
		var (
			created   uintptr
			createErr error
		)
		c.onUI(func() {
			created, createErr = createBrowserSurfaceWindow(owner, screenRect)
			if createErr != nil {
				if created != 0 {
					_ = destroyBrowserSurfaceWindow(created)
					created = 0
				}
				return
			}
			if createErr = setBrowserSurfaceVisible(created, false); createErr != nil {
				_ = destroyBrowserSurfaceWindow(created)
				created = 0
			}
		})
		if createErr != nil {
			return browser.HostConfig{}, createErr
		}

		c.mu.Lock()
		if c.surface == 0 {
			c.surface = created
			surface = created
			c.mu.Unlock()
		} else {
			surface = c.surface
			c.mu.Unlock()
			c.onUI(func() { _ = destroyBrowserSurfaceWindow(created) })
		}
	}

	return browser.HostConfig{
		Parent:     surface,
		Bounds:     browser.SurfaceRect{Width: screenRect.Width, Height: screenRect.Height},
		InvokeSync: application.InvokeSync,
	}, nil
}

// AttachSurface 创建或更新原生表面，并启动/显示 WebView2；重复调用只更新几何和可见性。
func (c *browserSurfaceController) AttachSurface(ctx context.Context, rect services.BrowserSurfaceRectDTO) (services.BrowserSurfaceDTO, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !browserSurfaceSupported() {
		c.mu.Lock()
		c.state = services.BrowserSurfaceDTO{State: "unsupported", Supported: false, Message: "当前平台暂不支持内嵌网页，聊天链接将在系统浏览器打开"}
		state := c.state
		c.mu.Unlock()
		return state, nil
	}
	if err := ctx.Err(); err != nil {
		return c.currentState(), err
	}
	if c.browser == nil || c.geometry == nil {
		return c.fail("browser_surface_unavailable", errors.New("surface dependencies unavailable"))
	}

	config, err := c.EnsureHost()
	if err != nil {
		return c.fail("browser_surface_create_failed", err)
	}
	owner, screenRect, err := c.geometry(rect)
	if err != nil || owner == 0 {
		if err == nil {
			err = errors.New("host window missing")
		}
		return c.fail("browser_surface_geometry_failed", err)
	}
	var updateErr error
	c.onUI(func() { updateErr = updateBrowserSurfaceWindow(config.Parent, screenRect) })
	if updateErr != nil {
		return c.fail("browser_surface_update_failed", updateErr)
	}

	c.mu.Lock()
	c.lastRect = rect
	c.mu.Unlock()
	config.Bounds = browser.SurfaceRect{Width: screenRect.Width, Height: screenRect.Height}
	if err := c.browser.ConfigureHost(config); err != nil {
		return c.fail("browser_surface_configure_failed", err)
	}
	if c.browser.Status().State != browser.StateRunning {
		if _, err := c.browser.Start(ctx); err != nil {
			return c.fail("browser_surface_start_failed", err)
		}
	}
	var showErr error
	c.onUI(func() { showErr = setBrowserSurfaceVisible(config.Parent, true) })
	if showErr != nil {
		return c.fail("browser_surface_show_failed", showErr)
	}
	if err := c.browser.SetVisible(true); err != nil {
		return c.fail("browser_surface_webview_show_failed", err)
	}

	c.mu.Lock()
	c.attached = true
	c.visible = true
	c.state = services.BrowserSurfaceDTO{State: "attached", Supported: true, Attached: true, Visible: true, Message: "网页已在右侧打开"}
	state := c.state
	c.mu.Unlock()
	return state, nil
}

// SetSurfaceVisible 在保留 WebView2 Controller 的前提下显示或隐藏原生表面。
func (c *browserSurfaceController) SetSurfaceVisible(ctx context.Context, visible bool) (services.BrowserSurfaceDTO, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	attached := c.attached
	surface := c.surface
	c.mu.Unlock()
	if !attached {
		c.mu.Lock()
		c.visible = false
		c.state.Visible = false
		state := c.state
		c.mu.Unlock()
		return state, nil
	}
	if err := ctx.Err(); err != nil {
		return c.currentState(), err
	}

	var visibilityErr error
	c.onUI(func() { visibilityErr = setBrowserSurfaceVisible(surface, visible) })
	if visibilityErr != nil {
		return c.fail("browser_surface_visibility_failed", visibilityErr)
	}
	if c.browser != nil {
		if err := c.browser.SetVisible(visible); err != nil {
			return c.fail("browser_surface_webview_visibility_failed", err)
		}
	}

	c.mu.Lock()
	c.visible = visible
	c.state.Visible = visible
	if visible {
		c.state.Message = "网页已在右侧打开"
	} else {
		c.state.Message = "网页已暂时隐藏"
	}
	state := c.state
	c.mu.Unlock()
	return state, nil
}

// DetachSurface 只隐藏表面；Controller 由 BrowserService.Stop 统一关闭，避免先销毁父窗口。
func (c *browserSurfaceController) DetachSurface(ctx context.Context) (services.BrowserSurfaceDTO, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	attached := c.attached
	surface := c.surface
	c.mu.Unlock()
	if attached {
		if err := ctx.Err(); err != nil {
			return c.currentState(), err
		}
		var hideErr error
		c.onUI(func() { hideErr = setBrowserSurfaceVisible(surface, false) })
		if hideErr != nil {
			return c.fail("browser_surface_hide_failed", hideErr)
		}
		if c.browser != nil {
			if err := c.browser.SetVisible(false); err != nil {
				return c.fail("browser_surface_webview_hide_failed", err)
			}
		}
	}

	c.mu.Lock()
	c.attached = false
	c.visible = false
	c.state = services.BrowserSurfaceDTO{State: "detached", Supported: browserSurfaceSupported(), Message: "侧边栏网页已隐藏"}
	if !c.state.Supported {
		c.state.State = "unsupported"
		c.state.Message = "当前平台暂不支持内嵌网页，聊天链接将在系统浏览器打开"
	}
	state := c.state
	c.mu.Unlock()
	return state, nil
}

// DestroyHost 在浏览器 Controller 全部关闭后回收原生表面。
func (c *browserSurfaceController) DestroyHost() {
	c.mu.Lock()
	surface := c.surface
	c.surface = 0
	c.attached = false
	c.visible = false
	c.mu.Unlock()
	if surface != 0 {
		c.onUI(func() { _ = destroyBrowserSurfaceWindow(surface) })
	}
}

// Refresh 在主窗口移动或尺寸变化后重新定位原生表面；事件可能在 UI 线程触发，因此异步结算几何。
func (c *browserSurfaceController) Refresh() {
	c.mu.Lock()
	if !c.attached || c.surface == 0 {
		c.mu.Unlock()
		return
	}
	surface := c.surface
	rect := c.lastRect
	c.mu.Unlock()
	go func() {
		_, screenRect, err := c.geometry(rect)
		if err != nil {
			c.logger.Warn("browser.surface_refresh_failed", zap.String("error", storage.DiagnosticErrorText(err)))
			return
		}
		c.mu.Lock()
		current := c.surface
		c.mu.Unlock()
		if current != surface {
			return
		}
		var updateErr error
		c.onUI(func() { updateErr = updateBrowserSurfaceWindow(surface, screenRect) })
		if updateErr != nil {
			c.logger.Warn("browser.surface_refresh_failed", zap.String("error", storage.DiagnosticErrorText(updateErr)))
		}
		if c.browser != nil {
			if err := c.browser.RefreshBounds(); err != nil {
				c.logger.Warn("browser.surface_refresh_failed", zap.String("error", storage.DiagnosticErrorText(err)))
			}
		}
	}()
}

// BindWindow 绑定主窗口移动和尺寸事件；非 Windows 平台为空实现。
func (c *browserSurfaceController) BindWindow(window *application.WebviewWindow) {
	if c == nil || window == nil {
		return
	}
	c.mu.Lock()
	c.cancelBind = bindBrowserSurfaceWindow(window, c.Refresh)
	c.mu.Unlock()
}

// UnbindWindow 解除主窗口事件，避免停机后继续访问原生表面。
func (c *browserSurfaceController) UnbindWindow() {
	if c == nil {
		return
	}
	c.mu.Lock()
	cancelBind := c.cancelBind
	c.cancelBind = nil
	c.mu.Unlock()
	if cancelBind != nil {
		cancelBind()
	}
}

func (c *browserSurfaceController) currentState() services.BrowserSurfaceDTO {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

func (c *browserSurfaceController) fail(code string, cause error) (services.BrowserSurfaceDTO, error) {
	c.mu.Lock()
	c.state = services.BrowserSurfaceDTO{
		State: "failed", Supported: browserSurfaceSupported(), Attached: c.attached, Visible: c.visible,
		Message: "无法在侧边栏显示网页，已保留快照与正文阅读",
	}
	state := c.state
	c.mu.Unlock()
	c.logger.Warn(code,
		zap.String("error", storage.DiagnosticErrorText(cause)),
		zap.Strings("error_chain", storage.DiagnosticErrorChain(cause, 6)))
	return state, errors.New("browser surface operation failed")
}

func validBrowserSurfaceRect(rect services.BrowserSurfaceRectDTO) bool {
	return rect.Width > 0 && rect.Height > 0 && rect.ViewportWidth > 0 && rect.ViewportHeight > 0
}

func defaultBrowserSurfaceRect() services.BrowserSurfaceRectDTO {
	return services.BrowserSurfaceRectDTO{Width: 1, Height: 1, ViewportWidth: 1, ViewportHeight: 1}
}

var _ services.BrowserSurfaceController = (*browserSurfaceController)(nil)
