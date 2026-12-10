package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"

	"walle-agent/internal/tools"
)

// maxPluginOutput 插件输出上限。
const maxPluginOutput = 64 * 1024

// NewInvokableTool 把插件包装为 Eino InvokableTool。
// 执行：fork 子进程，stdin 写参数 JSON，stdout 读 {"output": ...} / {"error": ...}。
func NewInvokableTool(p *Plugin) (tool.InvokableTool, error) {
	if p == nil || !validPluginEntry(p.Entry) {
		return nil, fmt.Errorf("plugin entry is invalid")
	}
	switch p.RiskLevel {
	case "low", "medium", "high":
	default:
		return nil, fmt.Errorf("plugin %s has invalid risk level %q", p.Name, p.RiskLevel)
	}
	var info schema.ToolInfo
	info.Name = p.Name
	info.Desc = p.Description
	if err := json.Unmarshal(p.Parameters, &info.ParamsOneOf); err != nil {
		return nil, fmt.Errorf("plugin %s params schema: %w", p.Name, err)
	}

	tl := utils.NewTool(&info, func(ctx context.Context, args map[string]any) (string, error) {
		return execute(ctx, p, args)
	})
	return tl, nil
}

// execute 在子进程中执行插件。
func execute(ctx context.Context, p *Plugin, args map[string]any) (string, error) {
	input, err := json.Marshal(args)
	if err != nil {
		return "", err
	}

	entryPath := filepath.Join(p.Path, p.Entry)
	info, err := os.Stat(entryPath)
	if err != nil {
		return "", fmt.Errorf("插件入口不存在: %s", p.Entry)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("插件入口不是普通文件: %s", p.Entry)
	}

	timeout := time.Duration(p.TimeoutMs) * time.Millisecond
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := buildCommand(runCtx, p.Runtime, entryPath)
	cmd.Stdin = bytes.NewReader(input)

	stdout := tools.NewBoundedBuffer(maxPluginOutput)
	stderr := tools.NewBoundedBuffer(maxPluginOutput)
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("插件启动失败（runtime=%s）: %w", p.Runtime, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case err := <-done:
		if err != nil {
			errText := strings.TrimSpace(stderr.String())
			if errText == "" {
				errText = err.Error()
			}
			return "", fmt.Errorf("插件执行失败: %s", truncate(errText, 500))
		}
	case <-runCtx.Done():
		killProcessTree(cmd.Process.Pid)
		<-done
		return "", fmt.Errorf("插件执行超时（%dms）", p.TimeoutMs)
	}

	out := stdout.String()

	// 协议：stdout 为 JSON，含 output 或 error 字段
	var result struct {
		Output string `json:"output"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		if stdout.Truncated() {
			return "", fmt.Errorf("插件输出超过 %d 字节，无法解析完整结果: %w", maxPluginOutput, err)
		}
		// 非 JSON 输出：原样返回（宽松兼容）
		return strings.TrimSpace(out), nil
	}
	if result.Error != "" {
		return "", fmt.Errorf("插件返回错误: %s", result.Error)
	}
	return result.Output, nil
}

// buildCommand 按运行时构造命令（跨平台）。
func buildCommand(ctx context.Context, runtimeName, entryPath string) *exec.Cmd {
	runtimeName = resolveRuntime(runtimeName)
	switch runtimeName {
	case "python3", "python":
		return exec.CommandContext(ctx, runtimeName, entryPath)
	case "node":
		return exec.CommandContext(ctx, "node", entryPath)
	case "powershell":
		return exec.CommandContext(ctx, "powershell", "-File", entryPath)
	case "sh":
		if runtime.GOOS == "windows" {
			// Windows 无 sh：退化为 cmd（仅适合简单脚本）
			return exec.CommandContext(ctx, "cmd", "/c", entryPath)
		}
		return exec.CommandContext(ctx, "sh", entryPath)
	default:
		return exec.CommandContext(ctx, runtimeName, entryPath)
	}
}

// resolveRuntime 解析运行时名称：
// Windows 上 python3 常为 Store 占位别名（LookPath 能找到但执行报 9009），
// 优先用 python；都不可用时保持原名（由启动报错呈现）。
func resolveRuntime(name string) string {
	if runtime.GOOS != "windows" {
		return name
	}
	switch name {
	case "python3", "python":
		if _, err := exec.LookPath("python"); err == nil {
			return "python"
		}
		if _, err := exec.LookPath("python3"); err == nil {
			return "python3"
		}
	}
	return name
}

// killProcessTree 杀死进程树（Windows taskkill /T /F；其他平台杀主进程）。
func killProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	if runtime.GOOS == "windows" {
		exec.Command("taskkill", "/T", "/F", "/PID", fmt.Sprint(pid)).Run()
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		p.Kill()
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
