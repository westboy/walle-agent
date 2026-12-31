package app

import (
	"context"
	"slices"

	"walle-agent/internal/services"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const fullAccessConfirmationTitle = "允许完全访问？"

func desktopFullAccessConfirmation(window application.Window) func(context.Context, services.FullAccessPreviewDTO, string) bool {
	return func(ctx context.Context, preview services.FullAccessPreviewDTO, _ string) bool {
		if ctx.Err() != nil || !window.IsFocused() {
			return false
		}
		return showFullAccessConfirmation(ctx, window, fullAccessConfirmationDetails(preview))
	}
}

func fullAccessConfirmationDetails(preview services.FullAccessPreviewDTO) string {
	scope := "当前会话中"
	if !preview.SessionReuse {
		scope = "仅限这条消息（最长 30 分钟）"
	}
	return scope + "，walle 可直接" + fullAccessActions(preview.Tools) + "，文件内容可能发给模型或其他服务。"
}

// 只用固定短语概括用户授权的能力，不把工具名、消息或项目元数据拼进系统弹窗。
func fullAccessActions(tools []string) string {
	// 即使未单独启用文件或网络工具，命令本身也能读写文件和联网。
	if slices.Contains(tools, "shell_exec") {
		return "读写本机文件、运行命令并联网"
	}
	read := slices.Contains(tools, "file_read") || slices.Contains(tools, "grep")
	write := slices.Contains(tools, "file_write")
	var action string
	switch {
	case read && write:
		action = "读写本机文件"
	case read:
		action = "读取本机文件"
	case write:
		action = "写入本机文件"
	case slices.Contains(tools, "dir_list"):
		action = "查看本机目录"
	}
	if slices.Contains(tools, "web_fetch") {
		if action == "" {
			return "联网"
		}
		return action + "并联网"
	}
	if action == "" {
		return "使用已启用的工具"
	}
	return action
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
