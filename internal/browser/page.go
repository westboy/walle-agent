package browser

import (
	"context"
	"fmt"
	"strings"

	"go.uber.org/zap"
)

// ReadPage 读取当前标签页的正文与可视区域快照，供桌面侧边栏只读展示。
func (m *Manager) ReadPage(ctx context.Context, tabID string) (Page, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Page{}, cancelledBrowserError(ctx)
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	host := m.host
	running := m.state == StateRunning
	m.mu.Unlock()
	if !running || host == nil {
		return Page{}, notRunningBrowserError()
	}
	tabID = strings.TrimSpace(tabID)
	page, err := host.ReadPageByID(ctx, tabID)
	if err != nil {
		return Page{}, wrapRuntimeError(ErrPageReadFailed, "browser_page_read_failed", "无法读取网页正文", err)
	}
	previewAvailable := false
	screenshotDataURL := ""
	if image, err := host.ScreenshotByID(ctx, tabID); err == nil && strings.TrimSpace(image) != "" {
		previewAvailable = true
		screenshotDataURL = image
	} else if err != nil {
		m.logger.Warn("browser.preview_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
	}
	title := tabTitle(page.URL, page.Title)
	m.publishChange()
	return Page{
		TabID:             tabID,
		URL:               page.URL,
		Title:             title,
		Text:              page.Text,
		Truncated:         page.Truncated,
		ScreenshotDataURL: screenshotDataURL,
		PreviewAvailable:  previewAvailable,
		CapturedAt:        m.now().UTC(),
	}, nil
}
