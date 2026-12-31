package webview2poc

import (
	"errors"
	"testing"
)

func TestValidatePageURL(t *testing.T) {
	allowed := []string{
		"http://example.com",
		"https://example.com/path?q=1",
		"about:blank",
		"ABOUT:blank",
	}
	for _, pageURL := range allowed {
		if err := validatePageURL(pageURL); err != nil {
			t.Errorf("validatePageURL(%q) returned error: %v", pageURL, err)
		}
	}

	blocked := []string{
		"",
		"file:///C:/Windows/win.ini",
		"javascript:alert(1)",
		"data:text/html,<h1>x</h1>",
		"ftp://example.com",
		"about:config",
		"https://",
		"//example.com",
	}
	for _, pageURL := range blocked {
		err := validatePageURL(pageURL)
		if !errors.Is(err, ErrInvalidURL) {
			t.Errorf("validatePageURL(%q) error = %v, want ErrInvalidURL", pageURL, err)
		}
	}
}

func TestValidRect(t *testing.T) {
	valid := []Rect{
		{X: 0, Y: 0, Width: 1, Height: 1},
		{X: -10, Y: 20, Width: 800, Height: 600},
	}
	for _, rect := range valid {
		if !validRect(rect) {
			t.Errorf("validRect(%+v) = false, want true", rect)
		}
	}
	invalid := []Rect{
		{},
		{X: 0, Y: 0, Width: 0, Height: 10},
		{X: 0, Y: 0, Width: 10, Height: -1},
		{X: 1<<31 - 1, Y: 0, Width: 2, Height: 1},
	}
	for _, rect := range invalid {
		if validRect(rect) {
			t.Errorf("validRect(%+v) = true, want false", rect)
		}
	}
}
