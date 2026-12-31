//go:build windows

package webview2poc

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/webviewloader"
	"go.uber.org/zap"
	"golang.org/x/sys/windows"
)

const (
	comRelease = 2

	envCreateController  = 3
	envGetBrowserVersion = 5

	controllerPutIsVisible    = 4
	controllerPutBounds       = 6
	controllerGetZoomFactor   = 7
	controllerPutZoomFactor   = 8
	controllerClose           = 24
	controllerGetCoreWebView2 = 25

	webviewGetSettings                = 3
	webviewGetSource                  = 4
	webviewNavigate                   = 5
	webviewNavigateToString           = 6
	webviewAddNavigationStarting      = 7
	webviewRemoveNavigationStarting   = 8
	webviewAddNavigationCompleted     = 15
	webviewRemoveNavigationCompleted  = 16
	webviewAddSourceChanged           = 11
	webviewRemoveSourceChanged        = 12
	webviewAddHistoryChanged          = 13
	webviewRemoveHistoryChanged       = 14
	webviewAddNewWindowRequested      = 44
	webviewRemoveNewWindowRequested   = 45
	webviewAddDocumentTitleChanged    = 46
	webviewRemoveDocumentTitleChanged = 47
	webviewAddPermissionRequested     = 23
	webviewRemovePermissionRequested  = 24
	webviewExecuteScript              = 29
	webviewGetBrowserProcessID        = 37
	webviewGetCanGoBack               = 38
	webviewGoBack                     = 40
	webviewReload                     = 31
	webviewGetDocumentTitle           = 48
	webviewStop                       = 43

	settingsPutIsScriptEnabled                = 4
	settingsPutIsWebMessageEnabled            = 6
	settingsPutAreDefaultScriptDialogsEnabled = 8
	settingsPutIsStatusBarEnabled             = 10
	settingsPutAreDevToolsEnabled             = 12
	settingsPutAreDefaultContextMenusEnabled  = 14
	settingsPutAreHostObjectsAllowed          = 16
	settingsPutIsZoomControlEnabled           = 18
	settingsPutIsBuiltInErrorPageEnabled      = 20
	settingsGetIsWebMessageEnabled            = 5
	settingsGetAreDevToolsEnabled             = 11
	settingsGetAreHostObjectsAllowed          = 15

	navArgsGetURI            = 3
	navArgsPutCancel         = 8
	navArgsGetIsSuccess      = 3
	navArgsGetWebErrorStatus = 4

	newWindowArgsGetURI     = 3
	newWindowArgsPutHandled = 6

	permissionArgsPutState = 7
	permissionStateDeny    = 2
)

type comObject struct {
	vtbl *[64]uintptr
}

type comHandler struct {
	vtbl *[4]uintptr
}

type asyncResult struct {
	ch   chan asyncResultValue
	once sync.Once
}

type asyncResultValue struct {
	value string
	err   error
}

func (r *asyncResult) finish(value asyncResultValue) {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.ch <- value
	})
}

type navigationResult struct {
	success bool
	status  uint32
	err     error
}

//go:uintptrescapes
func (o *comObject) call(index int, args ...uintptr) (uintptr, error) {
	if o == nil || o.vtbl == nil || index < 0 || index >= len(o.vtbl) || o.vtbl[index] == 0 {
		return 0, errors.New("WebView2 COM 方法不可用")
	}
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, uintptr(unsafe.Pointer(o)))
	all = append(all, args...)
	hr, _, _ := syscall.SyscallN(o.vtbl[index], all...)
	runtime.KeepAlive(o)
	if hr != 0 {
		return hr, syscall.Errno(int32(hr))
	}
	return hr, nil
}

func (o *comObject) addRef() {
	if o != nil {
		_, _ = o.call(1)
	}
}

func (o *comObject) release() {
	if o != nil {
		_, _ = o.call(comRelease)
	}
}

func (o *comObject) createController(parent uintptr, handler *comHandler) error {
	_, err := o.call(envCreateController, parent, uintptr(unsafe.Pointer(handler)))
	return err
}

func (o *comObject) getCoreWebView2() (*comObject, error) {
	var result *comObject
	if _, err := o.call(controllerGetCoreWebView2, uintptr(unsafe.Pointer(&result))); err != nil {
		return nil, err
	}
	if result == nil {
		return nil, errors.New("WebView2 返回空 CoreWebView2")
	}
	return result, nil
}

func (o *comObject) getBrowserProcessID() (uint32, error) {
	var processID uint32
	if _, err := o.call(webviewGetBrowserProcessID, uintptr(unsafe.Pointer(&processID))); err != nil {
		return 0, err
	}
	return processID, nil
}

func (o *comObject) getSettings() (*comObject, error) {
	var result *comObject
	if _, err := o.call(webviewGetSettings, uintptr(unsafe.Pointer(&result))); err != nil {
		return nil, err
	}
	if result == nil {
		return nil, errors.New("WebView2 返回空设置对象")
	}
	return result, nil
}

func (o *comObject) putFloat64(index int, value float64) error {
	_, err := o.call(index, uintptr(math.Float64bits(value)))
	return err
}

func (o *comObject) getFloat64(index int) (float64, error) {
	var value uint64
	if _, err := o.call(index, uintptr(unsafe.Pointer(&value))); err != nil {
		return 0, err
	}
	return math.Float64frombits(value), nil
}

func (o *comObject) putBool(index int, value bool) error {
	_, err := o.call(index, boolValue(value))
	return err
}

func (o *comObject) putUint32(index int, value uint32) error {
	_, err := o.call(index, uintptr(value))
	return err
}

func (o *comObject) getBool(index int) (bool, error) {
	var value int32
	if _, err := o.call(index, uintptr(unsafe.Pointer(&value))); err != nil {
		return false, err
	}
	return value != 0, nil
}

func (o *comObject) getString(index int) (string, error) {
	var value *uint16
	if _, err := o.call(index, uintptr(unsafe.Pointer(&value))); err != nil {
		return "", err
	}
	if value == nil {
		return "", nil
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(value))
	return windows.UTF16PtrToString(value), nil
}

func newCOMHandler(invoke func(this, first, second uintptr) uintptr) *comHandler {
	handler := &comHandler{}
	handler.vtbl = &[4]uintptr{
		windows.NewCallback(func(_, _, _ uintptr) uintptr { return 0 }),
		windows.NewCallback(func(_ uintptr) uintptr { return 1 }),
		windows.NewCallback(func(_ uintptr) uintptr { return 1 }),
		windows.NewCallback(invoke),
	}
	return handler
}

// WebView2 的 Environment/Controller 完成回调和页面事件均在 WebView2 UI 线程上执行；
// 对外发起的 COM 调用统一经 Host.uiCall 调度，事件回调内只同步读取/修改当前 UI 对象。
type environmentHandler struct {
	host       *Host
	ready      chan error
	generation uint64
}

func (h *environmentHandler) EnvironmentCompleted(errorCode webviewloader.HRESULT, env *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
	if int32(errorCode) < 0 {
		h.ready <- fmt.Errorf("创建 WebView2 Environment 失败: %w", syscall.Errno(int32(errorCode)))
		return 0
	}
	if env == nil {
		h.ready <- errors.New("WebView2 返回空 Environment")
		return 0
	}
	converted := (*comObject)(unsafe.Pointer(env))
	h.host.mu.Lock()
	if h.host.generation != h.generation || h.host.closing {
		h.host.mu.Unlock()
		converted.release()
		h.ready <- ErrNotRunning
		return 0
	}
	converted.addRef()
	h.host.env = converted
	h.host.mu.Unlock()
	h.ready <- nil
	return 0
}

type controllerHandler struct {
	host       *Host
	page       *webPage
	ready      chan error
	generation uint64
}

func (h *controllerHandler) handle(errorCode uintptr, controller *comObject) {
	if errorCode != 0 {
		h.ready <- fmt.Errorf("创建 WebView2 Controller 失败: %w", syscall.Errno(int32(errorCode)))
		return
	}
	if controller == nil {
		h.ready <- errors.New("WebView2 返回空 Controller")
		return
	}
	h.host.mu.Lock()
	valid := h.host.generation == h.generation && !h.host.closing && (h.host.state == StateStarting || h.host.state == StateRunning)
	h.host.mu.Unlock()
	h.page.mu.Lock()
	closed := h.page.closed
	h.page.mu.Unlock()
	if !valid || closed {
		controller.release()
		h.ready <- ErrNotRunning
		return
	}
	controller.addRef()
	if err := h.host.setupPageOnUI(h.page, controller); err != nil {
		closePageOnUI(h.page)
		h.ready <- err
		return
	}
	h.ready <- nil
}

func (h *Host) runtimeVersionOnUI() string {
	if h.env == nil {
		return ""
	}
	version, err := h.env.getString(envGetBrowserVersion)
	if err != nil {
		return ""
	}
	return version
}

func (h *Host) setupPageOnUI(page *webPage, controller *comObject) error {
	page.mu.Lock()
	page.controller = controller
	page.mu.Unlock()

	zoomFactor, err := controller.getFloat64(controllerGetZoomFactor)
	if err != nil {
		return fmt.Errorf("读取 WebView2 网页比例: %w", err)
	}
	if !validZoomFactor(zoomFactor) {
		return fmt.Errorf("%w: WebView2 返回无效比例", ErrInvalidZoomFactor)
	}
	page.mu.Lock()
	page.zoomFactor = zoomFactor
	page.mu.Unlock()

	webview, err := controller.getCoreWebView2()
	if err != nil {
		return fmt.Errorf("获取 CoreWebView2: %w", err)
	}
	webview.addRef()
	page.mu.Lock()
	page.webview = webview
	page.mu.Unlock()

	settings, err := webview.getSettings()
	if err != nil {
		return fmt.Errorf("获取 WebView2 设置: %w", err)
	}
	defer settings.release()
	settingsToApply := []struct {
		index int
		value bool
	}{
		{settingsPutIsScriptEnabled, true},
		{settingsPutIsWebMessageEnabled, false},
		{settingsPutAreDefaultScriptDialogsEnabled, false},
		{settingsPutIsStatusBarEnabled, false},
		{settingsPutAreDevToolsEnabled, false},
		{settingsPutAreDefaultContextMenusEnabled, false},
		{settingsPutAreHostObjectsAllowed, false},
		{settingsPutIsZoomControlEnabled, false},
		{settingsPutIsBuiltInErrorPageEnabled, true},
	}
	for _, setting := range settingsToApply {
		if err := settings.putBool(setting.index, setting.value); err != nil {
			return fmt.Errorf("应用 WebView2 安全设置: %w", err)
		}
	}

	h.mu.Lock()
	parent := h.config.Parent
	bounds := h.config.Bounds
	h.mu.Unlock()
	winBounds := winRect{
		Left:   int32(bounds.X),
		Top:    int32(bounds.Y),
		Right:  int32(bounds.X + bounds.Width),
		Bottom: int32(bounds.Y + bounds.Height),
	}
	if _, err := controller.call(controllerPutBounds, uintptr(unsafe.Pointer(&winBounds))); err != nil {
		return fmt.Errorf("设置 WebView2 区域: %w", err)
	}
	if _, err := controller.call(controllerPutIsVisible, 0); err != nil {
		return fmt.Errorf("隐藏 WebView2 Controller: %w", err)
	}
	h.mu.Lock()
	for _, child := range childWindowHandles(parent) {
		if _, used := h.childWindows[child]; used {
			continue
		}
		if childMatchesBounds(child, bounds) {
			h.childWindows[child] = struct{}{}
			page.mu.Lock()
			page.childWindow = child
			page.mu.Unlock()
			break
		}
	}
	h.mu.Unlock()
	page.mu.Lock()
	childWindow := page.childWindow
	page.visible = false
	page.url = "about:blank"
	page.updatedAt = time.Now()
	page.mu.Unlock()
	showChildWindow(childWindow, false)

	if err := registerPageEvents(page); err != nil {
		return err
	}
	return nil
}

func registerPageEvents(page *webPage) error {
	page.mu.Lock()
	webview := page.webview
	page.mu.Unlock()
	if webview == nil {
		return errors.New("WebView2 页面尚未就绪")
	}

	navStarting := &navigationStartingHandler{page: page}
	navStartingCOM := newCOMHandler(func(_, _, args uintptr) uintptr {
		navStarting.handle((*comObject)(pointerFromUintptr(args)))
		return 0
	})
	navStartingToken, err := addWebViewEvent(webview, webviewAddNavigationStarting, navStartingCOM)
	if err != nil {
		return fmt.Errorf("注册导航开始事件: %w", err)
	}
	page.events = append(page.events, pageEvent{removeIndex: webviewRemoveNavigationStarting, token: navStartingToken, handler: navStartingCOM})

	navCompleted := &navigationCompletedHandler{page: page}
	navCompletedCOM := newCOMHandler(func(_, _, args uintptr) uintptr {
		navCompleted.handle((*comObject)(pointerFromUintptr(args)))
		return 0
	})
	navCompletedToken, err := addWebViewEvent(webview, webviewAddNavigationCompleted, navCompletedCOM)
	if err != nil {
		return fmt.Errorf("注册导航完成事件: %w", err)
	}
	page.events = append(page.events, pageEvent{removeIndex: webviewRemoveNavigationCompleted, token: navCompletedToken, handler: navCompletedCOM})

	metadataHandlers := []struct {
		kind        metadataKind
		addIndex    int
		removeIndex int
	}{
		{metadataSource, webviewAddSourceChanged, webviewRemoveSourceChanged},
		{metadataHistory, webviewAddHistoryChanged, webviewRemoveHistoryChanged},
		{metadataTitle, webviewAddDocumentTitleChanged, webviewRemoveDocumentTitleChanged},
	}
	for _, item := range metadataHandlers {
		handler := &metadataHandler{page: page, kind: item.kind}
		handlerCOM := newCOMHandler(func(_, _, _ uintptr) uintptr {
			handler.handle()
			return 0
		})
		token, err := addWebViewEvent(webview, item.addIndex, handlerCOM)
		if err != nil {
			return fmt.Errorf("注册页面元数据事件: %w", err)
		}
		page.events = append(page.events, pageEvent{removeIndex: item.removeIndex, token: token, handler: handlerCOM})
	}

	newWindow := &newWindowHandler{page: page}
	newWindowCOM := newCOMHandler(func(_, _, args uintptr) uintptr {
		newWindow.handle((*comObject)(pointerFromUintptr(args)))
		return 0
	})
	newWindowToken, err := addWebViewEvent(webview, webviewAddNewWindowRequested, newWindowCOM)
	if err != nil {
		return fmt.Errorf("注册新窗口事件: %w", err)
	}
	page.events = append(page.events, pageEvent{removeIndex: webviewRemoveNewWindowRequested, token: newWindowToken, handler: newWindowCOM})

	permission := &permissionHandler{page: page}
	permissionCOM := newCOMHandler(func(_, _, args uintptr) uintptr {
		permission.handle((*comObject)(pointerFromUintptr(args)))
		return 0
	})
	permissionToken, err := addWebViewEvent(webview, webviewAddPermissionRequested, permissionCOM)
	if err != nil {
		return fmt.Errorf("注册权限请求事件: %w", err)
	}
	page.events = append(page.events, pageEvent{removeIndex: webviewRemovePermissionRequested, token: permissionToken, handler: permissionCOM})
	return nil
}

func addWebViewEvent(webview *comObject, addIndex int, handler *comHandler) (int64, error) {
	var token int64
	if _, err := webview.call(addIndex, uintptr(unsafe.Pointer(handler)), uintptr(unsafe.Pointer(&token))); err != nil {
		return 0, err
	}
	return token, nil
}

type metadataKind uint8

const (
	metadataSource metadataKind = iota
	metadataHistory
	metadataTitle
)

type metadataHandler struct {
	page *webPage
	kind metadataKind
}

func (h *metadataHandler) handle() {
	h.page.mu.Lock()
	if h.page.closed || h.page.webview == nil {
		h.page.mu.Unlock()
		return
	}
	webview := h.page.webview
	h.page.mu.Unlock()

	var err error
	switch h.kind {
	case metadataSource:
		var value string
		value, err = webview.getString(webviewGetSource)
		if err == nil {
			h.page.mu.Lock()
			h.page.url = value
			h.page.errorCode = ""
			h.page.message = ""
			h.page.updatedAt = time.Now()
			h.page.mu.Unlock()
		}
	case metadataTitle:
		var value string
		value, err = webview.getString(webviewGetDocumentTitle)
		if err == nil {
			h.page.mu.Lock()
			h.page.title = value
			h.page.updatedAt = time.Now()
			h.page.mu.Unlock()
		}
	case metadataHistory:
		var value bool
		value, err = webview.getBool(webviewGetCanGoBack)
		if err == nil {
			h.page.mu.Lock()
			h.page.canGoBack = value
			h.page.updatedAt = time.Now()
			h.page.mu.Unlock()
		}
	}
	if err != nil {
		return
	}
	h.page.host.updateStatusFromPage(h.page)
	h.page.host.publishChange(PageUpdated)
}

type navigationStartingHandler struct {
	page *webPage
}

func (h *navigationStartingHandler) handle(args *comObject) {
	h.page.mu.Lock()
	trusted := h.page.trustedNavigation
	if trusted {
		h.page.trustedNavigation = false
	}
	if h.page.closed {
		h.page.mu.Unlock()
		return
	}
	h.page.loading = true
	h.page.errorCode = ""
	h.page.message = ""
	h.page.updatedAt = time.Now()
	h.page.mu.Unlock()

	pageURL, err := args.getString(navArgsGetURI)
	if err == nil && !trusted && strings.TrimSpace(pageURL) != "" {
		err = validatePageURL(pageURL)
	}
	if err != nil {
		_ = args.putBool(navArgsPutCancel, true)
		h.page.mu.Lock()
		h.page.loading = false
		h.page.errorCode = "navigation_blocked"
		h.page.message = "导航地址不符合受管页面安全策略"
		h.page.updatedAt = time.Now()
		wait := h.page.navWait
		h.page.navWait = nil
		h.page.mu.Unlock()
		if wait != nil {
			wait <- navigationResult{err: fmt.Errorf("%w: 导航已被安全策略拦截", ErrInvalidURL)}
		}
	} else {
		h.page.mu.Lock()
		if !trusted {
			h.page.url = pageURL
		}
		h.page.updatedAt = time.Now()
		h.page.mu.Unlock()
	}
	h.page.host.updateStatusFromPage(h.page)
	h.page.host.publishChange(PageUpdated)
}

type navigationCompletedHandler struct {
	page *webPage
}

func (h *navigationCompletedHandler) handle(args *comObject) {
	result := navigationResult{}
	if args != nil {
		var success int32
		_, result.err = args.call(navArgsGetIsSuccess, uintptr(unsafe.Pointer(&success)))
		if result.err == nil {
			_, result.err = args.call(navArgsGetWebErrorStatus, uintptr(unsafe.Pointer(&result.status)))
		}
		result.success = success != 0
	}

	h.page.mu.Lock()
	if h.page.closed {
		h.page.mu.Unlock()
		return
	}
	webview := h.page.webview
	h.page.loading = false
	h.page.updatedAt = time.Now()
	h.page.mu.Unlock()

	if result.success && webview != nil {
		if source, err := webview.getString(webviewGetSource); err == nil {
			h.page.mu.Lock()
			h.page.url = source
			h.page.mu.Unlock()
		}
		if title, err := webview.getString(webviewGetDocumentTitle); err == nil {
			h.page.mu.Lock()
			h.page.title = title
			h.page.mu.Unlock()
		}
		if canGoBack, err := webview.getBool(webviewGetCanGoBack); err == nil {
			h.page.mu.Lock()
			h.page.canGoBack = canGoBack
			h.page.mu.Unlock()
		}
	}
	if result.success {
		if err := h.page.host.applyPageZoomFactorOnUI(h.page); err != nil {
			h.page.host.logger.Debug("webview2_runtime.zoom_restore_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
		}
	}
	h.page.mu.Lock()
	if result.success {
		h.page.errorCode = ""
		h.page.message = ""
	} else {
		h.page.errorCode = "navigation_failed"
		h.page.message = fmt.Sprintf("页面加载失败，状态码 %d", result.status)
	}
	wait := h.page.navWait
	h.page.navWait = nil
	h.page.mu.Unlock()

	if wait != nil {
		wait <- result
	}
	h.page.host.updateStatusFromPage(h.page)
	h.page.host.publishChange(PageUpdated)
}

type newWindowHandler struct {
	page *webPage
}

func (h *newWindowHandler) handle(args *comObject) {
	pageURL, err := args.getString(newWindowArgsGetURI)
	_ = args.putBool(newWindowArgsPutHandled, true)
	if err != nil {
		return
	}
	if pageURL == "" {
		pageURL = "about:blank"
	}
	if err := validatePageURL(pageURL); err != nil {
		return
	}
	h.page.host.mu.Lock()
	generation := h.page.host.generation
	h.page.host.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
		defer cancel()
		if _, err := h.page.host.OpenPage(ctx, pageURL); err != nil {
			h.page.host.mu.Lock()
			current := h.page.host.generation == generation && !h.page.host.closing
			h.page.host.mu.Unlock()
			if current && h.page.host.logger != nil {
				h.page.host.logger.Debug("webview2_runtime.new_window_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
			}
		}
	}()
}

type permissionHandler struct {
	page *webPage
}

func (h *permissionHandler) handle(args *comObject) {
	_ = args.putUint32(permissionArgsPutState, permissionStateDeny)
}

type scriptHandler struct {
	host   *Host
	page   *webPage
	result *asyncResult
	com    *comHandler
}

func (h *scriptHandler) completed(errorCode uintptr, result string) {
	h.host.removePending(h.page, h.com)
	h.result.finish(asyncResultValue{value: result, err: hresultError(errorCode, "执行页面脚本")})
}

func hresultError(code uintptr, operation string) error {
	if code == 0 {
		return nil
	}
	return fmt.Errorf("%s: %w", operation, syscall.Errno(int32(code)))
}

func closePageOnUI(page *webPage) {
	page.mu.Lock()
	if page.closed && page.controller == nil && page.webview == nil {
		page.mu.Unlock()
		return
	}
	page.closed = true
	webview := page.webview
	controller := page.controller
	events := append([]pageEvent(nil), page.events...)
	childWindow := page.childWindow
	page.mu.Unlock()

	showChildWindow(childWindow, false)
	if webview != nil {
		for i := len(events) - 1; i >= 0; i-- {
			event := events[i]
			if event.token != 0 {
				_, _ = webview.call(event.removeIndex, uintptr(event.token))
			}
		}
	}
	if controller != nil {
		_, _ = controller.call(controllerClose)
	}
	if webview != nil {
		webview.release()
	}
	if controller != nil {
		controller.release()
	}
	page.mu.Lock()
	page.webview = nil
	page.controller = nil
	page.events = nil
	page.childWindow = 0
	page.mu.Unlock()
}

func pointerFromUintptr(value uintptr) unsafe.Pointer { return unsafe.Add(nil, value) }

func decodeUTF16(value uintptr) string {
	if value == 0 {
		return ""
	}
	ptr := (*uint16)(pointerFromUintptr(value))
	return windows.UTF16PtrToString(ptr)
}

var (
	pocShowWindow        = windows.NewLazySystemDLL("user32.dll").NewProc("ShowWindow")
	pocProcGetWindowRect = windows.NewLazySystemDLL("user32.dll").NewProc("GetWindowRect")
)

func visibleWindowStyle(visible bool) int {
	if visible {
		return 4 // SW_SHOWNOACTIVATE
	}
	return 0 // SW_HIDE
}

func showChildWindow(child uintptr, visible bool) {
	if child == 0 {
		return
	}
	pocShowWindow.Call(child, uintptr(visibleWindowStyle(visible)))
}

func childMatchesBounds(child uintptr, bounds Rect) bool {
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return false
	}
	var rect winRect
	ret, _, _ := pocProcGetWindowRect.Call(child, uintptr(unsafe.Pointer(&rect)))
	if ret == 0 {
		return false
	}
	width := int(rect.Right - rect.Left)
	height := int(rect.Bottom - rect.Top)
	return absInt(width-bounds.Width) <= 2 && absInt(height-bounds.Height) <= 2
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

func childWindowHandles(parent uintptr) []uintptr {
	if parent == 0 {
		return nil
	}
	var result []uintptr
	callback := windows.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
		result = append(result, uintptr(hwnd))
		return 1
	})
	windows.EnumChildWindows(windows.HWND(parent), callback, nil)
	return result
}

func findNewChildWindow(parent uintptr, before map[uintptr]struct{}, bounds Rect) uintptr {
	var fallback uintptr
	for _, child := range childWindowHandles(parent) {
		if _, exists := before[child]; exists {
			continue
		}
		if childMatchesBounds(child, bounds) {
			return child
		}
		if fallback == 0 {
			fallback = child
		}
	}
	return fallback
}

type winRect struct {
	Left, Top, Right, Bottom int32
}
