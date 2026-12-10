//go:build windows

package app

import "github.com/wailsapp/wails/v3/pkg/application"

func configureWindowsWindowOptions(options *application.WebviewWindowOptions) {
	options.Frameless = true
	options.Hidden = true
	options.Windows.WebView2CompositionHosting = true
	options.Windows.NonClientRegionSupport = true
}
