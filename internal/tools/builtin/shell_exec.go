package builtin

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

type shellExecInput struct {
	Command string `json:"command" jsonschema_description:"要执行的 shell 命令"`
	Timeout int    `json:"timeout" jsonschema_description:"超时秒数（默认 60，最大 300）"`
}

const (
	maxShellTimeout  = 300
	maxShellOutput   = 64 * 1024
	defaultShellTime = 60
)

// NewShellExec 创建 shell_exec 工具（高风险）。
// cwd 限定 workspace；Windows 走 cmd /c，其他平台 sh -c。
// NewShellExec 创建 shell_exec 工具（高风险）：在 workspace 内执行 shell，超时强杀、输出限长。
func NewShellExec(workspace string) (tool.InvokableTool, error) {
	return utils.InferTool("shell_exec", "在 workspace 目录下执行 shell 命令，返回合并的 stdout/stderr。用于构建、测试、运行脚本等。", func(ctx context.Context, in shellExecInput) (string, error) {
		if strings.TrimSpace(in.Command) == "" {
			return "", fmt.Errorf("command is required")
		}

		timeout := in.Timeout
		if timeout <= 0 {
			timeout = defaultShellTime
		}
		if timeout > maxShellTimeout {
			timeout = maxShellTimeout
		}

		runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
		defer cancel()

		var cmd *exec.Cmd
		if runtime.GOOS == "windows" {
			cmd = exec.CommandContext(runCtx, "cmd", "/c", in.Command)
		} else {
			cmd = exec.CommandContext(runCtx, "sh", "-c", in.Command)
		}
		cmd.Dir = tools.WorkspaceFrom(ctx, workspace)

		out, err := cmd.CombinedOutput()
		result := string(out)
		if len(result) > maxShellOutput {
			result = result[:maxShellOutput] + fmt.Sprintf("\n（输出超过 %d 字节已截断）", maxShellOutput)
		}

		if runCtx.Err() == context.DeadlineExceeded {
			return result, fmt.Errorf("command timed out after %ds", timeout)
		}
		// 非零退出不作为 error 返回：退出码写入输出文本，让模型看到失败并自行调整，
		// 避免一次命令失败中断整个 Agent 运行（ADK 会把工具 error 当作运行错误）。
		if err != nil {
			if result == "" {
				result = err.Error()
			}
			result += fmt.Sprintf("\n（命令退出码非零：%v）", err)
		}
		if result == "" {
			result = "（无输出）"
		}
		return result, nil
	})
}

// 平台相关：exec.Command 需要 os/exec（已引入）
var _ = os.Getenv
