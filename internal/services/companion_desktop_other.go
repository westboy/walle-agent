//go:build !windows

package services

const companionDesktopPlatformSupported = false

// ObserveOtherDesktopApp 在非 Windows 平台明确降级，不访问任何桌面信息。
func ObserveOtherDesktopApp() (bool, error) {
	return false, errCompanionDesktopUnsupported
}
