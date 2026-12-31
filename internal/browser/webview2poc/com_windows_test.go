//go:build windows

package webview2poc

import "testing"

func TestWebView2COMVTableContract(t *testing.T) {
	checks := []struct {
		name string
		got  int
		want int
	}{
		{"controller close", controllerClose, 24},
		{"controller core webview", controllerGetCoreWebView2, 25},
		{"controller get zoom", controllerGetZoomFactor, 7},
		{"controller put zoom", controllerPutZoomFactor, 8},
		{"navigation completed add", webviewAddNavigationCompleted, 15},
		{"new window add", webviewAddNewWindowRequested, 44},
		{"document title add", webviewAddDocumentTitleChanged, 46},
		{"permission add", webviewAddPermissionRequested, 23},
		{"execute script", webviewExecuteScript, 29},
		{"browser process id", webviewGetBrowserProcessID, 37},
		{"can go back", webviewGetCanGoBack, 38},
		{"go back", webviewGoBack, 40},
		{"reload", webviewReload, 31},
		{"document title", webviewGetDocumentTitle, 48},
		{"stop", webviewStop, 43},
		{"navigation cancel", navArgsPutCancel, 8},
		{"new window handled", newWindowArgsPutHandled, 6},
	}
	for _, check := range checks {
		if check.got != check.want {
			t.Errorf("%s vtable index = %d, want %d", check.name, check.got, check.want)
		}
	}
}

func TestCOMBoolArgumentsUseValueABI(t *testing.T) {
	if boolValue(true) != 1 || boolValue(false) != 0 {
		t.Fatalf("boolValue ABI = true:%d false:%d", boolValue(true), boolValue(false))
	}
}
