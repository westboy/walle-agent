package gitdiff

import (
	"context"
	"os"
	"os/exec"
)

// NewReadCommand 构造供工作区差异和基线复核使用的 Git 只读子进程。
// 调用方选择固定的只读子命令并限制输出或按需流式读取。
func NewReadCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	command.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_PAGER=cat", "GIT_EXTERNAL_DIFF=")
	configureReadProcess(command)
	return command
}
