package app

import "log"

// PresentStartupError 在 GUI 入口展示启动错误；底层对话框不可用时退回日志。
func PresentStartupError(err error) {
	if err == nil {
		return
	}
	message := "walle 启动失败：\n\n" + err.Error()
	if dialogErr := showStartupErrorDialog("walle 无法启动", message); dialogErr != nil {
		log.Printf("[walle] show startup error: %v", dialogErr)
	}
}
