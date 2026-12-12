//go:build darwin

package services

import "fmt"

func openWorkspaceTarget(workspace, target string) error {
	switch target {
	case "zed":
		return startWorkspaceProcess(workspace, "open", "-a", "Zed", workspace)
	case "explorer":
		return startWorkspaceProcess(workspace, "open", workspace)
	case "terminal":
		return startWorkspaceProcess(workspace, "open", "-a", "Terminal", workspace)
	case "git_bash":
		return fmt.Errorf("Git Bash 仅支持 Windows")
	default:
		return errInvalidWorkspaceTarget
	}
}
