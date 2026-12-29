//go:build windows

package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/w32"
)

func TestWindowsSystemTrayHICONPreservesRenderedGeometry(t *testing.T) {
	data := systemTrayIcon()
	icon, err := w32.CreateSmallHIconFromImage(data)
	if err != nil {
		t.Fatalf("create Windows system tray HICON: %v", err)
	}
	defer w32.DestroyIcon(icon)

	path := filepath.Join(t.TempDir(), "system-tray.png")
	if err := w32.SaveHIconAsPNG(icon, path); err != nil {
		t.Fatalf("save Windows system tray HICON: %v", err)
	}
	hiconData, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read Windows system tray HICON: %v", err)
	}

	want := decodeSystemTrayIcon(t, data)
	got := decodeSystemTrayIcon(t, hiconData)
	if got.Bounds() != want.Bounds() {
		t.Fatalf("Windows system tray HICON size = %v, want %v", got.Bounds(), want.Bounds())
	}
	for y := 0; y < want.Bounds().Dy(); y++ {
		for x := 0; x < want.Bounds().Dx(); x++ {
			gotPixel, wantPixel := got.NRGBAAt(x, y), want.NRGBAAt(x, y)
			if gotPixel.A != wantPixel.A {
				t.Fatalf("Windows system tray HICON alpha (%d,%d) = %d, want %d", x, y, gotPixel.A, wantPixel.A)
			}
			if wantPixel.A == 0xFF && gotPixel != wantPixel {
				t.Fatalf("Windows system tray HICON opaque pixel (%d,%d) = %#v, want %#v", x, y, gotPixel, wantPixel)
			}
		}
	}
}
