//go:build !windows

package builtin

import (
	"context"
	"errors"
	"os/exec"

	"walle-agent/internal/tools"
)

// FullAccessShellAvailable 表明平台是否支持可撤回的宿主命令。
func FullAccessShellAvailable() bool { return false }

func newShellCommand(ctx context.Context, command string) (*exec.Cmd, error) {
	return tools.NewManagedCommand(ctx, "sh", "-c", command), nil
}

func runFullAccessShell(context.Context, string, string) (string, uint32, error) {
	return "", 0, errors.New("当前平台不支持完全访问权限")
}
