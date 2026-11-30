// Package notify 提供跨平台 OS 级系统通知（任务完成/Goal 完成/待审批）。
// Windows 经 github.com/go-toast/toast（纯 Go + COM，自带 AUMID 注册）；
// 其他平台为 no-op（任务范围：仅 Windows 落地，macOS/Linux 留后续）。
// 推送失败或平台不可用时返回 error，由调用方降级为日志
// （task.Manager 的 Notifier 注入点，见 internal/app）。
package notify

// bodyLimit 通知正文截断长度（脱敏：只放摘要前 120 字符，与 task 包截断惯例一致，
// 不含密钥与完整轨迹）。
const bodyLimit = 120

// Show 弹出 OS 系统通知。正文超长时截断；平台不可用或推送失败返回 error。
func Show(title, body string) error {
	return show(title, truncateBody(body))
}

// Available 返回平台通知能力是否可用（Windows 恒 true；其他平台 false）。
func Available() bool { return available() }

// truncateBody 按 rune 截断正文（避免切坏多字节字符）。
func truncateBody(body string) string {
	runes := []rune(body)
	if len(runes) <= bodyLimit {
		return body
	}
	return string(runes[:bodyLimit]) + "…"
}
