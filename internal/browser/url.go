package browser

import (
	"fmt"
	"net/url"
	"strings"
)

func normalizePageURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "about:blank" {
		return "about:blank", nil
	}
	if len(raw) > 4096 || strings.ContainsAny(raw, "\r\n\t") {
		return "", newBrowserError(ErrInvalidURL, "browser_url_invalid", "页面地址无效", fmt.Errorf("invalid page url"))
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.User != nil || parsed.Hostname() == "" {
		return "", newBrowserError(ErrInvalidURL, "browser_url_invalid", "页面地址无效", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", newBrowserError(ErrInvalidURL, "browser_url_rejected", "仅支持打开 HTTP 或 HTTPS 网页", fmt.Errorf("unsupported page scheme"))
	}
	return parsed.String(), nil
}
