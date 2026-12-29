//go:build !windows

package app

// systemTrayIcon 在非 Windows 平台继续使用完整品牌图，由桌面环境负责高质量缩放。
func systemTrayIcon() []byte {
	return appIcon
}
