package app

import (
	"context"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows"
)

const messageBoxOK = 1 // Win32 IDOK

func showFullAccessConfirmation(ctx context.Context, window application.Window, details string) bool {
	// Wails uses TaskDialog for custom captions. When common controls v6 is
	// unavailable, use our own MessageBox so Cancel remains the default button.
	if w32.TaskDialogAvailable() {
		if shown, approved := showFullAccessQuestion(ctx, window, details); shown {
			return approved
		}
	}
	return showFullAccessMessageBox(ctx, window, details)
}

func showFullAccessMessageBox(ctx context.Context, window application.Window, details string) bool {
	text, err := windows.UTF16PtrFromString(details)
	if err != nil {
		return false
	}
	title, _ := windows.UTF16PtrFromString(fullAccessConfirmationTitle)
	var approved bool
	application.InvokeSync(func() {
		handle := window.NativeWindow()
		if handle == nil || ctx.Err() != nil {
			return
		}
		result, err := windows.MessageBox(windows.HWND(uintptr(handle)), text, title,
			windows.MB_OKCANCEL|windows.MB_ICONWARNING|windows.MB_DEFBUTTON2)
		approved = err == nil && result == messageBoxOK
	})
	return approved && ctx.Err() == nil
}
