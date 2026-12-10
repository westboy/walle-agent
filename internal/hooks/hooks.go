// Package hooks 实现 Agent 生命周期事件钩子：
// 用户在 hooks.json 中声明"当某事件发生时运行某脚本"，
// 脚本经 stdin 接收事件 JSON，非零退出码可阻断操作（PreToolUse）。
package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/tools"
)

// Event 类型。
const (
	EventPreToolUse       = "PreToolUse"
	EventPostToolUse      = "PostToolUse"
	EventUserPromptSubmit = "UserPromptSubmit"
	EventSessionStart     = "SessionStart"
)

// HookConfig 单条钩子配置。
type HookConfig struct {
	Event     string `json:"event"`
	Matcher   string `json:"matcher"`   // 工具名匹配（"*" 匹配全部）；非工具事件忽略
	Command   string `json:"command"`   // 本地 shell 命令
	TimeoutMs int    `json:"timeoutMs"` // 默认 5000，上限 30000
}

type hooksFile struct {
	Hooks []HookConfig `json:"hooks"`
}

// Engine 钩子执行器（配置在加载后只读，并发安全）。
type Engine struct {
	mu     sync.RWMutex
	config map[string][]HookConfig // event → configs
}

// Load 从多个目录加载 hooks.json 并合并（后者优先追加）。
// 目录顺序：用户级 → 项目级。文件不存在是合法情况。
// Load 从多个目录加载 hooks.json 并合并（用户级在前、项目级在后，文件缺失合法）。
func Load(dirs ...string) (*Engine, error) {
	e := &Engine{config: make(map[string][]HookConfig)}
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		path := filepath.Join(dir, "hooks.json")
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		var f hooksFile
		if err := json.Unmarshal(data, &f); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		for _, h := range f.Hooks {
			if h.Event == "" || h.Command == "" {
				continue
			}
			if h.Matcher == "" {
				h.Matcher = "*"
			}
			if h.TimeoutMs <= 0 {
				h.TimeoutMs = 5000
			}
			if h.TimeoutMs > 30000 {
				h.TimeoutMs = 30000
			}
			e.config[h.Event] = append(e.config[h.Event], h)
		}
	}
	return e, nil
}

// Empty 返回无配置的引擎（避免调用方到处判 nil）。
// Empty 返回无配置的引擎（避免调用方到处判 nil）。
func Empty() *Engine { return &Engine{config: make(map[string][]HookConfig)} }

// HookContext 是传给钩子脚本的事件上下文。
type HookContext struct {
	Event          string          `json:"event"`
	Tool           string          `json:"tool,omitempty"`
	Input          json.RawMessage `json:"input,omitempty"`
	Output         string          `json:"output,omitempty"`
	Workspace      string          `json:"workspace,omitempty"`
	ConversationID string          `json:"conversationId,omitempty"`
	RunID          string          `json:"runId,omitempty"`
}

// RunPre 执行 PreToolUse 钩子链。
// 任一钩子非零退出 → 返回 error（工具被拦截）。
func (e *Engine) RunPre(ctx context.Context, hc HookContext) error {
	return e.run(ctx, EventPreToolUse, hc)
}

// RunPost 执行 PostToolUse 钩子链（不拦截，仅记录/注入）。
func (e *Engine) RunPost(ctx context.Context, hc HookContext) {
	_ = e.RunPostResult(ctx, hc)
}

// RunPostResult reports the execution outcome for callers that persist a receipt for the hook.
func (e *Engine) RunPostResult(ctx context.Context, hc HookContext) error {
	return e.run(ctx, EventPostToolUse, hc)
}

func (e *Engine) run(ctx context.Context, event string, hc HookContext) error {
	e.mu.RLock()
	configs := e.config[event]
	e.mu.RUnlock()
	if len(configs) == 0 {
		return nil
	}

	payload, err := json.Marshal(hc)
	if err != nil {
		return nil // 序列化失败不阻断主流程
	}

	for _, h := range configs {
		if !matchTool(h.Matcher, hc.Tool) {
			continue
		}
		timeout := time.Duration(h.TimeoutMs) * time.Millisecond
		runCtx, cancel := context.WithTimeout(ctx, timeout)
		out, err := runCommand(runCtx, h.Command, payload)
		cancel()
		if err != nil {
			return fmt.Errorf("hook %q blocked %s: %w%s", h.Command, event, err, formatOut(out))
		}
	}
	return nil
}

// matchTool 判断 matcher 是否命中工具名（"*" 通配；非工具事件不匹配）。
func matchTool(matcher, tool string) bool {
	if matcher == "*" {
		return true
	}
	if tool == "" {
		return false
	}
	return matcher == tool
}

func runCommand(ctx context.Context, command string, stdin []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("cmd", "/c", command)
	} else {
		cmd = exec.Command("sh", "-c", command)
	}
	cmd.Stdin = strings.NewReader(string(stdin))

	const maxHookOutput = 16 * 1024
	buf := tools.NewBoundedBuffer(maxHookOutput)
	cmd.Stdout = buf
	cmd.Stderr = buf

	if err := cmd.Start(); err != nil {
		return "", err
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case err := <-done:
		out := buf.String()
		if buf.Truncated() {
			out += fmt.Sprintf("\n（输出超过 %d 字节已截断）", maxHookOutput)
		}
		return out, err
	case <-ctx.Done():
		killProcessTree(cmd.Process.Pid)
		<-done // 等待进程退出（杀进程树后应很快）
		return "", fmt.Errorf("hook timed out")
	}
}

// killProcessTree 杀死进程树：Windows 用 taskkill /T /F，其他平台杀主进程
// （sh -c 通常 exec 替换为子进程，杀主进程即可）。
// killProcessTree 杀死进程树：Windows 用 taskkill /T /F，其他平台杀主进程。
func killProcessTree(pid int) {
	if runtime.GOOS == "windows" {
		exec.Command("taskkill", "/T", "/F", "/PID", fmt.Sprint(pid)).Run()
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		p.Kill()
	}
}

// formatOut 把 Hook 输出格式化为错误附注。
func formatOut(out string) string {
	out = strings.TrimSpace(out)
	if out == "" {
		return ""
	}
	return " (output: " + out + ")"
}

// HasHooks 返回是否配置了某事件的钩子（供 UI 展示）。
func (e *Engine) HasHooks(event string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return len(e.config[event]) > 0
}

// Matching 返回会命中给定工具集合的钩子配置副本。
func (e *Engine) Matching(event string, toolNames []string) []HookConfig {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var out []HookConfig
	for _, config := range e.config[event] {
		for _, name := range toolNames {
			if matchTool(config.Matcher, name) {
				out = append(out, config)
				break
			}
		}
	}
	return out
}
