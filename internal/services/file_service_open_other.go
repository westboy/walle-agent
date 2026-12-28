//go:build !windows && !darwin && !linux

package services

import (
	"fmt"
	"os"
)

func openWorkspaceTarget(workspace, target string) error {
	return fmt.Errorf("当前平台不支持打开工作区: %s", target)
}

func detectWorkspaceExternalApps() workspaceExternalApps {
	return workspaceExternalApps{Editors: []workspaceCodeEditor{}}
}

// openLocalFileDefaultApp 在未支持的平台上明确拒绝，避免静默跳过用户点击。
func openLocalFileDefaultApp(workspace, absPath string) error {
	return errWorkspaceFileOpenUnsafe
}

// revealLocalFile 在未支持的平台上明确拒绝，避免静默跳过用户定位请求。
func revealLocalFile(workspace, absPath string) error {
	return errWorkspaceFileRevealUnsafe
}

// holdWorkspaceFileHandle 在未支持的平台上不增加额外句柄。
func holdWorkspaceFileHandle(absPath string) (*os.File, error) {
	return nil, nil
}
