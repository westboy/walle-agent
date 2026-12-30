//go:build !windows

package app

import (
	"errors"

	"github.com/wailsapp/wails/v3/pkg/application"

	"walle-agent/internal/services"
)

func browserSurfaceSupported() bool { return false }

func createBrowserSurfaceWindow(uintptr, browserSurfaceScreenRect) (uintptr, error) {
	return 0, errors.New("browser surface unsupported")
}

func updateBrowserSurfaceWindow(uintptr, browserSurfaceScreenRect) error {
	return errors.New("browser surface unsupported")
}

func setBrowserSurfaceVisible(uintptr, bool) error { return nil }

func destroyBrowserSurfaceWindow(uintptr) error { return nil }

func bindBrowserSurfaceWindow(*application.WebviewWindow, func()) func() { return func() {} }

func browserSurfaceGeometry(application.Window, services.BrowserSurfaceRectDTO) (uintptr, browserSurfaceScreenRect, error) {
	return 0, browserSurfaceScreenRect{}, errors.New("browser surface unsupported")
}

func scaleBrowserSurfaceRect(rect services.BrowserSurfaceRectDTO, clientWidth, clientHeight, originX, originY int) (browserSurfaceScreenRect, error) {
	return browserSurfaceScreenRect{}, errors.New("browser surface unsupported")
}
