package app

import (
	"context"
	"errors"
	"time"

	"walle-agent/internal/docgen"
	"walle-agent/internal/tools"
)

// managedCommandRunner 用现有受管进程树执行 LibreOffice，并限制 stdout/stderr；不把原始输出写入错误链。
type managedCommandRunner struct{}

func (managedCommandRunner) Run(ctx context.Context, name string, args []string, workDir string, timeout time.Duration) (stdout string, stderr string, exitCode int, err error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	command := tools.NewManagedCommand(cctx, name, args...)
	if workDir != "" {
		command.Dir = workDir
	}
	output := tools.NewBoundedBuffer(32 << 10)
	errorOutput := tools.NewBoundedBuffer(32 << 10)
	command.Stdout = output
	command.Stderr = errorOutput
	runErr := command.Run()
	if command.ProcessState != nil {
		exitCode = command.ProcessState.ExitCode()
	}
	if parentErr := ctx.Err(); parentErr != nil {
		return "", "", exitCode, parentErr
	}
	if cctx.Err() != nil {
		return "", "", exitCode, &docgen.PDFBackendTimeoutError{Cause: errors.Join(cctx.Err(), runErr)}
	}
	return output.String(), errorOutput.String(), exitCode, runErr
}
