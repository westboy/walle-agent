//go:build !windows && !darwin && !linux

package services

// readWorkspaceCodeEditorIcon 在未支持的平台上不提取应用图标。
func readWorkspaceCodeEditorIcon(workspaceCodeEditor) string {
	return ""
}
