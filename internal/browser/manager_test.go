package browser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"

	"walle-agent/internal/browser/webview2poc"
)

type fakeWebViewRuntime struct {
	mu       sync.Mutex
	config   webview2poc.RuntimeConfig
	status   webview2poc.Status
	pages    map[string]webview2poc.PageInfo
	order    []string
	active   string
	next     int
	startErr error
	stopErr  error
	openErr  error
	readErr  error
	starts   int
	stops    int
	onChange webview2poc.ChangeHandler
}

func newFakeWebViewRuntime() *fakeWebViewRuntime {
	return &fakeWebViewRuntime{
		status: webview2poc.Status{State: webview2poc.StateStopped, Message: "stopped", UpdatedAt: time.Now()},
		pages:  make(map[string]webview2poc.PageInfo),
	}
}

func (f *fakeWebViewRuntime) Configure(config webview2poc.RuntimeConfig) error {
	f.mu.Lock()
	f.config = config
	f.mu.Unlock()
	return nil
}

func (f *fakeWebViewRuntime) StartRuntime(context.Context) error {
	f.mu.Lock()
	f.starts++
	if f.startErr != nil {
		f.status = webview2poc.Status{State: webview2poc.StateFailed, Message: "failed", UpdatedAt: time.Now()}
		err := f.startErr
		f.mu.Unlock()
		return err
	}
	f.status = webview2poc.Status{State: webview2poc.StateRunning, Ready: true, RuntimeVersion: "159.0-test", Message: "running", UpdatedAt: time.Now()}
	handler := f.onChange
	f.mu.Unlock()
	if handler != nil {
		handler(webview2poc.PageChange{Kind: webview2poc.RuntimeStarted})
	}
	return nil
}

func (f *fakeWebViewRuntime) Stop(context.Context) error {
	f.mu.Lock()
	f.stops++
	f.pages = make(map[string]webview2poc.PageInfo)
	f.order = nil
	f.active = ""
	f.status = webview2poc.Status{State: webview2poc.StateStopped, Message: "stopped", UpdatedAt: time.Now()}
	handler := f.onChange
	err := f.stopErr
	f.mu.Unlock()
	if handler != nil {
		handler(webview2poc.PageChange{Kind: webview2poc.RuntimeStopped})
	}
	return err
}

func (f *fakeWebViewRuntime) SetBounds(rect webview2poc.Rect) error {
	f.mu.Lock()
	f.config.Bounds = rect
	f.mu.Unlock()
	return nil
}

func (f *fakeWebViewRuntime) SetVisible(visible bool) error {
	f.mu.Lock()
	f.status.Visible = visible
	f.mu.Unlock()
	return nil
}

func (f *fakeWebViewRuntime) OpenPage(_ context.Context, rawURL string) (string, error) {
	f.mu.Lock()
	if f.openErr != nil {
		err := f.openErr
		f.mu.Unlock()
		return "", err
	}
	f.next++
	id := fmt.Sprintf("tab-%d", f.next)
	parsed, _ := url.Parse(rawURL)
	title := parsed.Hostname()
	if title == "" {
		title = "新标签页"
	}
	f.pages[id] = webview2poc.PageInfo{ID: id, Title: title, URL: rawURL, Active: true, UpdatedAt: time.Now()}
	for existingID, page := range f.pages {
		if existingID != id {
			page.Active = false
			f.pages[existingID] = page
		}
	}
	f.order = append(f.order, id)
	f.active = id
	f.status.URL = rawURL
	f.status.Title = title
	handler := f.onChange
	f.mu.Unlock()
	if handler != nil {
		handler(webview2poc.PageChange{Kind: webview2poc.PageOpened, ActivePageID: id})
	}
	return id, nil
}

func (f *fakeWebViewRuntime) ActivatePage(_ context.Context, pageID string) error {
	f.mu.Lock()
	page, ok := f.pages[pageID]
	if !ok {
		f.mu.Unlock()
		return webview2poc.ErrPageNotFound
	}
	for existingID, existing := range f.pages {
		existing.Active = existingID == pageID
		f.pages[existingID] = existing
	}
	f.active = pageID
	f.status.URL = page.URL
	f.status.Title = page.Title
	handler := f.onChange
	f.mu.Unlock()
	if handler != nil {
		handler(webview2poc.PageChange{Kind: webview2poc.PageActivated, ActivePageID: pageID})
	}
	return nil
}

func (f *fakeWebViewRuntime) ClosePage(_ context.Context, pageID string) error {
	f.mu.Lock()
	if _, ok := f.pages[pageID]; !ok {
		f.mu.Unlock()
		return webview2poc.ErrPageNotFound
	}
	delete(f.pages, pageID)
	for index, id := range f.order {
		if id != pageID {
			continue
		}
		f.order = append(f.order[:index], f.order[index+1:]...)
		if f.active == pageID {
			f.active = ""
			if len(f.order) > 0 {
				nextIndex := min(index, len(f.order)-1)
				f.active = f.order[nextIndex]
				next := f.pages[f.active]
				next.Active = true
				f.pages[f.active] = next
				f.status.URL = next.URL
				f.status.Title = next.Title
			}
		}
		break
	}
	handler := f.onChange
	active := f.active
	f.mu.Unlock()
	if handler != nil {
		handler(webview2poc.PageChange{Kind: webview2poc.PageClosed, ActivePageID: active})
	}
	return nil
}

func (f *fakeWebViewRuntime) NavigatePage(_ context.Context, pageID, rawURL string) error {
	f.mu.Lock()
	page, ok := f.pages[pageID]
	if !ok {
		f.mu.Unlock()
		return webview2poc.ErrPageNotFound
	}
	page.URL = rawURL
	page.CanGoBack = true
	f.pages[pageID] = page
	if f.active == pageID {
		f.status.URL = rawURL
	}
	handler := f.onChange
	active := f.active
	f.mu.Unlock()
	if handler != nil {
		handler(webview2poc.PageChange{Kind: webview2poc.PageUpdated, ActivePageID: active})
	}
	return nil
}

func (f *fakeWebViewRuntime) ReloadPage(context.Context, string) error { return nil }

func (f *fakeWebViewRuntime) GoBackPage(_ context.Context, pageID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	page := f.pages[pageID]
	page.CanGoBack = false
	f.pages[pageID] = page
	return nil
}

func (f *fakeWebViewRuntime) ReadPageByID(_ context.Context, pageID string) (webview2poc.Page, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readErr != nil {
		return webview2poc.Page{}, f.readErr
	}
	page, ok := f.pages[pageID]
	if !ok {
		return webview2poc.Page{}, webview2poc.ErrPageNotFound
	}
	return webview2poc.Page{URL: page.URL, Title: page.Title, Text: "safe page text"}, nil
}

func (f *fakeWebViewRuntime) ScreenshotByID(context.Context, string) (string, error) {
	return "data:image/png;base64,c2NyZWVuc2hvdA==", nil
}

func (f *fakeWebViewRuntime) Pages() []webview2poc.PageInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	pages := make([]webview2poc.PageInfo, 0, len(f.order))
	for _, id := range f.order {
		pages = append(pages, f.pages[id])
	}
	return pages
}

func (f *fakeWebViewRuntime) Status() webview2poc.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakeWebViewRuntime) SetChangeHandler(handler webview2poc.ChangeHandler) {
	f.mu.Lock()
	f.onChange = handler
	f.mu.Unlock()
}

func newTestManagerWithRuntime(t *testing.T, runtime *fakeWebViewRuntime) *Manager {
	manager := NewManager(t.TempDir(), zap.NewNop())
	manager.hostFactory = func(string, *zap.Logger) webViewRuntime { return runtime }
	manager.detectRuntime = func() (string, error) { return "159.0-test", nil }
	manager.SetHostProvider(func() (HostConfig, error) {
		return HostConfig{Parent: 100, Bounds: SurfaceRect{Width: 800, Height: 600}, InvokeSync: func(fn func()) { fn() }}, nil
	})
	return manager
}

func TestManagerWebView2LifecycleAndTabs(t *testing.T) {
	runtime := newFakeWebViewRuntime()
	manager := newTestManagerWithRuntime(t, runtime)
	ctx := context.Background()
	status, err := manager.Start(ctx)
	if err != nil || status.State != StateRunning || status.Browser != "WebView2" {
		t.Fatalf("start = %+v, %v", status, err)
	}
	snapshot, err := manager.OpenTab(ctx, "example.com")
	if err != nil || len(snapshot.Tabs) != 1 || snapshot.Tabs[0].URL != "https://example.com" {
		t.Fatalf("open = %+v, %v", snapshot, err)
	}
	tabID := snapshot.ActiveTabID
	if _, err := manager.Navigate(ctx, tabID, "https://example.com/next"); err != nil {
		t.Fatal(err)
	}
	page, err := manager.ReadPage(ctx, tabID)
	if err != nil || page.Text != "safe page text" || !page.PreviewAvailable {
		t.Fatalf("read = %+v, %v", page, err)
	}
	if _, err := manager.GoBack(ctx, tabID); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.CloseTab(ctx, tabID); err != nil {
		t.Fatal(err)
	}
	snapshot, err = manager.Workspace(ctx)
	if err != nil || len(snapshot.Tabs) != 0 {
		t.Fatalf("workspace after close = %+v, %v", snapshot, err)
	}
	if _, err := manager.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if runtime.starts != 1 || runtime.stops != 1 {
		t.Fatalf("runtime calls = starts %d, stops %d", runtime.starts, runtime.stops)
	}
}

func TestManagerRejectsUnsafeURLBeforeStartingRuntime(t *testing.T) {
	runtime := newFakeWebViewRuntime()
	manager := newTestManagerWithRuntime(t, runtime)
	if _, err := manager.OpenTab(context.Background(), "javascript:alert(1)"); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("error = %v, want ErrInvalidURL", err)
	}
	if runtime.starts != 0 || len(runtime.Pages()) != 0 {
		t.Fatal("unsafe URL started runtime or created a tab")
	}
}

func TestManagerPublishesSafeSnapshotWithoutPageContent(t *testing.T) {
	runtime := newFakeWebViewRuntime()
	manager := newTestManagerWithRuntime(t, runtime)
	var snapshots []Snapshot
	manager.SetChangeHandler(func(snapshot Snapshot) { snapshots = append(snapshots, snapshot) })
	if _, err := manager.OpenTab(context.Background(), "https://example.com"); err != nil {
		t.Fatal(err)
	}
	if len(snapshots) == 0 {
		t.Fatal("no change snapshot published")
	}
	encoded := fmt.Sprintf("%+v", snapshots)
	if strings.Contains(encoded, "safe page text") || strings.Contains(encoded, "screenshotDataUrl") {
		t.Fatalf("snapshot leaked page content: %s", encoded)
	}
}

func TestManagerMapsUnsupportedRuntimeToUnavailable(t *testing.T) {
	runtime := newFakeWebViewRuntime()
	runtime.startErr = webview2poc.ErrUnsupported
	manager := newTestManagerWithRuntime(t, runtime)
	manager.detectRuntime = func() (string, error) { return "", webview2poc.ErrUnsupported }
	if _, err := manager.Start(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("error = %v, want ErrUnavailable", err)
	}
	if status := manager.Status(); status.State != StateFailed || status.Available {
		t.Fatalf("status = %+v", status)
	}
}

func TestManagerEnforcesTabLimit(t *testing.T) {
	runtime := newFakeWebViewRuntime()
	manager := newTestManagerWithRuntime(t, runtime)
	for index := 0; index < maxManagedTabs; index++ {
		if _, err := manager.OpenTab(context.Background(), fmt.Sprintf("https://example.com/%d", index)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := manager.OpenTab(context.Background(), "https://example.com/limit"); !errors.Is(err, ErrTabLimit) {
		t.Fatalf("error = %v, want ErrTabLimit", err)
	}
}

func TestManagerConfigureHostUpdatesBounds(t *testing.T) {
	runtime := newFakeWebViewRuntime()
	manager := newTestManagerWithRuntime(t, runtime)
	if _, err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	config := HostConfig{Parent: 100, Bounds: SurfaceRect{X: 0, Y: 0, Width: 640, Height: 480}, InvokeSync: func(fn func()) { fn() }}
	if err := manager.ConfigureHost(config); err != nil {
		t.Fatal(err)
	}
	runtime.mu.Lock()
	bounds := runtime.config.Bounds
	runtime.mu.Unlock()
	if bounds.Width != 640 || bounds.Height != 480 {
		t.Fatalf("bounds = %+v", bounds)
	}
}
