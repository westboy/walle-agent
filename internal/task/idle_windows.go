//go:build windows

package task

import (
	"syscall"
	"time"
	"unsafe"
)

// lastInputDuration 返回用户空闲时长（无键盘鼠标输入，Windows）。
var (
	user32               = syscall.NewLazyDLL("user32.dll")
	kernel32             = syscall.NewLazyDLL("kernel32.dll")
	procGetLastInputInfo = user32.NewProc("GetLastInputInfo")
	procGetTickCount     = kernel32.NewProc("GetTickCount")
)

type lastInputInfo struct {
	cbSize uint32
	dwTime uint32
}

// IdleDuration 返回用户空闲时长（无键盘鼠标输入）。
// 仅 Windows 实现；其他平台见 idle_other.go。
func IdleDuration() time.Duration {
	var info lastInputInfo
	info.cbSize = uint32(unsafe.Sizeof(info))
	ret, _, _ := procGetLastInputInfo.Call(uintptr(unsafe.Pointer(&info)))
	if ret == 0 {
		return 0
	}
	return time.Duration(getTickCount()-info.dwTime) * time.Millisecond
}

func getTickCount() uint32 {
	ret, _, _ := procGetTickCount.Call()
	return uint32(ret)
}
