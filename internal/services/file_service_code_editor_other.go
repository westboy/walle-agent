//go:build !windows && !darwin && !linux

package services

// detectWorkspaceCodeEditors 在未支持的平台上不探测代码编辑器。
func detectWorkspaceCodeEditors() []workspaceCodeEditor {
	return nil
}
