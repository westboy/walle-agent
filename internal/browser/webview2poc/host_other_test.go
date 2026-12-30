//go:build !windows

package webview2poc

import (
	"context"
	"errors"
	"testing"
)

func TestPlaceholderRuntimeAPIReturnsUnsupported(t *testing.T) {
	host := NewHost("test", nil)
	ctx := context.Background()
	if err := host.Configure(RuntimeConfig{}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Configure error = %v, want ErrUnsupported", err)
	}
	if err := host.StartRuntime(ctx); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("StartRuntime error = %v, want ErrUnsupported", err)
	}
	if _, err := host.OpenPage(ctx, "about:blank"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("OpenPage error = %v, want ErrUnsupported", err)
	}
	if err := host.ActivatePage(ctx, "missing"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("ActivatePage error = %v, want ErrUnsupported", err)
	}
	if err := host.ClosePage(ctx, "missing"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("ClosePage error = %v, want ErrUnsupported", err)
	}
	if err := host.NavigatePage(ctx, "missing", "about:blank"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("NavigatePage error = %v, want ErrUnsupported", err)
	}
	if _, err := host.ReadPageByID(ctx, "missing"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("ReadPageByID error = %v, want ErrUnsupported", err)
	}
	if _, err := host.ScreenshotByID(ctx, "missing"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("ScreenshotByID error = %v, want ErrUnsupported", err)
	}
	if err := host.Stop(ctx); err != nil {
		t.Fatalf("Stop error = %v, want nil", err)
	}
	if pages := host.Pages(); len(pages) != 0 {
		t.Fatalf("Pages length = %d, want 0", len(pages))
	}
}
