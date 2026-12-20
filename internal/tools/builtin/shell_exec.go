package builtin

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	workspacepkg "walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/compose"
	"github.com/google/uuid"
)

type shellExecInput struct {
	Command          string `json:"command" jsonschema_description:"要执行的 shell 命令"`
	CWD              string `json:"cwd,omitempty" jsonschema_description:"工作区相对执行目录（默认工作区根）；进入子项目时优先设置 cwd"`
	Timeout          int    `json:"timeout" jsonschema_description:"超时秒数（默认 60，最大 300）"`
	ValidationItemID string `json:"validationItemId,omitempty" jsonschema_description:"实施计划中的验证项 ID；填入时命令必须逐字匹配当前已确认的验证动作"`
}

const (
	maxShellTimeout         = 300
	maxShellOutput          = 64 * 1024
	defaultShellTime        = 60
	validationFinishTimeout = 5 * time.Second
)

// ShellValidationRecorder 保存真实命令执行证据，独立于诊断轨迹。
type ShellValidationRecorder interface {
	StartValidation(context.Context, *storage.RunValidation) error
	FinishValidation(context.Context, string, string, *int, string) error
}

// NewShellExec 创建以有效工作区为启动目录的高风险 Shell 工具。
func NewShellExec(workspace string) (tool.InvokableTool, error) {
	return NewShellExecWithRecorder(workspace, nil)
}

// NewShellExecWithRecorder 为匹配已确认验证项的命令保存执行证据。
func NewShellExecWithRecorder(workspace string, recorder ShellValidationRecorder) (tool.InvokableTool, error) {
	return utils.InferTool("shell_exec", "在 workspace 或 cwd 指定的已授权子目录执行构建、测试和检查命令，返回合并的 stdout/stderr。进入子项目时设置 cwd；包管理器命令必须遵循项目检测到的 packageManager 或锁文件。编辑文件请使用 file_write，不要用脚本或重定向改写文件。", func(ctx context.Context, in shellExecInput) (string, error) {
		tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "命令未启动"})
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

		workspaceDir, ok := tools.WorkspaceFrom(ctx, workspace)
		if !ok || workspaceDir == "" {
			return "", fmt.Errorf("conversation workspace is not bound")
		}
		fullAccess, err := tools.FullAccessInvocation(ctx, "shell_exec")
		if err != nil {
			return "", err
		}
		commandDir, err := workspacepkg.ResolveProjectDirectory(workspaceDir, in.CWD)
		if err != nil {
			tools.ReportToolNotStarted(ctx, tools.EffectEvidence{Summary: "命令执行目录无效，命令未启动"})
			return "", fmt.Errorf("%w: %w", tools.ErrToolRejected, err)
		}
		if fullAccess {
			err = workspacepkg.ValidateFullAccessShellCommand(workspaceDir, commandDir, in.Command)
		} else {
			err = workspacepkg.ValidateShellCommand(workspaceDir, commandDir, in.Command)
		}
		if err != nil {
			tools.ReportToolNotStarted(ctx, tools.EffectEvidence{Summary: "命令前置校验未通过，命令未启动"})
			return "", fmt.Errorf("%w: %w", tools.ErrToolRejected, err)
		}
		if fullAccess {
			if in.ValidationItemID != "" {
				return "", errors.New("完全访问仅适用于普通对话")
			}
			tools.ReportToolEffect(ctx, storage.TaskOperationUnknown, tools.EffectEvidence{Summary: "受管命令结果待核验"})
			output, exitCode, err := runFullAccessShell(runCtx, commandDir, in.Command)
			if errors.Is(err, context.DeadlineExceeded) {
				return shellTimeoutResult(output, timeout), nil
			}
			if err != nil {
				return output, err
			}
			reportShellExit(ctx, int(exitCode))
			if exitCode != 0 {
				return output + fmt.Sprintf("\n（命令退出码非零：%d）", exitCode), nil
			}
			if output == "" {
				output = "（无输出）"
			}
			return output, nil
		}

		cmd, err := newShellCommand(runCtx, in.Command)
		if err != nil {
			return "", err
		}
		cmd.Dir = commandDir
		validation, finishCtx, err := shellValidation(ctx, in)
		if err != nil {
			return "", err
		}
		if validation != nil {
			if recorder == nil {
				return "", errors.New("验证结果存储不可用，命令未执行")
			}
			if err := recorder.StartValidation(runCtx, validation); err != nil {
				return "", fmt.Errorf("登记验证失败，命令未执行: %w", err)
			}
		}

		tools.ReportToolEffect(ctx, storage.TaskOperationUnknown, tools.EffectEvidence{Summary: "命令已尝试启动，结果待核验"})
		output := tools.NewBoundedBuffer(maxShellOutput)
		cmd.Stdout = output
		cmd.Stderr = output
		err = cmd.Run()
		if cmd.Process == nil {
			tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "命令未启动"})
		} else if runCtx.Err() == nil && cmd.ProcessState != nil && cmd.ProcessState.ExitCode() >= 0 {
			reportShellExit(ctx, cmd.ProcessState.ExitCode())
		}
		result := output.String()
		if output.Truncated() {
			result += fmt.Sprintf("\n（输出超过 %d 字节已截断）", maxShellOutput)
		}
		if validation != nil {
			status, exitCode, summary := shellValidationOutcome(runCtx, cmd, err)
			writeCtx, stop := context.WithTimeout(finishCtx, validationFinishTimeout)
			defer stop()
			if recordErr := recorder.FinishValidation(writeCtx, validation.ID, status, exitCode, summary); recordErr != nil {
				return "", fmt.Errorf("无法保存命令验证结果，请查看待核验记录: %w", recordErr)
			}
		}

		if runCtx.Err() == context.DeadlineExceeded {
			tools.ReportToolEffect(ctx, storage.TaskOperationUnknown, tools.EffectEvidence{Summary: "命令执行超时，外部效果无法完全确认"})
			return shellTimeoutResult(result, timeout), nil
		}
		if err != nil && errors.Is(runCtx.Err(), context.Canceled) {
			return result, context.Canceled
		}
		// 非零退出不作为 error 返回：退出码写入输出文本，让模型看到失败并自行调整，
		// 避免一次命令失败中断整个 Agent 运行（ADK 会把工具 error 当作运行错误）。
		if err != nil {
			if cmd.Process == nil {
				result = fmt.Sprintf("命令未启动，未执行任何命令：%v", err)
				result += fmt.Sprintf("\n（命令启动失败：%v）", err)
			} else {
				if result == "" {
					result = err.Error()
				}
				result += fmt.Sprintf("\n（命令退出码非零：%v）", err)
			}
			result += "\n（不要原样重试。请先检查命令、参数、工作目录和可用解释器，再修改执行方案；若失败已证明未执行且无需重试，可按 TaskComplete 契约显式接受失败。）"
		}
		if result == "" {
			result = "（无输出）"
		}
		return result, nil
	})
}

func shellTimeoutResult(output string, timeout int) string {
	if output == "" {
		output = "（无输出）"
	}
	return output + fmt.Sprintf(
		"\n（命令执行超时：已超过 %d 秒，受管进程树已请求终止。外部效果可能无法完全确认，请根据输出调整命令，避免未经检查直接重复可能产生副作用的操作。）",
		timeout,
	)
}

func reportShellExit(ctx context.Context, exitCode int) {
	state := storage.TaskOperationSucceeded
	summary := "命令进程已退出"
	if exitCode != 0 {
		state = storage.TaskOperationFailed
		summary = "命令进程已结束，退出码非零"
	}
	tools.ReportToolEffect(ctx, state, tools.EffectEvidence{Summary: summary, ExitCode: &exitCode})
}

func shellValidation(ctx context.Context, in shellExecInput) (*storage.RunValidation, context.Context, error) {
	itemID := strings.TrimSpace(in.ValidationItemID)
	run, ok := tools.RunContextFrom(ctx)
	if !ok || run == nil || run.Verification == nil || run.RunID == "" {
		if itemID != "" {
			return nil, nil, errors.New("当前 Run 没有已确认的验证项")
		}
		return nil, nil, nil
	}
	verification := run.Verification
	if itemID != "" {
		// 比较实际送给 Shell 的同一字符串，保留参数、引号和换行的语义。
		if action, exists := verification.Commands[itemID]; !exists || action != in.Command {
			return nil, nil, errors.New("命令与已确认验证项不一致，命令未执行")
		}
	} else {
		for id, action := range verification.Commands {
			if action != in.Command {
				continue
			}
			if itemID != "" {
				return nil, nil, errors.New("命令对应多个验证项，请指定 validationItemId")
			}
			itemID = id
		}
		if itemID == "" {
			return nil, nil, nil
		}
	}
	callID := compose.GetToolCallID(ctx)
	if callID == "" {
		callID = uuid.NewString()
	}
	finishCtx := verification.FinishContext
	if finishCtx == nil {
		finishCtx = context.WithoutCancel(ctx)
	}
	return &storage.RunValidation{
		RunID: run.RunID, PlanID: verification.PlanID, PlanVersion: verification.Version,
		ItemID: itemID, Action: "shell_exec", CallID: callID,
	}, finishCtx, nil
}

func shellValidationOutcome(ctx context.Context, cmd *exec.Cmd, err error) (string, *int, string) {
	if err == nil {
		code := 0
		return storage.ValidationPassed, &code, "命令正常退出"
	}
	if ctx.Err() == context.Canceled {
		return storage.ValidationCancelled, nil, "命令执行已取消，效果待核验"
	}
	if ctx.Err() == context.DeadlineExceeded {
		return storage.ValidationUnknown, nil, "命令超时，效果待核验"
	}
	if cmd.Process == nil {
		return storage.ValidationFailed, nil, "无法启动验证命令"
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() >= 0 {
		code := exitErr.ExitCode()
		return storage.ValidationFailed, &code, "命令非零退出"
	}
	return storage.ValidationUnknown, nil, "无法确定命令的退出结果"
}
