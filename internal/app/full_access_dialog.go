package app

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"walle-agent/internal/services"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const fullAccessConfirmationTitle = "确认完全访问权限"

func desktopFullAccessConfirmation(window application.Window) func(context.Context, services.FullAccessPreviewDTO, string) bool {
	return func(ctx context.Context, preview services.FullAccessPreviewDTO, content string) bool {
		if ctx.Err() != nil || !window.IsFocused() {
			return false
		}
		return showFullAccessConfirmation(ctx, window, fullAccessConfirmationDetails(preview, content))
	}
}

func fullAccessConfirmationDetails(preview services.FullAccessPreviewDTO, content string) string {
	message := []rune(confirmationLine(content))
	summary := string(message)
	if len(message) > 120 {
		summary = string(message[:45]) + "…" + string(message[len(message)-75:])
	}
	project := confirmationLine(preview.ProjectName)
	if project == "" {
		project = "未分组"
	}
	taskDetails := ""
	if preview.TaskTitle != "" {
		taskDetails = "\n继续任务  " + confirmationLine(preview.TaskTitle)
	}
	attachmentDetails := ""
	if len(preview.Attachments) > 0 {
		names := make([]string, 0, len(preview.Attachments))
		for _, attachment := range preview.Attachments {
			names = append(names, attachment.Name)
		}
		attachmentDetails = "\n附件  " + confirmationLine(strings.Join(names, "、"))
	}
	scopeLine := "仅授权这条消息，最长 30 分钟。"
	if preview.SessionReuse {
		scopeLine = "授权当前会话的普通消息和手动继续使用完全访问，无固定时限。停止生成或切换会话不会撤回权限；可随时撤回，关闭会话、关闭项目或退出应用会收回权限。"
	}
	return fmt.Sprintf(
		"%s walle 可使用当前预设的全部工具，并访问项目外文件、运行命令并联网。已安装插件/MCP、子任务与已配置 Hook 也会按授权范围执行。工具可能把文件内容发送到当前模型或命令连接的服务。\n\n项目  %s\n对话  %s%s\n初始目录  %s\n模型  %s\n端点  %s\nAgent  %s\n工具  %s%s\n消息摘要  %s",
		scopeLine,
		project, confirmationLine(preview.ConversationTitle), taskDetails, confirmationLine(preview.Workspace),
		confirmationLine(preview.ModelRef), confirmationLine(preview.Endpoint), confirmationLine(preview.PresetID),
		confirmationLine(strings.Join(preview.Tools, "、")), attachmentDetails, summary,
	)
}

// showFullAccessQuestion uses Wails' native question dialog so Windows can show
// the custom button captions through TaskDialog. The boolean result reports
// whether a dialog was shown; callers must not fall back after a user cancel.
func showFullAccessQuestion(ctx context.Context, window application.Window, details string) (shown, approved bool) {
	app := application.Get()
	if ctx.Err() != nil || window == nil || app == nil || app.Dialog == nil {
		return false, false
	}
	approved = false
	dialog := app.Dialog.Question().
		SetTitle(fullAccessConfirmationTitle).
		SetMessage(details).
		AttachToWindow(window)
	dialog.AddButton("授权并运行").OnClick(func() { approved = true })
	cancel := dialog.AddButton("取消").OnClick(func() { approved = false }).SetAsCancel()
	dialog.SetDefaultButton(cancel)
	dialog.Show()
	return true, approved && ctx.Err() == nil
}

func confirmationLine(value string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, value))
}
