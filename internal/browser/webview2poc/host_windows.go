//go:build windows

package webview2poc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/webviewloader"
	"go.uber.org/zap"
	"golang.org/x/sys/windows"
)

const (
	startTimeout = 20 * time.Second
	maxPageText  = 60_000
	maxPageDOM   = 120_000
)

type pageEvent struct {
	removeIndex int
	token       int64
	handler     *comHandler
}

type webPage struct {
	host *Host
	id   string

	mu                   sync.Mutex
	navMu                sync.Mutex
	opMu                 sync.RWMutex
	controller           *comObject
	webview              *comObject
	controllerHandler    *controllerHandler
	controllerHandlerCOM *comHandler
	childWindow          uintptr
	events               []pageEvent
	pending              map[*comHandler]*asyncResult
	navWait              chan navigationResult
	ready                chan error
	trustedNavigation    bool
	closed               bool
	visible              bool
	loading              bool
	canGoBack            bool
	url                  string
	title                string
	errorCode            string
	message              string
	updatedAt            time.Time
}

// Host 持有一个共享 WebView2 Environment 和多个受管 Controller；所有 COM 调用由 UI 调度器串行执行。
type Host struct {
	logger *zap.Logger

	startMu     sync.Mutex
	lifecycleMu sync.Mutex

	mu             sync.Mutex
	config         RuntimeConfig
	invokeSync     func(func())
	state          State
	status         Status
	visible        bool
	profileDir     string
	ownsProfile    bool
	runtimeVersion string
	startDuration  time.Duration
	env            *comObject
	envHandler     *environmentHandler
	pages          map[string]*webPage
	// pool 仅保存启动时预创建的空白 Controller；关闭标签时始终真正释放 Controller。
	pool          []*webPage
	pageOrder     []string
	activePageID  string
	nextPageID    uint64
	revision      uint64
	changeHandler ChangeHandler
	childWindows  map[uintptr]struct{}
	generation    uint64
	closing       bool
}

// DetectRuntime 返回已安装的 WebView2 Runtime 版本；非 Windows 平台返回 ErrUnsupported。
func DetectRuntime() (string, error) {
	return webviewloader.GetAvailableCoreWebView2BrowserVersionString("")
}

// NewHost 创建尚未启动的多标签 WebView2 宿主。
func NewHost(_ string, logger *zap.Logger) *Host {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Host{
		logger:       logger,
		state:        StateStopped,
		status:       Status{State: StateStopped, Message: "WebView2 原型未启动", UpdatedAt: time.Now()},
		pages:        make(map[string]*webPage),
		childWindows: make(map[uintptr]struct{}),
	}
}

// Configure 配置原生父窗口、显示区域、UI 调度器和持久 profile 目录；运行时启动后不可更改。
func (h *Host) Configure(config RuntimeConfig) error {
	if config.Parent == 0 {
		return errors.New("WebView2 父窗口无效")
	}
	if !validRect(config.Bounds) {
		return errors.New("WebView2 显示区域无效")
	}
	if config.InvokeSync == nil {
		return errors.New("WebView2 UI 调度器未配置")
	}
	if config.ProfileDir != "" {
		config.ProfileDir = filepath.Clean(config.ProfileDir)
	}

	h.startMu.Lock()
	defer h.startMu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	switch h.state {
	case StateRunning, StateStarting, StateStopping:
		return ErrBusy
	}
	h.config = config
	h.invokeSync = config.InvokeSync
	return nil
}

// StartRuntime 创建共享 Environment；不自动创建标签页，正式调用方可在就绪后按需 OpenPage。
func (h *Host) StartRuntime(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	h.startMu.Lock()
	defer h.startMu.Unlock()
	h.mu.Lock()
	switch h.state {
	case StateRunning:
		h.mu.Unlock()
		return nil
	case StateStarting, StateStopping:
		h.mu.Unlock()
		return ErrBusy
	}
	if h.config.Parent == 0 || !validRect(h.config.Bounds) || h.invokeSync == nil {
		h.mu.Unlock()
		return errors.New("WebView2 运行时尚未正确配置")
	}
	h.state = StateStarting
	h.status = Status{State: StateStarting, Message: "正在创建共享 WebView2 Environment", UpdatedAt: time.Now()}
	h.visible = false
	h.closing = false
	h.generation++
	generation := h.generation
	config := h.config
	h.mu.Unlock()

	startedAt := time.Now()
	profileDir, ownsProfile, err := prepareProfileDir(config.ProfileDir)
	if err != nil {
		return h.failStart("webview2_profile_failed", fmt.Errorf("创建 WebView2 配置目录: %w", err))
	}
	h.mu.Lock()
	h.profileDir = profileDir
	h.ownsProfile = ownsProfile
	h.mu.Unlock()

	precreate := config.PrecreatePages
	if precreate < 0 {
		precreate = 0
	}
	if precreate > MaxManagedPages {
		precreate = MaxManagedPages
	}
	pendingPages := make([]*webPage, 0, precreate)
	for index := 0; index < precreate; index++ {
		h.mu.Lock()
		h.nextPageID++
		pageID := fmt.Sprintf("webview-%d", h.nextPageID)
		h.mu.Unlock()
		pendingPages = append(pendingPages, &webPage{
			host:      h,
			id:        pageID,
			pending:   make(map[*comHandler]*asyncResult),
			ready:     make(chan error, 1),
			url:       "about:blank",
			updatedAt: time.Now(),
		})
		page := pendingPages[len(pendingPages)-1]
		controllerHandler := &controllerHandler{host: h, page: page, ready: page.ready, generation: generation}
		controllerHandlerCOM := newCOMHandler(func(_, errorCode, controller uintptr) uintptr {
			controllerHandler.handle(uintptr(errorCode), (*comObject)(pointerFromUintptr(controller)))
			return 0
		})
		page.controllerHandler = controllerHandler
		page.controllerHandlerCOM = controllerHandlerCOM
	}

	ready := make(chan error, 1)
	envHandler := &environmentHandler{host: h, ready: ready, generation: generation}
	h.mu.Lock()
	h.envHandler = envHandler
	h.mu.Unlock()
	if err := h.uiCall(func() error {
		return webviewloader.CreateCoreWebView2EnvironmentWithOptions(
			envHandler,
			webviewloader.WithUserDataFolder(profileDir),
			webviewloader.WithExclusiveUserDataFolderAccess(true),
			webviewloader.WithAdditionalBrowserArguments("--no-first-run --disable-sync --remote-debugging-port=0"),
		)
	}); err != nil {
		return h.failStart("webview2_environment_failed", fmt.Errorf("创建 WebView2 Environment: %w", err))
	}

	waitCtx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	select {
	case err := <-ready:
		if err != nil {
			return h.failStart("webview2_environment_failed", err)
		}
	case <-waitCtx.Done():
		return h.failStart("webview2_start_timeout", waitCtx.Err())
	}
	if err := ctx.Err(); err != nil {
		return h.failStart("webview2_start_cancelled", err)
	}
	for _, page := range pendingPages {
		h.mu.Lock()
		env := h.env
		parent := h.config.Parent
		valid := h.generation == generation && !h.closing && env != nil
		h.mu.Unlock()
		if !valid {
			return h.failStart("webview2_start_cancelled", ErrNotRunning)
		}
		if err := h.uiCall(func() error {
			return env.createController(parent, page.controllerHandlerCOM)
		}); err != nil {
			_ = h.uiCall(func() error {
				for _, pending := range pendingPages {
					closePageOnUI(pending)
				}
				return nil
			})
			return h.failStart("webview2_controller_failed", fmt.Errorf("创建 WebView2 Controller: %w", err))
		}
		select {
		case err := <-page.ready:
			if err != nil {
				_ = h.uiCall(func() error {
					for _, pending := range pendingPages {
						closePageOnUI(pending)
					}
					return nil
				})
				return h.failStart("webview2_controller_failed", err)
			}
		case <-waitCtx.Done():
			_ = h.uiCall(func() error {
				for _, pending := range pendingPages {
					closePageOnUI(pending)
				}
				return nil
			})
			return h.failStart("webview2_start_timeout", waitCtx.Err())
		}
	}

	if err := h.uiCall(func() error {
		h.runtimeVersion = h.runtimeVersionOnUI()
		return nil
	}); err != nil {
		return h.failStart("webview2_version_failed", err)
	}

	h.mu.Lock()
	if h.generation != generation || h.closing {
		h.mu.Unlock()
		return h.failStart("webview2_start_cancelled", ErrNotRunning)
	}
	h.pool = append(h.pool, pendingPages...)
	h.state = StateRunning
	h.startDuration = time.Since(startedAt)
	h.status = Status{
		State:          StateRunning,
		Ready:          true,
		Visible:        false,
		RuntimeVersion: h.runtimeVersion,
		Message:        "WebView2 多标签运行时已就绪",
		UpdatedAt:      time.Now(),
	}
	h.mu.Unlock()
	h.publishChange(RuntimeStarted)
	return nil
}

// Start 保留单 Controller POC 入口：创建共享运行时、首个空白标签并显示。
func (h *Host) Start(ctx context.Context, parent uintptr, rect Rect, invokeSync func(func())) error {
	if h.Status().State == StateRunning {
		return nil
	}
	if err := h.Configure(RuntimeConfig{Parent: parent, Bounds: rect, InvokeSync: invokeSync, PrecreatePages: 1}); err != nil {
		return err
	}
	if err := h.StartRuntime(ctx); err != nil {
		return err
	}
	if _, err := h.OpenPage(ctx, "about:blank"); err != nil {
		_ = h.Stop(context.Background())
		return err
	}
	return h.SetVisible(true)
}

// Stop 关闭全部 Controller、释放共享 Environment，并仅删除由运行时创建的临时 profile。
func (h *Host) Stop(_ context.Context) error {
	h.startMu.Lock()
	defer h.startMu.Unlock()
	h.lifecycleMu.Lock()
	defer h.lifecycleMu.Unlock()

	h.mu.Lock()
	if h.state == StateStopped {
		h.mu.Unlock()
		return nil
	}
	h.state = StateStopping
	h.closing = true
	h.generation++
	h.status = Status{State: StateStopping, Message: "正在释放 WebView2", UpdatedAt: time.Now()}
	pages := make([]*webPage, 0, len(h.pages)+len(h.pool))
	for _, page := range h.pages {
		pages = append(pages, page)
	}
	for _, page := range h.pool {
		pages = append(pages, page)
	}
	env := h.env
	profileDir := h.profileDir
	ownsProfile := h.ownsProfile
	h.pages = make(map[string]*webPage)
	h.pool = nil
	h.pageOrder = nil
	h.activePageID = ""
	h.mu.Unlock()

	for _, page := range pages {
		page.mu.Lock()
		page.closed = true
		page.mu.Unlock()
		signalPageWaiters(page, ErrNotRunning)
		page.opMu.Lock()
	}
	if env != nil || len(pages) > 0 {
		_ = h.uiCall(func() error {
			for _, page := range pages {
				closePageOnUI(page)
			}
			if env != nil {
				env.release()
			}
			return nil
		})
	}
	for _, page := range pages {
		page.opMu.Unlock()
	}

	h.mu.Lock()
	h.env = nil
	h.envHandler = nil
	h.profileDir = ""
	h.ownsProfile = false
	h.runtimeVersion = ""
	h.startDuration = 0
	h.visible = false
	h.state = StateStopped
	h.status = Status{State: StateStopped, Message: "WebView2 多标签运行时已停止", UpdatedAt: time.Now()}
	h.mu.Unlock()

	if ownsProfile && profileDir != "" {
		if err := os.RemoveAll(profileDir); err != nil {
			h.logger.Debug("webview2_runtime.profile_cleanup_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
		}
	}
	h.publishChange(RuntimeStopped)
	return nil
}

func (h *Host) failStart(code string, cause error) error {
	h.mu.Lock()
	env := h.env
	profileDir := h.profileDir
	ownsProfile := h.ownsProfile
	h.env = nil
	h.envHandler = nil
	h.profileDir = ""
	h.ownsProfile = false
	h.generation++
	h.state = StateFailed
	h.status = Status{State: StateFailed, Message: "WebView2 多标签运行时启动失败", UpdatedAt: time.Now()}
	h.mu.Unlock()
	if env != nil {
		_ = h.uiCall(func() error {
			env.release()
			return nil
		})
	}
	if ownsProfile && profileDir != "" {
		if err := os.RemoveAll(profileDir); err != nil {
			h.logger.Debug("webview2_runtime.profile_cleanup_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
		}
	}
	h.logger.Warn(code, zap.String("error_type", fmt.Sprintf("%T", cause)))
	return cause
}

func prepareProfileDir(profileDir string) (string, bool, error) {
	if strings.TrimSpace(profileDir) == "" {
		dir, err := os.MkdirTemp("", "walle-webview2-runtime-")
		if err != nil {
			return "", false, err
		}
		return dir, true, nil
	}
	dir := filepath.Clean(profileDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", false, errors.New("WebView2 profile 路径不是独立目录")
	}
	return dir, false, nil
}

// SetBounds 更新所有受管 Controller 的显示区域。
func (h *Host) SetBounds(rect Rect) error {
	if !validRect(rect) {
		return errors.New("WebView2 显示区域无效")
	}
	h.lifecycleMu.Lock()
	defer h.lifecycleMu.Unlock()
	h.mu.Lock()
	if h.state != StateRunning {
		h.mu.Unlock()
		return ErrNotRunning
	}
	pages := make([]*webPage, 0, len(h.pages)+len(h.pool))
	for _, page := range h.pages {
		pages = append(pages, page)
	}
	for _, page := range h.pool {
		pages = append(pages, page)
	}
	h.mu.Unlock()

	winBounds := winRect{
		Left:   int32(rect.X),
		Top:    int32(rect.Y),
		Right:  int32(rect.X + rect.Width),
		Bottom: int32(rect.Y + rect.Height),
	}
	if err := h.uiCall(func() error {
		for _, page := range pages {
			page.mu.Lock()
			if page.closed || page.controller == nil {
				page.mu.Unlock()
				continue
			}
			controller := page.controller
			page.mu.Unlock()
			if _, err := controller.call(controllerPutBounds, uintptr(unsafe.Pointer(&winBounds))); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	h.mu.Lock()
	h.config.Bounds = rect
	h.status.UpdatedAt = time.Now()
	h.mu.Unlock()
	return nil
}

// SetVisible 同时切换活动 Controller 及其原生子窗口，避免仅隐藏一侧造成空白或残影。
func (h *Host) SetVisible(visible bool) error {
	h.lifecycleMu.Lock()
	defer h.lifecycleMu.Unlock()
	h.mu.Lock()
	if h.state != StateRunning {
		h.mu.Unlock()
		return ErrNotRunning
	}
	page := h.pages[h.activePageID]
	h.mu.Unlock()
	if page != nil {
		if err := h.uiCall(func() error { return setPageVisibilityOnUI(page, visible) }); err != nil {
			return err
		}
	}
	h.mu.Lock()
	h.visible = visible
	if page != nil {
		page.mu.Lock()
		page.visible = visible
		page.updatedAt = time.Now()
		page.mu.Unlock()
	}
	h.status.Visible = visible && page != nil
	h.status.UpdatedAt = time.Now()
	h.mu.Unlock()
	h.publishChange(PageUpdated)
	return nil
}

func setPageVisibilityOnUI(page *webPage, visible bool) error {
	page.mu.Lock()
	if page.closed || page.controller == nil {
		page.mu.Unlock()
		return ErrPageNotFound
	}
	controller := page.controller
	childWindow := page.childWindow
	page.mu.Unlock()
	if _, err := controller.call(controllerPutIsVisible, boolValue(visible)); err != nil {
		return err
	}
	showChildWindow(childWindow, visible)
	return nil
}

// Pages 返回按创建顺序排列的标签页摘要。
func (h *Host) Pages() []PageInfo {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.pagesLocked()
}

func (h *Host) pagesLocked() []PageInfo {
	pages := make([]PageInfo, 0, len(h.pageOrder))
	for _, id := range h.pageOrder {
		page := h.pages[id]
		if page == nil {
			continue
		}
		page.mu.Lock()
		pages = append(pages, PageInfo{
			ID:        page.id,
			Title:     page.title,
			URL:       page.url,
			Loading:   page.loading,
			CanGoBack: page.canGoBack,
			Active:    h.activePageID == page.id,
			Visible:   h.activePageID == page.id && h.visible && page.visible,
			ErrorCode: page.errorCode,
			Message:   page.message,
			UpdatedAt: page.updatedAt,
		})
		page.mu.Unlock()
	}
	return pages
}

// SetChangeHandler 设置标签页摘要变化回调；传 nil 可取消订阅。
func (h *Host) SetChangeHandler(handler ChangeHandler) {
	h.mu.Lock()
	h.changeHandler = handler
	h.mu.Unlock()
}

// OpenPage 创建独立 Controller、导航到指定地址并激活新标签。
func (h *Host) OpenPage(ctx context.Context, rawURL string) (string, error) {
	if err := validatePageURL(rawURL); err != nil {
		return "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	h.lifecycleMu.Lock()
	defer h.lifecycleMu.Unlock()

	h.mu.Lock()
	if h.state != StateRunning || h.env == nil {
		h.mu.Unlock()
		return "", ErrNotRunning
	}
	if len(h.pages)+len(h.pool) >= MaxManagedPages {
		h.mu.Unlock()
		return "", ErrTabLimit
	}
	if len(h.pool) > 0 {
		page := h.pool[0]
		h.pool = h.pool[1:]
		h.pages[page.id] = page
		h.pageOrder = append(h.pageOrder, page.id)
		h.mu.Unlock()
		page.mu.Lock()
		page.closed = false
		page.visible = false
		page.loading = false
		page.canGoBack = false
		page.url = "about:blank"
		page.title = ""
		page.errorCode = ""
		page.message = ""
		page.updatedAt = time.Now()
		page.mu.Unlock()
		h.publishChange(PageOpened)
		if !strings.EqualFold(strings.TrimSpace(rawURL), "about:blank") {
			if err := h.navigatePageURL(ctx, page, strings.TrimSpace(rawURL)); err != nil {
				_ = h.closePageInternal(page.id)
				return "", err
			}
		}
		if err := h.activatePageInternal(page); err != nil {
			_ = h.closePageInternal(page.id)
			return "", err
		}
		return page.id, nil
	}
	env := h.env
	parent := h.config.Parent
	generation := h.generation
	h.nextPageID++
	pageID := fmt.Sprintf("webview-%d", h.nextPageID)
	h.mu.Unlock()

	page := &webPage{
		host:      h,
		id:        pageID,
		pending:   make(map[*comHandler]*asyncResult),
		url:       "about:blank",
		updatedAt: time.Now(),
	}
	ready := make(chan error, 1)
	controllerHandler := &controllerHandler{host: h, page: page, ready: ready, generation: generation}
	controllerHandlerCOM := newCOMHandler(func(_, errorCode, controller uintptr) uintptr {
		controllerHandler.handle(uintptr(errorCode), (*comObject)(pointerFromUintptr(controller)))
		return 0
	})
	page.controllerHandler = controllerHandler
	page.controllerHandlerCOM = controllerHandlerCOM

	if err := h.uiCall(func() error {
		return env.createController(parent, controllerHandlerCOM)
	}); err != nil {
		page.mu.Lock()
		page.closed = true
		page.mu.Unlock()
		return "", fmt.Errorf("创建 WebView2 Controller: %w", err)
	}

	waitCtx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	select {
	case err := <-ready:
		if err != nil {
			return "", err
		}
	case <-waitCtx.Done():
		page.mu.Lock()
		page.closed = true
		page.mu.Unlock()
		_ = h.uiCall(func() error {
			closePageOnUI(page)
			return nil
		})
		return "", waitCtx.Err()
	}

	h.mu.Lock()
	if h.generation != generation || h.closing || h.state != StateRunning {
		h.mu.Unlock()
		_ = h.uiCall(func() error {
			closePageOnUI(page)
			return nil
		})
		return "", ErrNotRunning
	}
	h.pages[pageID] = page
	h.pageOrder = append(h.pageOrder, pageID)
	h.mu.Unlock()
	h.publishChange(PageOpened)

	if !strings.EqualFold(strings.TrimSpace(rawURL), "about:blank") {
		if err := h.navigatePageURL(ctx, page, strings.TrimSpace(rawURL)); err != nil {
			_ = h.closePageInternal(pageID)
			return "", err
		}
	}
	if err := h.activatePageInternal(page); err != nil {
		_ = h.closePageInternal(pageID)
		return "", err
	}
	return pageID, nil
}

// ActivatePage 串行切换活动 Controller，并同步切换对应原生子窗口。
func (h *Host) ActivatePage(ctx context.Context, pageID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	h.lifecycleMu.Lock()
	defer h.lifecycleMu.Unlock()
	h.mu.Lock()
	if h.state != StateRunning {
		h.mu.Unlock()
		return ErrNotRunning
	}
	page := h.pages[pageID]
	h.mu.Unlock()
	if page == nil {
		return ErrPageNotFound
	}
	return h.activatePageInternal(page)
}

func (h *Host) activatePageInternal(page *webPage) error {
	h.mu.Lock()
	oldID := h.activePageID
	oldPage := h.pages[oldID]
	visible := h.visible
	h.mu.Unlock()

	if err := h.uiCall(func() error {
		if oldPage != nil && oldPage != page {
			if err := setPageVisibilityOnUI(oldPage, false); err != nil && !errors.Is(err, ErrPageNotFound) {
				return err
			}
		}
		if err := setPageVisibilityOnUI(page, visible); err != nil {
			if oldPage != nil && oldPage != page {
				_ = setPageVisibilityOnUI(oldPage, visible)
			}
			return err
		}
		return nil
	}); err != nil {
		return err
	}

	h.mu.Lock()
	if oldPage != nil && oldPage != page {
		oldPage.mu.Lock()
		oldPage.visible = false
		oldPage.updatedAt = time.Now()
		oldPage.mu.Unlock()
	}
	page.mu.Lock()
	page.visible = visible
	page.updatedAt = time.Now()
	url := page.url
	title := page.title
	page.mu.Unlock()
	h.activePageID = page.id
	h.status.URL = url
	h.status.Title = title
	h.status.Visible = visible
	h.status.UpdatedAt = time.Now()
	h.mu.Unlock()
	h.publishChange(PageActivated)
	return nil
}

// ClosePage 关闭指定标签；活动标签关闭后按创建顺序选择相邻标签。
func (h *Host) ClosePage(ctx context.Context, pageID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	h.lifecycleMu.Lock()
	defer h.lifecycleMu.Unlock()
	return h.closePageInternal(pageID)
}

func (h *Host) closePageInternal(pageID string) error {
	h.mu.Lock()
	if h.state != StateRunning {
		h.mu.Unlock()
		return ErrNotRunning
	}
	page := h.pages[pageID]
	if page == nil {
		h.mu.Unlock()
		return ErrPageNotFound
	}
	index := -1
	for i, id := range h.pageOrder {
		if id == pageID {
			index = i
			break
		}
	}
	if index < 0 {
		h.mu.Unlock()
		return ErrPageNotFound
	}
	wasActive := h.activePageID == pageID
	var next *webPage
	if wasActive {
		if index > 0 {
			next = h.pages[h.pageOrder[index-1]]
		}
		if next == nil && index+1 < len(h.pageOrder) {
			next = h.pages[h.pageOrder[index+1]]
		}
		if next == nil && len(h.pageOrder) > 1 {
			for _, id := range h.pageOrder {
				if id != pageID && h.pages[id] != nil {
					next = h.pages[id]
					break
				}
			}
		}
	}
	delete(h.pages, pageID)
	h.pageOrder = append(h.pageOrder[:index], h.pageOrder[index+1:]...)
	visible := h.visible
	h.mu.Unlock()

	signalPageWaiters(page, ErrNotRunning)
	page.opMu.Lock()
	defer page.opMu.Unlock()
	uiErr := h.uiCall(func() error {
		var firstErr error
		if err := setPageVisibilityOnUI(page, false); err != nil && !errors.Is(err, ErrPageNotFound) {
			firstErr = err
		}
		closePageOnUI(page)
		if wasActive && next != nil {
			if err := setPageVisibilityOnUI(next, visible); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	})
	h.mu.Lock()
	if wasActive {
		h.activePageID = ""
		h.status.URL = ""
		h.status.Title = ""
		h.status.Visible = false
		if next != nil {
			h.activePageID = next.id
			next.mu.Lock()
			next.visible = visible && uiErr == nil
			h.status.URL = next.url
			h.status.Title = next.title
			h.status.Visible = visible && uiErr == nil
			next.updatedAt = time.Now()
			next.mu.Unlock()
		}
	}
	h.status.UpdatedAt = time.Now()
	h.mu.Unlock()
	h.publishChange(PageClosed)
	return uiErr
}

// NavigatePage 导航指定标签并等待顶层导航完成。
func (h *Host) NavigatePage(ctx context.Context, pageID, rawURL string) error {
	if err := validatePageURL(rawURL); err != nil {
		return err
	}
	page, err := h.pageByID(pageID)
	if err != nil {
		return err
	}
	return h.navigatePageURL(ctx, page, strings.TrimSpace(rawURL))
}

func (h *Host) navigatePageURL(ctx context.Context, page *webPage, pageURL string) error {
	return h.navigatePage(ctx, page, func(webview *comObject) error {
		ptr, err := windows.UTF16PtrFromString(pageURL)
		if err != nil {
			return err
		}
		_, err = webview.call(webviewNavigate, uintptr(unsafe.Pointer(ptr)))
		return err
	})
}

// ReloadPage 重新加载指定标签并等待导航完成。
func (h *Host) ReloadPage(ctx context.Context, pageID string) error {
	page, err := h.pageByID(pageID)
	if err != nil {
		return err
	}
	return h.navigatePage(ctx, page, func(webview *comObject) error {
		_, err := webview.call(webviewReload)
		return err
	})
}

// GoBackPage 在指定标签的独立历史中后退；没有可后退记录时返回错误。
func (h *Host) GoBackPage(ctx context.Context, pageID string) error {
	page, err := h.pageByID(pageID)
	if err != nil {
		return err
	}
	page.mu.Lock()
	canGoBack := page.canGoBack
	page.mu.Unlock()
	if !canGoBack {
		return errors.New("WebView2 标签页没有可后退的历史记录")
	}
	return h.navigatePage(ctx, page, func(webview *comObject) error {
		_, err := webview.call(webviewGoBack)
		return err
	})
}

func (h *Host) navigatePage(ctx context.Context, page *webPage, navigate func(*comObject) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	page.opMu.RLock()
	defer page.opMu.RUnlock()
	page.navMu.Lock()
	defer page.navMu.Unlock()
	page.mu.Lock()
	if page.closed || page.webview == nil {
		page.mu.Unlock()
		return ErrPageNotFound
	}
	webview := page.webview
	wait := make(chan navigationResult, 1)
	page.navWait = wait
	page.loading = true
	page.updatedAt = time.Now()
	page.mu.Unlock()

	if err := h.uiCall(func() error { return navigate(webview) }); err != nil {
		h.clearNavigationWait(page, wait)
		page.mu.Lock()
		page.loading = false
		page.errorCode = "navigation_failed"
		page.message = "WebView2 导航调用失败"
		page.updatedAt = time.Now()
		page.mu.Unlock()
		h.updateStatusFromPage(page)
		h.publishChange(PageUpdated)
		return fmt.Errorf("WebView2 导航失败: %w", err)
	}
	select {
	case result := <-wait:
		if result.err != nil {
			return result.err
		}
		if !result.success {
			return fmt.Errorf("WebView2 页面加载失败，状态码 %d", result.status)
		}
		return nil
	case <-ctx.Done():
		h.clearNavigationWait(page, wait)
		return ctx.Err()
	}
}

func (h *Host) clearNavigationWait(page *webPage, wait chan navigationResult) {
	page.mu.Lock()
	if page.navWait == wait {
		page.navWait = nil
	}
	page.mu.Unlock()
}

// Navigate 保留 POC API，导航当前活动标签。
func (h *Host) Navigate(ctx context.Context, rawURL string) error {
	if err := validatePageURL(rawURL); err != nil {
		return err
	}
	page, err := h.activePage()
	if err != nil {
		return err
	}
	return h.NavigatePage(ctx, page.id, rawURL)
}

// NavigateToString 保留 POC API，在活动标签加载 HTML 并等待导航完成。
func (h *Host) NavigateToString(ctx context.Context, html string) error {
	page, err := h.activePage()
	if err != nil {
		return err
	}
	return h.navigatePage(ctx, page, func(webview *comObject) error {
		ptr, err := windows.UTF16PtrFromString(html)
		if err != nil {
			return err
		}
		page.mu.Lock()
		page.trustedNavigation = true
		page.mu.Unlock()
		_, err = webview.call(webviewNavigateToString, uintptr(unsafe.Pointer(ptr)))
		if err != nil {
			page.mu.Lock()
			page.trustedNavigation = false
			page.mu.Unlock()
		}
		return err
	})
}

// Eval 保留 POC API，在活动标签执行 JavaScript。
func (h *Host) Eval(ctx context.Context, script string) (string, error) {
	page, err := h.activePage()
	if err != nil {
		return "", err
	}
	return h.evalOnPage(ctx, page, script)
}

func (h *Host) evalOnPage(ctx context.Context, page *webPage, script string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	page.opMu.RLock()
	defer page.opMu.RUnlock()
	page.mu.Lock()
	if page.closed || page.webview == nil {
		page.mu.Unlock()
		return "", ErrPageNotFound
	}
	webview := page.webview
	page.mu.Unlock()

	result := &asyncResult{ch: make(chan asyncResultValue, 1)}
	handler := &scriptHandler{host: h, page: page, result: result}
	handlerCOM := newCOMHandler(func(_, errorCode, value uintptr) uintptr {
		handler.completed(uintptr(errorCode), decodeUTF16(value))
		return 0
	})
	handler.com = handlerCOM
	page.mu.Lock()
	if page.closed {
		page.mu.Unlock()
		return "", ErrPageNotFound
	}
	page.pending[handlerCOM] = result
	page.mu.Unlock()

	scriptPtr, err := windows.UTF16PtrFromString(script)
	if err != nil {
		h.removePending(page, handlerCOM)
		return "", err
	}
	if err := h.uiCall(func() error {
		_, err := webview.call(webviewExecuteScript, uintptr(unsafe.Pointer(scriptPtr)), uintptr(unsafe.Pointer(handlerCOM)))
		return err
	}); err != nil {
		h.removePending(page, handlerCOM)
		return "", fmt.Errorf("执行页面脚本失败: %w", err)
	}
	select {
	case value := <-result.ch:
		return value.value, value.err
	case <-ctx.Done():
		h.removePending(page, handlerCOM)
		return "", ctx.Err()
	}
}

// CallDevToolsProtocolMethod 保留 POC API，通过进程内 CDP 调用活动标签，不开放调试端口。
func (h *Host) CallDevToolsProtocolMethod(ctx context.Context, method, parameters string) (string, error) {
	if strings.TrimSpace(method) == "" {
		return "", errors.New("DevTools 方法名不能为空")
	}
	page, err := h.activePage()
	if err != nil {
		return "", err
	}
	return h.callDevToolsOnPage(ctx, page, method, parameters)
}

func (h *Host) callDevToolsOnPage(ctx context.Context, page *webPage, method, parameters string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	page.opMu.RLock()
	defer page.opMu.RUnlock()
	if strings.TrimSpace(method) == "" {
		return "", errors.New("DevTools 方法名不能为空")
	}
	if strings.TrimSpace(parameters) == "" {
		parameters = "{}"
	}
	page.mu.Lock()
	if page.closed || page.webview == nil {
		page.mu.Unlock()
		return "", ErrPageNotFound
	}
	webview := page.webview
	page.mu.Unlock()

	result := &asyncResult{ch: make(chan asyncResultValue, 1)}
	handler := &cdpHandler{host: h, page: page, result: result}
	handlerCOM := newCOMHandler(func(_, errorCode, value uintptr) uintptr {
		handler.completed(uintptr(errorCode), decodeUTF16(value))
		return 0
	})
	handler.com = handlerCOM
	page.mu.Lock()
	if page.closed {
		page.mu.Unlock()
		return "", ErrPageNotFound
	}
	page.pending[handlerCOM] = result
	page.mu.Unlock()

	methodPtr, err := windows.UTF16PtrFromString(method)
	if err != nil {
		h.removePending(page, handlerCOM)
		return "", err
	}
	parametersPtr, err := windows.UTF16PtrFromString(parameters)
	if err != nil {
		h.removePending(page, handlerCOM)
		return "", err
	}
	if err := h.uiCall(func() error {
		_, err := webview.call(webviewCallDevToolsProtocol, uintptr(unsafe.Pointer(methodPtr)), uintptr(unsafe.Pointer(parametersPtr)), uintptr(unsafe.Pointer(handlerCOM)))
		return err
	}); err != nil {
		h.removePending(page, handlerCOM)
		return "", fmt.Errorf("调用 DevTools 协议失败: %w", err)
	}
	select {
	case value := <-result.ch:
		return value.value, value.err
	case <-ctx.Done():
		h.removePending(page, handlerCOM)
		return "", ctx.Err()
	}
}

// ReadPage 保留 POC API，读取活动标签的地址、标题、正文和 DOM。
func (h *Host) ReadPage(ctx context.Context) (Page, error) {
	page, err := h.activePage()
	if err != nil {
		return Page{}, err
	}
	return h.ReadPageByID(ctx, page.id)
}

// ReadPageByID 读取指定标签页面，并限制正文与 DOM 大小。
func (h *Host) ReadPageByID(ctx context.Context, pageID string) (Page, error) {
	page, err := h.pageByID(pageID)
	if err != nil {
		return Page{}, err
	}
	raw, err := h.evalOnPage(ctx, page, `(() => {
		const title = document.title || '';
		const url = location.href;
		const root = document.querySelector('article, main, [role="main"]') || document.body;
		if (!root) return { title, url, text: '', truncated: false, dom: '' };
		const clone = root.cloneNode(true);
		clone.querySelectorAll('script, style, noscript, svg, template, iframe, nav, footer, form, button, input, select, textarea, [aria-hidden="true"]').forEach((node) => node.remove());
		const raw = (clone.innerText || clone.textContent || '').replace(/\r/g, '').trim();
		const chars = Array.from(raw);
		const limit = 60000;
		return { title, url, text: chars.slice(0, limit).join(''), truncated: chars.length > limit, dom: document.documentElement ? document.documentElement.outerHTML : '' };
	})()`)
	if err != nil {
		return Page{}, err
	}
	var result Page
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return Page{}, fmt.Errorf("解析页面读取结果失败: %w", err)
	}
	result.Text = truncateUTF8(result.Text, maxPageText)
	result.DOM = truncateUTF8(result.DOM, maxPageDOM)
	page.mu.Lock()
	page.url = result.URL
	page.title = result.Title
	page.loading = false
	page.updatedAt = time.Now()
	page.mu.Unlock()
	h.updateStatusFromPage(page)
	h.publishChange(PageUpdated)
	return result, nil
}

// Screenshot 保留 POC API，截取活动标签视口 PNG。
func (h *Host) Screenshot(ctx context.Context) (string, error) {
	page, err := h.activePage()
	if err != nil {
		return "", err
	}
	return h.ScreenshotByID(ctx, page.id)
}

// ScreenshotByID 通过进程内 CDP 截取指定标签视口 PNG，并返回 data URL。
func (h *Host) ScreenshotByID(ctx context.Context, pageID string) (string, error) {
	page, err := h.pageByID(pageID)
	if err != nil {
		return "", err
	}
	raw, err := h.callDevToolsOnPage(ctx, page, "Page.captureScreenshot", `{"format":"png","captureBeyondViewport":false}`)
	if err != nil {
		return "", err
	}
	var result struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return "", fmt.Errorf("解析页面截图失败: %w", err)
	}
	if strings.TrimSpace(result.Data) == "" {
		return "", errors.New("WebView2 未返回截图数据")
	}
	return "data:image/png;base64," + result.Data, nil
}

// SecurityReport 保留 POC API，检查活动标签的宿主对象隔离与 WebView2 安全设置。
func (h *Host) SecurityReport(ctx context.Context) (SecurityReport, error) {
	page, err := h.activePage()
	if err != nil {
		return SecurityReport{}, err
	}
	raw, err := h.evalOnPage(ctx, page, `(() => ({wails: typeof window._wails !== 'undefined', runtime: typeof window.runtime !== 'undefined', hostObject: typeof window.chrome !== 'undefined' && typeof window.chrome.webview !== 'undefined'}))()`)
	if err != nil {
		return SecurityReport{}, err
	}
	var observed struct {
		Wails      bool `json:"wails"`
		Runtime    bool `json:"runtime"`
		HostObject bool `json:"hostObject"`
	}
	if err := json.Unmarshal([]byte(raw), &observed); err != nil {
		return SecurityReport{}, fmt.Errorf("解析宿主隔离结果失败: %w", err)
	}
	page.opMu.RLock()
	defer page.opMu.RUnlock()
	page.mu.Lock()
	webview := page.webview
	page.mu.Unlock()
	if webview == nil {
		return SecurityReport{}, ErrPageNotFound
	}
	var settings *comObject
	if err := h.uiCall(func() error {
		var err error
		settings, err = webview.getSettings()
		return err
	}); err != nil {
		return SecurityReport{}, fmt.Errorf("读取 WebView2 设置失败: %w", err)
	}
	var webMessage, devTools, hostObjects bool
	if err := h.uiCall(func() error {
		var err error
		webMessage, err = settings.getBool(settingsGetIsWebMessageEnabled)
		if err == nil {
			devTools, err = settings.getBool(settingsGetAreDevToolsEnabled)
		}
		if err == nil {
			hostObjects, err = settings.getBool(settingsGetAreHostObjectsAllowed)
		}
		settings.release()
		return err
	}); err != nil {
		return SecurityReport{}, fmt.Errorf("读取 WebView2 安全设置失败: %w", err)
	}
	return SecurityReport{
		WailsBindingPresent:   observed.Wails,
		RuntimeBindingPresent: observed.Runtime,
		HostObjectPresent:     observed.HostObject,
		WebViewBridgePresent:  observed.HostObject,
		WebMessageEnabled:     webMessage,
		DevToolsEnabled:       devTools,
		HostObjectsAllowed:    hostObjects,
	}, nil
}

// Status 返回当前运行时与活动标签的安全状态。
func (h *Host) Status() Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	status := h.status
	if status.State == StateRunning {
		status.Ready = true
		status.Visible = h.visible && h.activePageID != ""
		if page := h.pages[h.activePageID]; page != nil {
			page.mu.Lock()
			status.URL = page.url
			status.Title = page.title
			page.mu.Unlock()
		} else {
			status.URL = ""
			status.Title = ""
		}
	}
	if status.UpdatedAt.IsZero() {
		status.UpdatedAt = time.Now()
	}
	return status
}

func (h *Host) activePage() (*webPage, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state != StateRunning {
		return nil, ErrNotRunning
	}
	page := h.pages[h.activePageID]
	if page == nil {
		return nil, ErrNotRunning
	}
	return page, nil
}

func (h *Host) pageByID(pageID string) (*webPage, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state != StateRunning {
		return nil, ErrNotRunning
	}
	page := h.pages[pageID]
	if page == nil {
		return nil, ErrPageNotFound
	}
	return page, nil
}

func (h *Host) updateStatusFromPage(page *webPage) {
	page.mu.Lock()
	url := page.url
	title := page.title
	page.mu.Unlock()
	h.mu.Lock()
	if h.state == StateRunning && h.activePageID == page.id {
		h.status.URL = url
		h.status.Title = title
		h.status.UpdatedAt = time.Now()
	}
	h.mu.Unlock()
}

func (h *Host) publishChange(kind PageChangeKind) {
	h.mu.Lock()
	h.revision++
	change := PageChange{
		Kind:         kind,
		Pages:        h.pagesLocked(),
		ActivePageID: h.activePageID,
		Revision:     h.revision,
	}
	handler := h.changeHandler
	h.mu.Unlock()
	if handler != nil {
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					h.logger.Debug("webview2_runtime.change_handler_panic", zap.String("error_type", fmt.Sprintf("%T", recovered)))
				}
			}()
			handler(change)
		}()
	}
}

func (h *Host) removePending(page *webPage, handler *comHandler) {
	page.mu.Lock()
	delete(page.pending, handler)
	page.mu.Unlock()
}

func signalPageWaiters(page *webPage, err error) {
	page.mu.Lock()
	wait := page.navWait
	page.navWait = nil
	pending := make([]*asyncResult, 0, len(page.pending))
	for _, result := range page.pending {
		pending = append(pending, result)
	}
	page.pending = make(map[*comHandler]*asyncResult)
	page.mu.Unlock()
	if wait != nil {
		wait <- navigationResult{err: err}
	}
	for _, result := range pending {
		result.finish(asyncResultValue{err: err})
	}
}

func (h *Host) uiCall(fn func() error) (err error) {
	h.mu.Lock()
	invokeSync := h.invokeSync
	h.mu.Unlock()
	if invokeSync == nil {
		return errors.New("WebView2 UI 调度器未配置")
	}
	invokeSync(func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				err = fmt.Errorf("WebView2 UI 调用失败: %v", recovered)
			}
		}()
		err = fn()
	})
	return err
}
