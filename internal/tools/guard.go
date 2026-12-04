package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
)

// RunContext 携带一次 Run 的上下文，供守卫工具做审批判定。
type RunContext struct {
	ConversationID string
	RunID          string
	MessageID      string
	PermissionMode PermissionMode
	Approval       *ApprovalManager
	Workspace      string
	InvokeTool     func(context.Context, string, string) (string, error)
}

type runContextKey struct{}

// WithRunContext 把 RunContext 注入 ctx。
func WithRunContext(ctx context.Context, rc *RunContext) context.Context {
	return context.WithValue(ctx, runContextKey{}, rc)
}

// RunContextFrom 从 ctx 取 RunContext。
func RunContextFrom(ctx context.Context) (*RunContext, bool) {
	rc, ok := ctx.Value(runContextKey{}).(*RunContext)
	return rc, ok
}

// WorkspaceFrom 返回当前 Run 的工具工作区。无 Run 工作区时兼容显式构造值。
func WorkspaceFrom(ctx context.Context, fallback string) string {
	if rc, ok := RunContextFrom(ctx); ok && rc != nil && rc.Workspace != "" {
		return rc.Workspace
	}
	return fallback
}

// PreToolHook 是工具执行前的钩子（T7 Hooks 接入点）。
// 返回 error 非 nil 表示拦截，工具不执行。
type PreToolHook func(ctx context.Context, name string, input json.RawMessage) error

// PostToolHook 是工具执行后的钩子（不阻断）。
type PostToolHook func(ctx context.Context, name string, input json.RawMessage, output string, execErr error)

// GuardedTool 包装 InvokableTool，加入审批与 Hook 链。
type GuardedTool struct {
	Entry
	preHook  PreToolHook
	postHook PostToolHook
}

// WrapWhitelist 按白名单过滤并用审批链包装，返回 ADK 可用工具集。
// 白名单支持 "*"（全部）与后缀通配（如 "mcp__*"）。
func (r *Registry) WrapWhitelist(whitelist []string, preHook PreToolHook, postHook PostToolHook) ([]tool.BaseTool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	selected := make(map[string]Entry)
	for _, pattern := range whitelist {
		switch {
		case pattern == "*":
			for n, e := range r.entries {
				selected[n] = e
			}
		case strings.HasSuffix(pattern, "*"):
			prefix := strings.TrimSuffix(pattern, "*")
			for n, e := range r.entries {
				if strings.HasPrefix(n, prefix) {
					selected[n] = e
				}
			}
		default:
			e, ok := r.entries[pattern]
			if !ok {
				return nil, fmt.Errorf("tool %q not registered", pattern)
			}
			selected[pattern] = e
		}
	}

	out := make([]tool.BaseTool, 0, len(selected))
	for _, e := range selected {
		out = append(out, &GuardedTool{Entry: e, preHook: preHook, postHook: postHook})
	}
	return out, nil
}

var _ tool.InvokableTool = (*GuardedTool)(nil)

func (g *GuardedTool) Info(ctx context.Context) (*schema.ToolInfo, error) {
	return g.Entry.Tool.Info(ctx)
}

// ExecuteGuarded 执行链：PreToolHook → 审批 → 原工具。
// GuardedTool 与 PTC 桥共用此逻辑（单一事实来源）。
func ExecuteGuarded(ctx context.Context, e Entry, argsJSON string, preHook PreToolHook) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	rc, ok := RunContextFrom(ctx)
	if !ok {
		return "", fmt.Errorf("tool %s called without run context", e.Name)
	}

	if preHook != nil {
		if err := preHook(ctx, e.Name, json.RawMessage(argsJSON)); err != nil {
			return fmt.Sprintf("[被 Hook 拦截] %v", err), nil
		}
	}

	if NeedsApproval(rc.PermissionMode, e.Risk) {
		decision, err := rc.Approval.Request(ctx, rc.ConversationID, rc.RunID, rc.MessageID, e.Name, json.RawMessage(argsJSON), e.Risk)
		if err != nil {
			return fmt.Sprintf("[审批未完成] %v", err), nil
		}
		if !decision.Allow {
			return "[用户拒绝了此次工具调用]", nil
		}
	}

	if err := ctx.Err(); err != nil {
		return "", err
	}
	return e.Tool.InvokableRun(ctx, argsJSON)
}

// InvokableRun 执行链：ExecuteGuarded（Hook→审批→执行）→ PostToolHook。
func (g *GuardedTool) InvokableRun(ctx context.Context, argumentsInJSON string, opts ...tool.Option) (string, error) {
	out, err := ExecuteGuarded(ctx, g.Entry, argumentsInJSON, g.preHook)
	if g.postHook != nil {
		g.postHook(ctx, g.Name, json.RawMessage(argumentsInJSON), out, err)
	}
	return out, err
}
