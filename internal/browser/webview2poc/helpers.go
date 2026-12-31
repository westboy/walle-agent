package webview2poc

import (
	"fmt"
	"math"
	"net/url"
	"strings"
)

func validatePageURL(rawURL string) error {
	pageURL := strings.TrimSpace(rawURL)
	if pageURL == "" {
		return fmt.Errorf("%w: 地址不能为空", ErrInvalidURL)
	}
	parsed, err := url.Parse(pageURL)
	if err != nil {
		return fmt.Errorf("%w: 地址格式无效", ErrInvalidURL)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
		if parsed.Host == "" {
			return fmt.Errorf("%w: HTTP 地址缺少主机", ErrInvalidURL)
		}
		return nil
	case "about":
		if strings.EqualFold(pageURL, "about:blank") {
			return nil
		}
	}
	return fmt.Errorf("%w: 仅允许 http、https 和 about:blank", ErrInvalidURL)
}

func validRect(rect Rect) bool {
	if rect.Width <= 0 || rect.Height <= 0 {
		return false
	}
	const (
		minInt32 = -1 << 31
		maxInt32 = 1<<31 - 1
	)
	if rect.X < minInt32 || rect.X > maxInt32 || rect.Y < minInt32 || rect.Y > maxInt32 {
		return false
	}
	if rect.Width > maxInt32 || rect.Height > maxInt32 {
		return false
	}
	right := int64(rect.X) + int64(rect.Width)
	bottom := int64(rect.Y) + int64(rect.Height)
	return right <= maxInt32 && bottom <= maxInt32
}

func validZoomFactor(factor float64) bool {
	return !math.IsNaN(factor) && !math.IsInf(factor, 0) && factor >= MinZoomFactor && factor <= MaxZoomFactor
}

func boolValue(value bool) uintptr {
	if value {
		return 1
	}
	return 0
}
