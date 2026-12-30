//go:build windows

package app

import (
	"errors"
	"math"
	"sync"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
	wailsEvents "github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows"

	"walle-agent/internal/services"
)

const (
	browserSurfaceClassName = "WalleBrowserSurface"
	browserSurfaceAsyncPos  = 0x4000
)

var (
	browserSurfaceClassOnce      sync.Once
	browserSurfaceClassErr       error
	browserSurfaceClassNameUTF16 []uint16
	browserSurfaceDefWindowProc  = windows.NewLazySystemDLL("user32.dll").NewProc("DefWindowProcW")
	browserSurfaceGetClientRect  = windows.NewLazySystemDLL("user32.dll").NewProc("GetClientRect")
	browserSurfaceClientToScreen = windows.NewLazySystemDLL("user32.dll").NewProc("ClientToScreen")
)

func browserSurfaceSupported() bool { return true }

func createBrowserSurfaceWindow(owner uintptr, rect browserSurfaceScreenRect) (uintptr, error) {
	if owner == 0 || rect.Width <= 0 || rect.Height <= 0 {
		return 0, errors.New("浏览器表面参数无效")
	}
	if err := registerBrowserSurfaceWindowClass(); err != nil {
		return 0, err
	}
	handle := w32.CreateWindowEx(w32.WS_EX_TOOLWINDOW, &browserSurfaceClassNameUTF16[0], nil,
		w32.WS_POPUP, rect.X, rect.Y, rect.Width, rect.Height, w32.HWND(owner), 0, w32.GetModuleHandle(""), nil)
	if handle == 0 {
		return 0, errors.New("创建浏览器表面失败")
	}
	return uintptr(handle), nil
}

func updateBrowserSurfaceWindow(surface uintptr, rect browserSurfaceScreenRect) error {
	if surface == 0 || rect.Width <= 0 || rect.Height <= 0 {
		return errors.New("浏览器表面参数无效")
	}
	if !w32.SetWindowPos(w32.HWND(surface), w32.HWND_TOP, rect.X, rect.Y, rect.Width, rect.Height,
		w32.SWP_FRAMECHANGED|w32.SWP_NOACTIVATE|browserSurfaceAsyncPos) {
		return errors.New("更新浏览器表面失败")
	}
	return nil
}

func setBrowserSurfaceVisible(surface uintptr, visible bool) error {
	if surface == 0 {
		return errors.New("浏览器表面不存在")
	}
	style := w32.SW_HIDE
	if visible {
		style = w32.SW_SHOWNOACTIVATE
	}
	w32.ShowWindowAsync(w32.HWND(surface), style)
	return nil
}

func destroyBrowserSurfaceWindow(surface uintptr) error {
	if surface == 0 || !w32.IsWindow(w32.HWND(surface)) {
		return nil
	}
	if !w32.DestroyWindow(w32.HWND(surface)) {
		return errors.New("释放浏览器表面失败")
	}
	return nil
}

func bindBrowserSurfaceWindow(window *application.WebviewWindow, refresh func()) func() {
	if window == nil {
		return func() {}
	}
	move := window.RegisterHook(wailsEvents.Common.WindowDidMove, func(*application.WindowEvent) { refresh() })
	resize := window.RegisterHook(wailsEvents.Common.WindowDidResize, func(*application.WindowEvent) { refresh() })
	return func() {
		move()
		resize()
	}
}

func browserSurfaceGeometry(window application.Window, rect services.BrowserSurfaceRectDTO) (uintptr, browserSurfaceScreenRect, error) {
	if window == nil {
		return 0, browserSurfaceScreenRect{}, errors.New("Wails 主窗口尚未就绪")
	}
	var (
		parent       uintptr
		clientWidth  int
		clientHeight int
		originX      int
		originY      int
		geometryErr  error
	)
	application.InvokeSync(func() {
		parent = uintptr(window.NativeWindow())
		if parent == 0 {
			geometryErr = errors.New("Wails 主窗口句柄不可用")
			return
		}
		var clientRect struct{ Left, Top, Right, Bottom int32 }
		ret, _, err := browserSurfaceGetClientRect.Call(parent, uintptr(unsafe.Pointer(&clientRect)))
		if ret == 0 {
			geometryErr = browserSurfaceCallError("GetClientRect", err)
			return
		}
		var origin struct{ X, Y int32 }
		ret, _, err = browserSurfaceClientToScreen.Call(parent, uintptr(unsafe.Pointer(&origin)))
		if ret == 0 {
			geometryErr = browserSurfaceCallError("ClientToScreen", err)
			return
		}
		clientWidth = int(clientRect.Right - clientRect.Left)
		clientHeight = int(clientRect.Bottom - clientRect.Top)
		originX = int(origin.X)
		originY = int(origin.Y)
	})
	if geometryErr != nil {
		return 0, browserSurfaceScreenRect{}, geometryErr
	}
	screenRect, err := scaleBrowserSurfaceRect(rect, clientWidth, clientHeight, originX, originY)
	if err != nil {
		return 0, browserSurfaceScreenRect{}, err
	}
	return parent, screenRect, nil
}

func scaleBrowserSurfaceRect(rect services.BrowserSurfaceRectDTO, clientWidth, clientHeight, originX, originY int) (browserSurfaceScreenRect, error) {
	if clientWidth <= 0 || clientHeight <= 0 || rect.ViewportWidth <= 0 || rect.ViewportHeight <= 0 {
		return browserSurfaceScreenRect{}, errors.New("invalid surface geometry")
	}
	scaleX := float64(clientWidth) / rect.ViewportWidth
	scaleY := float64(clientHeight) / rect.ViewportHeight
	x := int(math.Round(rect.X * scaleX))
	y := int(math.Round(rect.Y * scaleY))
	width := int(math.Round(rect.Width * scaleX))
	height := int(math.Round(rect.Height * scaleY))
	if width <= 0 || height <= 0 {
		return browserSurfaceScreenRect{}, errors.New("empty surface geometry")
	}
	return browserSurfaceScreenRect{X: originX + x, Y: originY + y, Width: width, Height: height}, nil
}

func browserSurfaceCallError(operation string, err error) error {
	if err == nil {
		return errors.New(operation + " failed")
	}
	return errors.New(operation + ": " + err.Error())
}

func registerBrowserSurfaceWindowClass() error {
	browserSurfaceClassOnce.Do(func() {
		name, err := w32.StringToUTF16(browserSurfaceClassName)
		if err != nil {
			browserSurfaceClassErr = err
			return
		}
		browserSurfaceClassNameUTF16 = name
		class := w32.WNDCLASSEX{
			Size:       uint32(unsafe.Sizeof(w32.WNDCLASSEX{})),
			Style:      w32.CS_HREDRAW | w32.CS_VREDRAW,
			WndProc:    browserSurfaceDefWindowProc.Addr(),
			Instance:   w32.GetModuleHandle(""),
			Background: 0,
			ClassName:  &browserSurfaceClassNameUTF16[0],
		}
		if w32.RegisterClassEx(&class) == 0 {
			browserSurfaceClassErr = errors.New("RegisterClassEx failed")
		}
	})
	return browserSurfaceClassErr
}
