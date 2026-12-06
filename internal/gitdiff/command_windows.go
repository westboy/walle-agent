package gitdiff

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func configureReadProcess(command *exec.Cmd) {
	// 桌面版没有父控制台。让 Git 从管道返回状态，避免新控制台中断基线复核。
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}
