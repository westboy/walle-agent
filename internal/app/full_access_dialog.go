package app

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"walle-agent/internal/services"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func desktopFullAccessConfirmation(window application.Window) func(context.Context, services.FullAccessPreviewDTO, string) bool {
	return func(ctx context.Context, preview services.FullAccessPreviewDTO, content string) bool {
		if ctx.Err() != nil || !window.IsFocused() {
			return false
		}
		message := []rune(confirmationLine(content))
		summary := string(message)
		if len(message) > 120 {
			summary = string(message[:45]) + "…" + string(message[len(message)-75:])
		}
		project := confirmationLine(preview.ProjectName)
		if project == "" {
			project = "独立会话"
		}
		taskDetails := ""
		if preview.TaskTitle != "" {
			taskDetails = "\n继续任务  " + confirmationLine(preview.TaskTitle)
		}
		details := fmt.Sprintf(
			"选择「确定」授权并运行，仅限本轮，最长 30 分钟。工具可以访问项目外文件、运行命令，并将数据发送至模型或命令连接的服务。\n\n项目  %s\n会话  %s%s\n初始目录  %s\n模型  %s\n端点  %s\nAgent  %s\n工具  %s\n消息摘要  %s",
			project, confirmationLine(preview.ConversationTitle), taskDetails, confirmationLine(preview.Workspace),
			confirmationLine(preview.ModelRef), confirmationLine(preview.Endpoint), confirmationLine(preview.PresetID),
			strings.Join(preview.Tools, "、"), summary,
		)
		return showFullAccessConfirmation(ctx, window, details)
	}
}

func confirmationLine(value string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, value))
}
