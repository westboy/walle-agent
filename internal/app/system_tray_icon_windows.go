//go:build windows

package app

import "github.com/wailsapp/wails/v3/pkg/w32"

// systemTrayIcon 按 Windows 当前小图标尺寸生成托盘图，避免品牌图被二次缩放。
func systemTrayIcon() []byte {
	size := w32.GetSystemMetrics(w32.SM_CXSMICON)
	if size <= 0 {
		size = defaultSystemTrayIconSize
	}
	icon, err := renderSystemTrayIcon(size)
	if err != nil {
		return appIcon
	}
	return icon
}
