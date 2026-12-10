package tools

import (
	"context"
	"os/exec"
	"time"
)

const managedCommandWaitDelay = 3 * time.Second

// NewManagedCommand 创建取消时终止整个进程树且等待时间有界的命令。
func NewManagedCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	configureManagedCommand(cmd)
	cmd.Cancel = func() error { return terminateManagedCommand(cmd) }
	cmd.WaitDelay = managedCommandWaitDelay
	return cmd
}
