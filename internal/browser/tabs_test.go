package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

type fakeTabConnection struct {
	mu       sync.Mutex
	calls    []string
	targets  map[string]cdpTargetInfo
	order    []string
	nextID   int
	sessions map[string]string
	content  map[string]pageContent
	history  map[string]cdpNavigationHistory
	active   string
	errors   map[string]error
	closed   bool
}

func newFakeTabConnection() *fakeTabConnection {
	return &fakeTabConnection{
		targets:  make(map[string]cdpTargetInfo),
		sessions: make(map[string]string),
		content:  make(map[string]pageContent),
		history:  make(map[string]cdpNavigationHistory),
		errors:   make(map[string]error),
	}
}

func (c *fakeTabConnection) Call(_ context.Context, method string, params any, result any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, method)
	if err := c.errors[method]; err != nil {
		return err
	}
	switch method {
	case "Browser.getVersion":
		return assignFakeResult(result, browserVersion{Product: "Chrome/Test", ProtocolVersion: "1.3"})
	case "Target.getTargets":
		infos := make([]cdpTargetInfo, 0, len(c.order))
		for _, id := range c.order {
			infos = append(infos, c.targets[id])
		}
		return assignFakeResult(result, cdpTargetList{TargetInfos: infos})
	case "Target.createTarget":
		values := params.(map[string]any)
		c.nextID++
		id := fmt.Sprintf("target-%d", c.nextID)
		pageURL, _ := values["url"].(string)
		c.targets[id] = cdpTargetInfo{TargetID: id, Type: "page", URL: pageURL}
		c.order = append(c.order, id)
		c.content[id] = pageContent{Title: "Example page", URL: pageURL, Text: "示例正文\n第二行"}
		c.history[id] = cdpNavigationHistory{CurrentIndex: 0, Entries: []struct {
			ID    int64  `json:"id"`
			URL   string `json:"url"`
			Title string `json:"title"`
		}{{ID: 1, URL: pageURL, Title: "Example page"}}}
		return assignFakeResult(result, cdpCreateTargetResult{TargetID: id})
	case "Target.attachToTarget":
		values := params.(map[string]any)
		targetID, _ := values["targetId"].(string)
		sessionID := "session-" + targetID
		c.sessions[sessionID] = targetID
		return assignFakeResult(result, cdpAttachTargetResult{SessionID: sessionID})
	case "Target.activateTarget":
		values := params.(map[string]any)
		c.active, _ = values["targetId"].(string)
		return nil
	case "Target.closeTarget":
		values := params.(map[string]any)
		targetID, _ := values["targetId"].(string)
		if _, ok := c.targets[targetID]; !ok {
			return assignFakeResult(result, map[string]bool{"success": false})
		}
		delete(c.targets, targetID)
		delete(c.content, targetID)
		delete(c.history, targetID)
		for index, id := range c.order {
			if id == targetID {
				c.order = append(c.order[:index], c.order[index+1:]...)
				break
			}
		}
		return assignFakeResult(result, map[string]bool{"success": true})
	default:
		return fmt.Errorf("unexpected CDP method %s", method)
	}
}

func (c *fakeTabConnection) CallSession(_ context.Context, sessionID, method string, params any, result any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, "session:"+method)
	if err := c.errors[method]; err != nil {
		return err
	}
	targetID := c.sessions[sessionID]
	switch method {
	case "Page.enable", "Runtime.enable", "Page.reload":
		return nil
	case "Page.navigate":
		values := params.(map[string]any)
		pageURL, _ := values["url"].(string)
		c.updateNavigationLocked(targetID, pageURL)
		return assignFakeResult(result, cdpNavigateResult{})
	case "Page.getNavigationHistory":
		return assignFakeResult(result, c.history[targetID])
	case "Page.navigateToHistoryEntry":
		values := params.(map[string]any)
		entryID := fakeInt64(values["entryId"])
		history := c.history[targetID]
		for index, entry := range history.Entries {
			if entry.ID == entryID {
				history.CurrentIndex = index
				c.history[targetID] = history
				content := c.content[targetID]
				content.URL = entry.URL
				c.content[targetID] = content
				c.targets[targetID] = cdpTargetInfo{TargetID: targetID, Type: "page", URL: entry.URL, Title: entry.Title}
				break
			}
		}
		return nil
	case "Runtime.evaluate":
		values := params.(map[string]any)
		expression, _ := values["expression"].(string)
		switch {
		case strings.Contains(expression, "new Promise"):
			return assignFakeResult(result, map[string]any{"result": map[string]any{"value": "complete"}})
		case strings.Contains(expression, "text: raw.slice"):
			return assignFakeResult(result, map[string]any{"result": map[string]any{"value": c.content[targetID]}})
		case strings.Contains(expression, "readyState: document.readyState"):
			content := c.content[targetID]
			return assignFakeResult(result, map[string]any{"result": map[string]any{"value": map[string]string{
				"title": content.Title, "url": content.URL, "readyState": "complete",
			}}})
		default:
			return fmt.Errorf("unexpected Runtime.evaluate expression")
		}
	case "Page.captureScreenshot":
		return assignFakeResult(result, map[string]string{"data": "c2NyZWVuc2hvdA=="})
	default:
		return fmt.Errorf("unexpected session CDP method %s", method)
	}
}

func (c *fakeTabConnection) updateNavigationLocked(targetID, pageURL string) {
	content := c.content[targetID]
	content.URL = pageURL
	c.content[targetID] = content
	c.targets[targetID] = cdpTargetInfo{TargetID: targetID, Type: "page", URL: pageURL, Title: content.Title}
	history := c.history[targetID]
	history.Entries = append(history.Entries, struct {
		ID    int64  `json:"id"`
		URL   string `json:"url"`
		Title string `json:"title"`
	}{ID: int64(len(history.Entries) + 1), URL: pageURL, Title: content.Title})
	history.CurrentIndex = len(history.Entries) - 1
	c.history[targetID] = history
}

func (c *fakeTabConnection) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	return nil
}

func (c *fakeTabConnection) hasCall(want string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, call := range c.calls {
		if call == want {
			return true
		}
	}
	return false
}

func assignFakeResult(result, value any) error {
	if result == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, result)
}

func fakeInt64(value any) int64 {
	switch typed := value.(type) {
	case int:
		return int64(typed)
	case int64:
		return typed
	case float64:
		return int64(typed)
	default:
		return 0
	}
}

func TestManagerTabLifecycleAndPageRead(t *testing.T) {
	process := newFakeProcess("ws://127.0.0.1:9222/devtools/browser/test-id")
	conn := newFakeTabConnection()
	manager := newTestManagerWithConnection(t, process, conn)
	if _, err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	snapshot, err := manager.OpenTab(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Tabs) != 1 || snapshot.ActiveTabID == "" {
		t.Fatalf("open snapshot = %+v", snapshot)
	}
	tabID := snapshot.ActiveTabID
	if snapshot.Tabs[0].URL != "https://example.com" || snapshot.Tabs[0].Title != "Example page" {
		t.Fatalf("tab = %+v", snapshot.Tabs[0])
	}

	if _, err := manager.Navigate(context.Background(), tabID, "https://example.com/next"); err != nil {
		t.Fatal(err)
	}
	page, err := manager.ReadPage(context.Background(), tabID)
	if err != nil {
		t.Fatal(err)
	}
	if page.URL != "https://example.com/next" || !strings.Contains(page.Text, "示例正文") || !page.PreviewAvailable {
		t.Fatalf("page = %+v", page)
	}
	if !strings.HasPrefix(page.ScreenshotDataURL, "data:image/jpeg;base64,") {
		t.Fatalf("screenshot = %q", page.ScreenshotDataURL)
	}

	snapshot, err = manager.GoBack(context.Background(), tabID)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Tabs[0].URL != "https://example.com" || snapshot.Tabs[0].CanGoBack {
		t.Fatalf("back tab = %+v", snapshot.Tabs[0])
	}
	if _, err := manager.CloseTab(context.Background(), tabID); err != nil {
		t.Fatal(err)
	}
	snapshot, err = manager.Workspace(context.Background())
	if err != nil || len(snapshot.Tabs) != 0 {
		t.Fatalf("closed snapshot = %+v, %v", snapshot, err)
	}
	if _, err := manager.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestManagerRejectsUnsafePageURLBeforeCreatingTarget(t *testing.T) {
	process := newFakeProcess("ws://127.0.0.1:9222/devtools/browser/test-id")
	conn := newFakeTabConnection()
	manager := newTestManagerWithConnection(t, process, conn)
	if _, err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.OpenTab(context.Background(), "javascript:alert(1)"); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("error = %v, want ErrInvalidURL", err)
	}
	if conn.hasCall("Target.createTarget") {
		t.Fatal("unsafe URL created a browser target")
	}
	if _, err := manager.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestManagerWorkspaceSynchronizesTargetsAndEmitsSafeSnapshots(t *testing.T) {
	process := newFakeProcess("ws://127.0.0.1:9222/devtools/browser/test-id")
	conn := newFakeTabConnection()
	manager := newTestManagerWithConnection(t, process, conn)
	var snapshots []Snapshot
	manager.SetChangeHandler(func(snapshot Snapshot) { snapshots = append(snapshots, snapshot) })
	if _, err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	conn.mu.Lock()
	conn.targets["external-target"] = cdpTargetInfo{TargetID: "external-target", Type: "page", URL: "https://example.org", Title: "External"}
	conn.order = append(conn.order, "external-target")
	conn.mu.Unlock()
	snapshot, err := manager.Workspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Tabs) != 1 || snapshot.Tabs[0].ID != "external-target" {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	if len(snapshots) == 0 || snapshots[len(snapshots)-1].Revision != snapshot.Revision {
		t.Fatalf("snapshots = %+v, current = %+v", snapshots, snapshot)
	}
	encoded, err := json.Marshal(snapshots)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "示例正文") || strings.Contains(string(encoded), "screenshotDataUrl") {
		t.Fatalf("snapshot leaked page content: %s", encoded)
	}
	if _, err := manager.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestManagerReturnsSafePageReadError(t *testing.T) {
	process := newFakeProcess("ws://127.0.0.1:9222/devtools/browser/test-id")
	conn := newFakeTabConnection()
	manager := newTestManagerWithConnection(t, process, conn)
	if _, err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snapshot, err := manager.OpenTab(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	conn.mu.Lock()
	conn.errors["Runtime.evaluate"] = errors.New("secret page content")
	conn.mu.Unlock()
	if _, err := manager.ReadPage(context.Background(), snapshot.ActiveTabID); !errors.Is(err, ErrPageReadFailed) {
		t.Fatalf("error = %v, want ErrPageReadFailed", err)
	}
	if _, err := manager.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestManagerCleansUpTargetWhenAttachFails(t *testing.T) {
	process := newFakeProcess("ws://127.0.0.1:9222/devtools/browser/test-id")
	conn := newFakeTabConnection()
	manager := newTestManagerWithConnection(t, process, conn)
	if _, err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	conn.mu.Lock()
	conn.errors["Target.attachToTarget"] = errors.New("attach failed")
	conn.mu.Unlock()
	if _, err := manager.OpenTab(context.Background(), "example.com"); !errors.Is(err, ErrTabOperationFailed) {
		t.Fatalf("error = %v, want ErrTabOperationFailed", err)
	}
	if !conn.hasCall("Target.closeTarget") {
		t.Fatal("failed attach left the created target open")
	}
	if _, err := manager.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}
