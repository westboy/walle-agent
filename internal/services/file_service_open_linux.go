//go:build linux

package services

import (
	"fmt"
	"os/exec"
)

func openWorkspaceTarget(workspace, target string) error {
	switch target {
	case "zed":
		return startWorkspaceProcess(workspace, "zed", workspace)
	case "explorer":
		return startWorkspaceProcess(workspace, "xdg-open", workspace)
	case "terminal":
		path, err := exec.LookPath("x-terminal-emulator")
		if err != nil {
			return fmt.Errorf("未找到可用的终端模拟器: %w", err)
		}
		return startWorkspaceProcess(workspace, path)
	case "git_bash":
		return fmt.Errorf("Git Bash 仅支持 Windows")
	default:
		return errInvalidWorkspaceTarget
	}
}
