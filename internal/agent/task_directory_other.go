//go:build !windows && !linux && !darwin

package agent

import "fmt"

func taskDirectoryIdentity(string) (string, error) {
	return "", fmt.Errorf("当前平台无法核验对话任务目录身份")
}
