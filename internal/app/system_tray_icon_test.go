package app

import (
	"bytes"
	"image"
	"image/color"
	imagedraw "image/draw"
	"image/png"
	"testing"
)

func decodeSystemTrayIcon(t *testing.T, data []byte) *image.NRGBA {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode system tray icon: %v", err)
	}
	nrgba := image.NewNRGBA(img.Bounds())
	imagedraw.Draw(nrgba, nrgba.Bounds(), img, img.Bounds().Min, imagedraw.Src)
	return nrgba
}

func TestRenderSystemTrayIconMatchesRequestedSize(t *testing.T) {
	for _, size := range []int{16, 20, 24, 32} {
		img := decodeSystemTrayIcon(t, mustRenderSystemTrayIcon(t, size))
		if got := img.Bounds().Size(); got != image.Pt(size, size) {
			t.Fatalf("system tray icon size = %v, want %dx%d", got, size, size)
		}
	}
}

func TestRenderSystemTrayIconPreservesAntialiasedBrandDetail(t *testing.T) {
	img := decodeSystemTrayIcon(t, mustRenderSystemTrayIcon(t, defaultSystemTrayIconSize))
	colors := make(map[color.NRGBA]struct{})
	hasAntialiasedEdge := false
	for y := 0; y < img.Bounds().Dy(); y++ {
		for x := 0; x < img.Bounds().Dx(); x++ {
			pixel := img.NRGBAAt(x, y)
			colors[pixel] = struct{}{}
			if pixel.A > 0 && pixel.A < 0xFF {
				hasAntialiasedEdge = true
			}
		}
	}
	if len(colors) < 32 {
		t.Fatalf("system tray icon has %d colors, want antialiased brand detail", len(colors))
	}
	if !hasAntialiasedEdge {
		t.Fatal("system tray icon has no antialiased edge, want smooth transparency")
	}
}

func TestRenderSystemTrayIconRejectsInvalidSize(t *testing.T) {
	for _, size := range []int{0, -1} {
		if _, err := renderSystemTrayIcon(size); err == nil {
			t.Fatalf("renderSystemTrayIcon(%d) error = nil, want invalid size error", size)
		}
	}
}

func mustRenderSystemTrayIcon(t *testing.T, size int) []byte {
	t.Helper()
	data, err := renderSystemTrayIcon(size)
	if err != nil {
		t.Fatalf("render system tray icon at %dpx: %v", size, err)
	}
	return data
}
