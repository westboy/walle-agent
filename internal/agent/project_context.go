package agent

import workspacepkg "walle-agent/internal/workspace"

// projectContextInstruction 将可核验的项目标记注入系统提示，避免模型猜测目录和包管理器。
func projectContextInstruction(workspace string) string {
	if workspace == "" {
		return ""
	}
	detection, err := workspacepkg.DetectProjects(workspace)
	if err != nil {
		return ""
	}
	return "\n\n" + workspacepkg.FormatProjectContext(detection)
}
