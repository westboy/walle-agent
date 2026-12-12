//go:build !windows && !darwin && !linux

package services

import "fmt"

func openWorkspaceTarget(workspace, target string) error {
	return fmt.Errorf("当前平台不支持打开工作区: %s", target)
}

func workspaceExternalApps() WorkspaceExternalAppsDTO {
	return WorkspaceExternalAppsDTO{}
}
