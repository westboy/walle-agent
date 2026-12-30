package app

import (
	"context"
	"testing"

	"go.uber.org/zap"

	"walle-agent/internal/services"
)

func TestScaleBrowserSurfaceRectUsesClientPixels(t *testing.T) {
	if !browserSurfaceSupported() {
		t.Skip("Windows native surface only")
	}
	rect := services.BrowserSurfaceRectDTO{X: 100, Y: 80, Width: 600, Height: 400, ViewportWidth: 1000, ViewportHeight: 700}
	got, err := scaleBrowserSurfaceRect(rect, 2000, 1400, 40, 20)
	if err != nil {
		t.Fatal(err)
	}
	want := browserSurfaceScreenRect{X: 240, Y: 180, Width: 1200, Height: 800}
	if got != want {
		t.Fatalf("screen rect = %+v, want %+v", got, want)
	}
}

func TestBrowserSurfaceEnsureHostUsesSurfaceClientBounds(t *testing.T) {
	if !browserSurfaceSupported() {
		t.Skip("Windows native surface only")
	}
	geometry := func(rect services.BrowserSurfaceRectDTO) (uintptr, browserSurfaceScreenRect, error) {
		return 111, browserSurfaceScreenRect{X: int(rect.X), Y: int(rect.Y), Width: int(rect.Width), Height: int(rect.Height)}, nil
	}
	controller := newBrowserSurfaceController(nil, geometry, zap.NewNop())
	controller.surface = 222
	controller.lastRect = services.BrowserSurfaceRectDTO{X: 10, Y: 20, Width: 600, Height: 400, ViewportWidth: 1000, ViewportHeight: 700}
	config, err := controller.EnsureHost()
	if err != nil {
		t.Fatal(err)
	}
	if config.Parent != 222 || config.Bounds.Width != 600 || config.Bounds.Height != 400 || config.InvokeSync == nil {
		t.Fatalf("host config = %+v", config)
	}
}

func TestBrowserSurfaceAttachRequiresManager(t *testing.T) {
	if !browserSurfaceSupported() {
		t.Skip("Windows native surface only")
	}
	controller := newBrowserSurfaceController(nil, nil, zap.NewNop())
	state, err := controller.AttachSurface(context.Background(), services.BrowserSurfaceRectDTO{Width: 100, Height: 100, ViewportWidth: 100, ViewportHeight: 100})
	if err == nil || state.State != "failed" {
		t.Fatalf("attach = %+v, %v", state, err)
	}
}

func TestBrowserSurfaceDetachIsIdempotent(t *testing.T) {
	controller := newBrowserSurfaceController(nil, nil, zap.NewNop())
	state, err := controller.DetachSurface(context.Background())
	if err != nil || state.Attached || state.Visible {
		t.Fatalf("detach = %+v, %v", state, err)
	}
}
