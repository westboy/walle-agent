//go:build windows

package app

import (
	"image"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/w32"
)

func TestSystemTrayIconMatchesWindowsSmallIconSize(t *testing.T) {
	img := decodeSystemTrayIcon(t, systemTrayIcon())
	want := w32.GetSystemMetrics(w32.SM_CXSMICON)
	if want <= 0 {
		want = defaultSystemTrayIconSize
	}
	if got := img.Bounds().Size(); got != image.Pt(want, want) {
		t.Fatalf("Windows system tray icon size = %v, want %dx%d", got, want, want)
	}
}
