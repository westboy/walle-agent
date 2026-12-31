//go:build windows

package webview2poc

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/w32"
	"go.uber.org/zap"
	"golang.org/x/sys/windows"
)

func TestWindowsRealWebView2PocLifecycle(t *testing.T) {
	if os.Getenv("WALLE_WEBVIEW2_POC_INTEGRATION") != "1" {
		t.Skip("set WALLE_WEBVIEW2_POC_INTEGRATION=1 to run the real Windows WebView2 POC test")
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><head><title>POC HTTP page</title></head><body><main><h1>HTTP navigation works</h1><p>独立 WebView2 可打开本地测试服务。</p></main></body></html>`)
	}))
	defer server.Close()

	ui := newPocTestUI(t)
	defer ui.close()

	var hostHWND uintptr
	ui.invoke(func() {
		hostHWND = ui.createWindow(t)
	})
	if hostHWND == 0 {
		t.Fatal("create POC host window returned zero")
	}

	host := NewHost("", zap.NewNop())
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := host.Stop(ctx); err != nil {
			t.Errorf("stop WebView2 POC: %v", err)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := host.Start(ctx, hostHWND, Rect{X: 20, Y: 20, Width: 760, Height: 520}, ui.invoke); err != nil {
		t.Fatalf("start WebView2 POC: %v", err)
	}
	status := host.Status()
	if status.State != StateRunning || !status.Ready || status.RuntimeVersion == "" {
		t.Fatalf("POC status = %+v", status)
	}
	t.Logf("WebView2 runtime: %s", status.RuntimeVersion)
	t.Log("checking visible child")
	if got := countVisibleChildWindows(hostHWND); got == 0 {
		t.Fatal("WebView2 child window was not visible immediately after start")
	}
	t.Log("setting bounds")
	if err := host.SetBounds(Rect{X: 24, Y: 24, Width: 720, Height: 500}); err != nil {
		t.Errorf("set WebView2 bounds: %v", err)
	}
	if err := host.SetVisible(false); err != nil {
		t.Errorf("hide WebView2: %v", err)
	}
	if err := host.SetVisible(true); err != nil {
		t.Errorf("show WebView2: %v", err)
	}
	if got := countChildWindows(hostHWND); got == 0 {
		t.Fatal("WebView2 did not create a child window under the POC host")
	}
	t.Log("navigating to test page")
	if err := host.NavigateToString(ctx, TestPageHTML); err != nil {
		t.Fatalf("navigate to POC test page: %v", err)
	}
	t.Log("navigated to POC test page")
	t.Log("checking page metadata")
	titleRaw, err := host.Eval(ctx, `document.title`)
	if err != nil {
		t.Fatalf("read POC title: %v", err)
	}
	bodyRaw, err := host.Eval(ctx, `document.body.innerText`)
	if err != nil {
		t.Fatalf("read POC body text: %v", err)
	}
	if strings.Trim(titleRaw, `"`) != "Walle WebView2 POC" || !strings.Contains(bodyRaw, "交互测试") {
		t.Fatalf("POC page title/text = %q / %q", titleRaw, bodyRaw)
	}

	if _, err := host.Eval(ctx, `document.getElementById('counter').click()`); err != nil {
		t.Fatalf("click POC test button: %v", err)
	}
	counterRaw, err := host.Eval(ctx, `document.getElementById('result').textContent`)
	if err != nil {
		t.Fatalf("read POC counter: %v", err)
	}
	if strings.Trim(counterRaw, `"`) != "1" {
		t.Fatalf("POC counter = %s, want 1", counterRaw)
	}
	if _, err := host.Eval(ctx, `(() => { const input = document.getElementById('echo'); input.value = '中文输入'; input.dispatchEvent(new Event('input', {bubbles: true})); })()`); err != nil {
		t.Fatalf("fill POC test input: %v", err)
	}
	echoRaw, err := host.Eval(ctx, `document.getElementById('echo-result').textContent`)
	if err != nil {
		t.Fatalf("read POC input result: %v", err)
	}
	if strings.Trim(echoRaw, `"`) != "中文输入" {
		t.Fatalf("POC input result = %s, want 中文输入", echoRaw)
	}

	security, err := host.SecurityReport(ctx)
	if err != nil {
		t.Fatalf("read POC security report: %v", err)
	}
	if security.WailsBindingPresent || security.RuntimeBindingPresent {
		t.Fatalf("POC page unexpectedly received Wails host bindings: %+v", security)
	}
	if security.WebMessageEnabled || security.DevToolsEnabled || security.HostObjectsAllowed {
		t.Fatalf("POC security settings are not isolated: %+v", security)
	}

	metrics, err := host.Metrics(ctx)
	if err != nil {
		t.Fatalf("measure WebView2 POC resources: %v", err)
	}
	if metrics.BrowserProcessID == 0 || metrics.ProcessCount < 1 || metrics.WorkingSetBytes == 0 {
		t.Fatalf("POC metrics = %+v", metrics)
	}
	t.Logf("POC metrics: start_ms=%d processes=%d working_set_mib=%.1f cpu_percent=%.2f", metrics.StartDurationMS, metrics.ProcessCount, float64(metrics.WorkingSetBytes)/1024/1024, metrics.CPUPercent)

	if err := host.Navigate(ctx, server.URL); err != nil {
		t.Fatalf("navigate to HTTP test page: %v", err)
	}
	titleRaw, err = host.Eval(ctx, `document.title`)
	if err != nil {
		t.Fatalf("read HTTP title: %v", err)
	}
	bodyRaw, err = host.Eval(ctx, `document.body.innerText`)
	if err != nil {
		t.Fatalf("read HTTP body text: %v", err)
	}
	if strings.Trim(titleRaw, `"`) != "POC HTTP page" || !strings.Contains(bodyRaw, "HTTP navigation works") {
		t.Fatalf("HTTP page title/text = %q / %q", titleRaw, bodyRaw)
	}
}

func TestWindowsRealWebView2MultiTabLifecycle(t *testing.T) {
	if os.Getenv("WALLE_WEBVIEW2_POC_INTEGRATION") != "1" {
		t.Skip("set WALLE_WEBVIEW2_POC_INTEGRATION=1 to run the real Windows WebView2 POC test")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/second" {
			_, _ = fmt.Fprint(w, `<!doctype html><html><head><title>Second tab</title></head><body><main>second page</main></body></html>`)
			return
		}
		_, _ = fmt.Fprint(w, `<!doctype html><html><head><title>First tab</title></head><body><main>first page</main></body></html>`)
	}))
	defer server.Close()

	ui := newPocTestUI(t)
	defer ui.close()
	var hostHWND uintptr
	ui.invoke(func() { hostHWND = ui.createWindow(t) })
	host := NewHost("", zap.NewNop())
	defer func() {
		t.Log("stopping WebView2 runtime")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := host.Stop(ctx); err != nil {
			t.Errorf("stop WebView2 runtime: %v", err)
		}
		t.Log("WebView2 runtime stopped")
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := host.Start(ctx, hostHWND, Rect{X: 20, Y: 20, Width: 760, Height: 520}, ui.invoke); err != nil {
		t.Fatalf("start WebView2 runtime: %v", err)
	}
	t.Log("WebView2 runtime started")
	firstID, err := host.OpenPage(ctx, server.URL)
	if err != nil {
		t.Fatalf("open first tab: %v", err)
	}
	t.Log("opened first tab")
	secondID, err := host.OpenPage(ctx, server.URL+"/second")
	if err != nil {
		t.Fatalf("open second tab: %v", err)
	}
	if firstID == secondID {
		t.Fatal("tabs reused the same controller identity")
	}
	if err := host.SetPageZoomFactor(ctx, firstID, 1.25); err != nil {
		t.Fatalf("set first tab zoom: %v", err)
	}
	if err := host.SetPageZoomFactor(ctx, secondID, 0.8); err != nil {
		t.Fatalf("set second tab zoom: %v", err)
	}
	pages := host.Pages()
	if len(pages) != 3 || !pages[2].Active || pages[2].ID != secondID {
		t.Fatalf("pages after open = %+v", pages)
	}
	if pages[1].ID != firstID || pages[1].Title != "First tab" || pages[2].Title != "Second tab" {
		t.Fatalf("page metadata after open = %+v", pages)
	}
	if pages[0].ZoomFactor != DefaultZoomFactor || pages[1].ZoomFactor != 1.25 || pages[2].ZoomFactor != 0.8 {
		t.Fatalf("per-tab zoom after open = %+v", pages)
	}
	if actual := readPageZoomFactorOnUI(t, host, firstID); math.Abs(actual-1.25) > 0.0001 {
		t.Fatalf("first controller zoom after set = %v, want 1.25", actual)
	}
	if actual := readPageZoomFactorOnUI(t, host, secondID); math.Abs(actual-0.8) > 0.0001 {
		t.Fatalf("second controller zoom after set = %v, want 0.8", actual)
	}
	if err := host.ActivatePage(ctx, firstID); err != nil {
		t.Fatalf("activate first tab: %v", err)
	}
	if status := host.Status(); status.Title != "First tab" || !strings.HasSuffix(status.URL, "/") && status.URL != server.URL {
		t.Fatalf("active status = %+v", status)
	}
	if err := host.NavigatePage(ctx, firstID, server.URL+"/first"); err != nil {
		t.Fatalf("navigate first tab after zoom: %v", err)
	}
	pages = host.Pages()
	if pages[1].ZoomFactor != 1.25 || pages[2].ZoomFactor != 0.8 {
		t.Fatalf("per-tab zoom after navigation = %+v", pages)
	}
	if actual := readPageZoomFactorOnUI(t, host, firstID); math.Abs(actual-1.25) > 0.0001 {
		t.Fatalf("first controller zoom after navigation = %v, want 1.25", actual)
	}
	if actual := readPageZoomFactorOnUI(t, host, secondID); math.Abs(actual-0.8) > 0.0001 {
		t.Fatalf("second controller zoom after navigation = %v, want 0.8", actual)
	}
	if err := host.ClosePage(ctx, secondID); err != nil {
		t.Fatalf("close second tab: %v", err)
	}
	pages = host.Pages()
	if len(pages) != 2 || pages[1].ID != firstID || !pages[1].Active {
		t.Fatalf("pages after close = %+v", pages)
	}
	thirdID, err := host.OpenPage(ctx, "about:blank")
	if err != nil {
		t.Fatalf("reopen blank tab: %v", err)
	}
	if thirdID == secondID {
		t.Fatal("closed tab identity was reused")
	}
	thirdPage := host.Pages()[2]
	if thirdPage.ID != thirdID || thirdPage.URL != "about:blank" || thirdPage.Title == "Second tab" {
		t.Fatalf("reopened blank tab metadata = %+v", thirdPage)
	}
	thirdBody, err := host.Eval(ctx, `document.body.innerText`)
	if err != nil {
		t.Fatalf("read reopened blank tab: %v", err)
	}
	if strings.Contains(thirdBody, "second page") {
		t.Fatalf("closed page content leaked into blank tab: %+v", thirdPage)
	}
}

type pocTestUI struct {
	invokeCh chan func()
	stopCh   chan struct{}
	done     chan struct{}
}

func newPocTestUI(t *testing.T) *pocTestUI {
	t.Helper()
	ui := &pocTestUI{invokeCh: make(chan func()), stopCh: make(chan struct{}), done: make(chan struct{})}
	go func() {
		runtime.LockOSThread()
		if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
			t.Errorf("CoInitializeEx: %v", err)
		}
		defer windows.CoUninitialize()
		defer close(ui.done)
		for {
			select {
			case <-ui.stopCh:
				return
			case fn := <-ui.invokeCh:
				fn()
			default:
			}
			var msg w32.MSG
			if w32.PeekMessage(&msg, 0, 0, 0, w32.PM_REMOVE) {
				w32.TranslateMessage(&msg)
				w32.DispatchMessage(&msg)
			}
			time.Sleep(time.Millisecond)
		}
	}()
	return ui
}

func (u *pocTestUI) invoke(fn func()) {
	done := make(chan struct{})
	u.invokeCh <- func() {
		defer close(done)
		fn()
	}
	<-done
}

func (u *pocTestUI) close() {
	close(u.stopCh)
	<-u.done
}

func (u *pocTestUI) createWindow(t *testing.T) uintptr {
	t.Helper()
	className, err := w32.StringToUTF16(fmt.Sprintf("WalleWebView2PocTest_%d", time.Now().UnixNano()))
	if err != nil {
		t.Fatal(err)
	}
	title, err := w32.StringToUTF16("Walle WebView2 POC host")
	if err != nil {
		t.Fatal(err)
	}
	procDef := windows.NewLazySystemDLL("user32.dll").NewProc("DefWindowProcW")
	class := w32.WNDCLASSEX{
		Size:       uint32(unsafe.Sizeof(w32.WNDCLASSEX{})),
		Style:      w32.CS_HREDRAW | w32.CS_VREDRAW,
		WndProc:    procDef.Addr(),
		Instance:   w32.GetModuleHandle(""),
		Background: w32.GetSysColorBrush(w32.COLOR_WINDOW),
		ClassName:  &className[0],
	}
	if w32.RegisterClassEx(&class) == 0 {
		t.Fatal("register POC test window class")
	}
	handle := w32.CreateWindowEx(0, &className[0], &title[0], w32.WS_OVERLAPPEDWINDOW,
		40, 40, 900, 640, 0, 0, w32.GetModuleHandle(""), nil)
	if handle == 0 {
		t.Fatal("create POC test window")
	}
	w32.ShowWindow(handle, w32.SW_SHOW)
	return uintptr(handle)
}

func readPageZoomFactorOnUI(t *testing.T, host *Host, pageID string) float64 {
	t.Helper()
	host.mu.Lock()
	page := host.pages[pageID]
	host.mu.Unlock()
	if page == nil {
		t.Fatalf("page %q not found", pageID)
	}
	page.mu.Lock()
	controller := page.controller
	page.mu.Unlock()
	if controller == nil {
		t.Fatalf("page %q has no controller", pageID)
	}
	var actual float64
	if err := host.uiCall(func() error {
		var err error
		actual, err = controller.getFloat64(controllerGetZoomFactor)
		return err
	}); err != nil {
		t.Fatalf("read controller zoom for %q: %v", pageID, err)
	}
	return actual
}

func countChildWindows(parent uintptr) int {
	count := 0
	callback := windows.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
		count++
		return 1
	})
	windows.EnumChildWindows(windows.HWND(parent), callback, nil)
	return count
}

func countVisibleChildWindows(parent uintptr) int {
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
