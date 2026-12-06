package app

import (
	"context"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/windows"
)

const messageBoxOK = 1 // Win32 IDOK

func showFullAccessConfirmation(ctx context.Context, window application.Window, details string) bool {
	text, err := windows.UTF16PtrFromString(details)
	if err != nil {
		return false
	}
	title, _ := windows.UTF16PtrFromString("确认完全访问权限")
	var approved bool
	application.InvokeSync(func() {
		handle := window.NativeWindow()
		if handle == nil || ctx.Err() != nil {
			return
		}
		// Windows must select Cancel by default even when common controls v6 is unavailable.
		result, err := windows.MessageBox(windows.HWND(uintptr(handle)), text, title,
			windows.MB_OKCANCEL|windows.MB_ICONWARNING|windows.MB_DEFBUTTON2)
		approved = err == nil && result == messageBoxOK
	})
	return approved && ctx.Err() == nil
}
