package browser

import (
	"net/url"
	"strings"

	"walle-agent/internal/browser/webview2poc"
)

const maxManagedTabs = webview2poc.MaxManagedPages

func tabTitle(pageURL, title string) string {
	title = strings.TrimSpace(title)
	if title != "" {
		return title
	}
	parsed, err := url.Parse(strings.TrimSpace(pageURL))
	if err == nil && parsed.Hostname() != "" {
		return parsed.Hostname()
	}
	if strings.EqualFold(strings.TrimSpace(pageURL), "about:blank") {
		return "新标签页"
	}
	return "未命名网页"
}
