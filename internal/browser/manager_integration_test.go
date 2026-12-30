package browser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
)

func TestRealBrowserSmoke(t *testing.T) {
	if os.Getenv("WALLE_BROWSER_INTEGRATION") != "1" {
		t.Skip("set WALLE_BROWSER_INTEGRATION=1 to run the real browser smoke test")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><head><title>Walle B1 smoke</title></head><body><main><h1>浏览器阅读冒烟</h1><p>动态页面正文可读取。</p></main></body></html>`)
	}))
	defer server.Close()
	manager := NewManager(t.TempDir(), zap.NewNop())
	manager.headless = true
	manager.startupTimeout = 20 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	status, err := manager.Start(ctx)
	if err != nil {
		t.Fatalf("start real browser: %v", err)
	}
	if status.State != StateRunning || !status.Connected {
		t.Fatalf("real browser status = %+v", status)
	}
	cancel()
	if current := manager.Status(); current.State != StateRunning || !current.Connected {
		t.Fatalf("browser stopped when start request context ended: %+v", current)
	}
	t.Logf("real browser connected: browser=%s product=%s", status.Browser, status.Product)

	pageCtx, pageCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer pageCancel()
	snapshot, err := manager.OpenTab(pageCtx, server.URL)
	if err != nil {
		t.Fatalf("open real browser tab: %v", err)
	}
	if len(snapshot.Tabs) != 1 || snapshot.ActiveTabID == "" {
		t.Fatalf("real browser tabs = %+v", snapshot)
	}
	page, err := manager.ReadPage(pageCtx, snapshot.ActiveTabID)
	if err != nil {
		t.Fatalf("read real browser page: %v", err)
	}
	if page.Title != "Walle B1 smoke" || !strings.Contains(page.Text, "动态页面正文可读取") {
		t.Fatalf("real browser page = title %q, text %q", page.Title, page.Text)
	}
	if !page.PreviewAvailable || !strings.HasPrefix(page.ScreenshotDataURL, "data:image/jpeg;base64,") {
		t.Fatalf("real browser preview unavailable: %+v", page.PreviewAvailable)
	}
	if _, err := manager.CloseTab(pageCtx, snapshot.ActiveTabID); err != nil {
		t.Fatalf("close real browser tab: %v", err)
	}
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer stopCancel()
	if _, err := manager.Stop(stopCtx); err != nil {
		t.Fatalf("stop real browser: %v", err)
	}
}
