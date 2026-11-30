//go:build windows

package notify

import "github.com/go-toast/toast"

// show Windows 实现：go-toast/toast 经 PowerShell toast XML 推送，
// 自带 AppID 注册（Action Centre 可见）。Push 失败（如 shell 缺失）返回 error。
func show(title, body string) error {
	notification := toast.Notification{
		AppID:   "walle",
		Title:   title,
		Message: body,
	}
	return notification.Push()
}

// available Windows 恒可用（toast 库静态链接，无外部依赖探测需要）。
func available() bool { return true }
