//go:build windows

package services

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

const companionDesktopPlatformSupported = true

// ObserveOtherDesktopApp 只比较前台窗口的进程身份，不读取标题、进程名、窗口内容或发送任何桌面输入。
func ObserveOtherDesktopApp() (bool, error) {
	foreground := windows.GetForegroundWindow()
	if foreground == 0 {
		return false, nil
	}
	var processID uint32
	if _, err := windows.GetWindowThreadProcessId(foreground, &processID); err != nil {
		return false, fmt.Errorf("读取前台窗口进程身份: %w", err)
	}
	return processID != uint32(os.Getpid()), nil
}
