package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"go.uber.org/zap"
)

const maxPageTextChars = 60000

type pageContent struct {
	Title     string `json:"title"`
	URL       string `json:"url"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

// ReadPage 读取当前标签页的正文与可视区域快照，供桌面侧边栏只读展示。
func (m *Manager) ReadPage(ctx context.Context, tabID string) (Page, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Page{}, cancelledBrowserError(ctx)
	}
	m.tabMu.Lock()
	defer m.tabMu.Unlock()
	session, tab, err := m.tabForOperation(tabID)
	if err != nil {
		return Page{}, err
	}
	sessionID, conn, err := m.ensureTabSession(ctx, session, tab)
	if err != nil {
		return Page{}, err
	}
	m.mu.Lock()
	loading := tab.tab.Loading
	m.mu.Unlock()
	if loading {
		if err := waitForPageReady(ctx, conn, sessionID); err != nil {
			return Page{}, err
		}
	}

	var evaluated struct {
		Result struct {
			Value pageContent `json:"value"`
		} `json:"result"`
		ExceptionDetails *json.RawMessage `json:"exceptionDetails"`
	}
	expression := `(() => {
		const title = document.title || '';
		const url = location.href;
		const root = document.querySelector('article, main, [role="main"]') || document.body;
		if (!root) return { title, url, text: '', truncated: false };
		const clone = root.cloneNode(true);
		clone.querySelectorAll('script, style, noscript, svg, template, iframe, nav, footer, form, button, input, select, textarea, [aria-hidden="true"]').forEach((node) => node.remove());
		const raw = (clone.innerText || clone.textContent || '').replace(/\r/g, '').trim();
		const limit = 60000;
		return { title, url, text: raw.slice(0, limit), truncated: raw.length > limit };
	})()`
	if err := conn.CallSession(ctx, sessionID, "Runtime.evaluate", map[string]any{
		"expression":    expression,
		"returnByValue": true,
	}, &evaluated); err != nil {
		return Page{}, newBrowserError(ErrPageReadFailed, "browser_page_read_failed", "无法读取网页正文", err)
	}
	if evaluated.ExceptionDetails != nil {
		return Page{}, newBrowserError(ErrPageReadFailed, "browser_page_read_failed", "无法读取网页正文", nil)
	}
	content := evaluated.Result.Value
	if strings.TrimSpace(content.URL) == "" {
		content.URL = tab.tab.URL
	}
	content.Title = tabTitle(content.URL, content.Title)
	if len([]rune(content.Text)) > maxPageTextChars {
		content.Text = string([]rune(content.Text)[:maxPageTextChars])
		content.Truncated = true
	}

	previewAvailable := false
	screenshotDataURL := ""
	var screenshot struct {
		Data string `json:"data"`
	}
	if err := conn.CallSession(ctx, sessionID, "Page.captureScreenshot", map[string]any{
		"format":                "jpeg",
		"quality":               65,
		"fromSurface":           true,
		"captureBeyondViewport": false,
	}, &screenshot); err == nil && strings.TrimSpace(screenshot.Data) != "" {
		previewAvailable = true
		screenshotDataURL = "data:image/jpeg;base64," + screenshot.Data
	} else if err != nil {
		m.logger.Warn("browser.preview_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
	}

	m.mu.Lock()
	if m.session == session && m.tabs[tabID] == tab {
		tab.tab.Title = content.Title
		tab.tab.URL = content.URL
		tab.tab.Loading = false
		m.touchTabLocked(tab)
	}
	m.mu.Unlock()
	m.publishChange()

	return Page{
		TabID:             tabID,
		URL:               content.URL,
		Title:             content.Title,
		Text:              content.Text,
		Truncated:         content.Truncated,
		ScreenshotDataURL: screenshotDataURL,
		PreviewAvailable:  previewAvailable,
		CapturedAt:        m.now().UTC(),
	}, nil
}
