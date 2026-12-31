//go:build windows

package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"testing"
	"time"

	wailsapplication "github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/w32"
	"go.uber.org/zap"
	"golang.org/x/sys/windows"

	"walle-agent/internal/browser"
	"walle-agent/internal/services"
)

func TestWindowsWailsBrowserSurfaceIntegration(t *testing.T) {
	if os.Getenv("WALLE_BROWSER_WAILS_INTEGRATION") != "1" {
		t.Skip("set WALLE_BROWSER_WAILS_INTEGRATION=1 to run the real Wails browser host test")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><head><title>Formal browser</title></head><body><main><h1>WebView2 formal browser</h1></main></body></html>`)
	}))
	defer server.Close()

	userDataDir, err := os.MkdirTemp("", "walle-browser-wails-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		time.Sleep(3 * time.Second)
		_ = os.RemoveAll(userDataDir)
	}()
	app := wailsapplication.New(wailsapplication.Options{
		Name:     "walle-browser-integration",
		LogLevel: slog.LevelError,
		Windows:  wailsapplication.WindowsOptions{WebviewUserDataPath: userDataDir},
	})
	windowOptions := wailsapplication.WebviewWindowOptions{
		Title:                      "Walle browser integration",
		Width:                      1200,
		Height:                     800,
		DefaultContextMenuDisabled: true,
	}
	configureWindowsWindowOptions(&windowOptions)
	window := app.Window.NewWithOptions(windowOptions)
	runErr := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
			runErr <- err
			return
		}
		defer windows.CoUninitialize()
		runErr <- app.Run()
	}()
	defer func() {
		app.Quit()
		select {
		case err := <-runErr:
			if err != nil {
				t.Errorf("Wails Run returned error: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("Wails Run did not return")
		}
	}()

	var parent uintptr
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		wailsapplication.InvokeSync(func() { parent = uintptr(window.NativeWindow()) })
		if parent != 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if parent == 0 {
		t.Fatal("Wails NativeWindow returned zero")
	}
	wailsapplication.InvokeSync(func() { window.Show() })
	wailsapplication.InvokeSync(func() {
		window.SetHTML(`<html><body style="margin:0;background:#111"><div id="area" style="position:absolute;left:300px;top:100px;width:600px;height:400px"></div></body></html>`)
	})
	time.Sleep(500 * time.Millisecond)
	windows.NewLazySystemDLL("user32.dll").NewProc("SetForegroundWindow").Call(parent)
	time.Sleep(150 * time.Millisecond)

	profile, err := os.MkdirTemp("", "walle-formal-browser-profile-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		time.Sleep(3 * time.Second)
		_ = os.RemoveAll(profile)
	}()
	manager := browser.NewManager(profile, zap.NewNop())
	surface := newBrowserSurfaceController(manager, func(rect services.BrowserSurfaceRectDTO) (uintptr, browserSurfaceScreenRect, error) {
		return browserSurfaceGeometry(window, rect)
	}, zap.NewNop())
	surface.BindWindow(window)
	defer surface.UnbindWindow()
	attachCtx, cancelAttach := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancelAttach()
	rect := services.BrowserSurfaceRectDTO{X: 300, Y: 100, Width: 600, Height: 400, ViewportWidth: 1200, ViewportHeight: 800}
	state, err := surface.AttachSurface(attachCtx, rect)
	if err != nil || !state.Attached || !state.Visible {
		t.Fatalf("attach surface = %+v, %v", state, err)
	}
	openCtx, cancelOpen := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelOpen()
	snapshot, err := manager.OpenTab(openCtx, server.URL)
	if err != nil || len(snapshot.Tabs) != 1 || snapshot.ActiveTabID == "" {
		t.Fatalf("open tab = %+v, %v", snapshot, err)
	}
	tabID := snapshot.ActiveTabID
	if snapshot.Tabs[0].Title != "Formal browser" {
		t.Fatalf("tab metadata = %+v", snapshot.Tabs[0])
	}

	surface.mu.Lock()
	surfaceHWND := surface.surface
	surface.mu.Unlock()
	if surfaceHWND == 0 {
		t.Fatal("native surface was not created")
	}
	waitForBrowserVisibleChild(t, surfaceHWND)
	waitForBrowserPixels(t, surfaceHWND)

	visibilityCtx, cancelVisibility := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelVisibility()
	if _, err := surface.SetSurfaceVisible(visibilityCtx, false); err != nil {
		t.Fatal(err)
	}
	if w32.IsWindowVisible(w32.HWND(surfaceHWND)) || browserVisibleChildCount(surfaceHWND) != 0 {
		t.Fatal("browser surface or child remained visible after hide")
	}
	if _, err := surface.SetSurfaceVisible(visibilityCtx, true); err != nil {
		t.Fatal(err)
	}
	waitForBrowserSurfaceVisible(t, surfaceHWND)

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelShutdown()
	if _, err := manager.CloseTab(shutdownCtx, tabID); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Stop(shutdownCtx); err != nil {
		t.Fatal(err)
	}
	surface.DestroyHost()
	if windows.IsWindow(windows.HWND(surfaceHWND)) {
		t.Fatal("native surface still exists after stop")
	}
}

func waitForBrowserVisibleChild(t *testing.T, parent uintptr) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if browserVisibleChildCount(parent) > 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("WebView2 child window was not visible")
}

func waitForBrowserSurfaceVisible(t *testing.T, parent uintptr) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if w32.IsWindowVisible(w32.HWND(parent)) && browserVisibleChildCount(parent) > 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("browser surface did not become visible again: parent=%v children=%d", w32.IsWindowVisible(w32.HWND(parent)), browserVisibleChildCount(parent))
}

func browserVisibleChildCount(parent uintptr) int {
	count := 0
	callback := windows.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
		if w32.IsWindowVisible(w32.HWND(hwnd)) {
			count++
		}
		return 1
	})
	windows.EnumChildWindows(windows.HWND(parent), callback, nil)
	return count
}

var browserGetPixel = windows.NewLazySystemDLL("gdi32.dll").NewProc("GetPixel")

func waitForBrowserPixels(t *testing.T, hwnd uintptr) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		nonBlack, distinct, err := browserSurfacePixelStats(hwnd)
		if err == nil && nonBlack > 100 && distinct > 8 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	nonBlack, distinct, err := browserSurfacePixelStats(hwnd)
	t.Fatalf("browser pixels = non_black %d, distinct %d, err %v", nonBlack, distinct, err)
}

func browserSurfacePixelStats(hwnd uintptr) (int, int, error) {
	rect := w32.GetWindowRect(w32.HWND(hwnd))
	if rect == nil {
		return 0, 0, fmt.Errorf("GetWindowRect failed")
	}
	dc, _, _ := windows.NewLazySystemDLL("user32.dll").NewProc("GetDC").Call(0)
	if dc == 0 {
		return 0, 0, fmt.Errorf("GetDC failed")
	}
	defer windows.NewLazySystemDLL("user32.dll").NewProc("ReleaseDC").Call(0, dc)
	colors := make(map[uint32]struct{})
	nonBlack := 0
	width := rect.Right - rect.Left
	height := rect.Bottom - rect.Top
	stepX := int32(1)
	if width > 32 {
		stepX = int32((width + 31) / 32)
	}
	stepY := int32(1)
	if height > 32 {
		stepY = int32((height + 31) / 32)
	}
	for y := rect.Top; y < rect.Bottom; y += stepY {
		for x := rect.Left; x < rect.Right; x += stepX {
			color, _, _ := browserGetPixel.Call(dc, uintptr(int32(x)), uintptr(int32(y)))
			value := uint32(color)
			if value != 0 && value != 0x00ffffff {
				nonBlack++
			}
			colors[value] = struct{}{}
		}
	}
	return nonBlack, len(colors), nil
}
