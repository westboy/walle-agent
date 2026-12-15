package app

import (
	"fmt"
	"os"
)

// PresentStartupError 在 GUI 入口展示启动错误；对话框不可用时由入口向本机用户报告。
func PresentStartupError(err error) {
	if err == nil {
		return
	}
	message := "walle 启动失败：\n\n" + err.Error()
	if dialogErr := showStartupErrorDialog("walle 无法启动", message); dialogErr != nil {
		fmt.Fprintln(os.Stderr, message)
	}
}
