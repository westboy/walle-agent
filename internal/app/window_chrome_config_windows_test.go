//go:build windows

package app

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestConfigureWindowsWindowOptionsUsesWailsNativeRegions(t *testing.T) {
	var options application.WebviewWindowOptions
	configureWindowsWindowOptions(&options)
	if !options.Frameless {
		t.Fatal("custom title bar requires a frameless window")
	}
	if !options.Windows.WebView2CompositionHosting {
		t.Fatal("custom caption buttons require composition-hosted native hit testing")
	}
	if !options.Windows.NonClientRegionSupport {
		t.Fatal("WebView2 native region support must be enabled alongside composition hosting")
	}
	if !options.Hidden {
		t.Fatal("window must stay hidden until frontend initialization completes")
	}
}
