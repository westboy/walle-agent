//go:build !windows

package builtin

import (
	"context"
	"errors"
	"os/exec"
	"time"

	"walle-agent/internal/tools"
)

// InspectFullAccessShell 表明当前平台是否支持可撤回的宿主命令。
func InspectFullAccessShell() FullAccessShellStatus {
	return FullAccessShellStatus{
		ReasonCode: "unsupported_platform",
		Message:    "当前平台不支持完全访问",
		CheckedAt:  time.Now().UTC(),
	}
}

// FullAccessShellAvailable 保留布尔判定入口，非 Windows 平台始终不可用。
func FullAccessShellAvailable() bool { return false }

func newShellCommand(ctx context.Context, command string) (*exec.Cmd, error) {
	return tools.NewManagedCommand(ctx, "sh", "-c", command), nil
}

func runFullAccessShell(context.Context, string, string) (string, uint32, error) {
	return "", 0, errors.New("当前平台不支持完全访问权限")
}
