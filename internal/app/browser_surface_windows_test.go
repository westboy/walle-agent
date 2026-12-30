//go:build windows

package app

import (
	"testing"

	"go.uber.org/zap"

	"walle-agent/internal/services"
)

func TestBrowserSurfaceEnsureHostDispatchesWithoutHoldingStateLock(t *testing.T) {
	controller := newBrowserSurfaceController(nil, func(services.BrowserSurfaceRectDTO) (uintptr, browserSurfaceScreenRect, error) {
		return 1, browserSurfaceScreenRect{}, nil
	}, zap.NewNop())
	dispatched := false
	controller.onUI = func(fn func()) {
		dispatched = true
		if !controller.mu.TryLock() {
			t.Fatal("native surface creation ran while the state mutex was held")
		}
		controller.mu.Unlock()
		fn()
	}

	if _, err := controller.EnsureHost(); err == nil {
		t.Fatal("EnsureHost unexpectedly succeeded with an empty native rect")
	}
	if !dispatched {
		t.Fatal("EnsureHost did not dispatch native surface creation to the UI scheduler")
	}
}

func TestBrowserSurfaceDestroyHostDispatchesWithoutHoldingStateLock(t *testing.T) {
	controller := newBrowserSurfaceController(nil, nil, zap.NewNop())
	controller.surface = 1
	dispatched := false
	controller.onUI = func(fn func()) {
		dispatched = true
		if !controller.mu.TryLock() {
			t.Fatal("native surface destruction ran while the state mutex was held")
		}
		controller.mu.Unlock()
		fn()
	}

	controller.DestroyHost()
	if !dispatched {
		t.Fatal("DestroyHost did not dispatch native surface destruction to the UI scheduler")
	}
	if controller.surface != 0 {
		t.Fatal("DestroyHost did not clear the cached native surface")
	}
}
