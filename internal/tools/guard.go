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
	ConversationID    string
	ProjectID         string
	RunID             string
	MessageID         string
	PermissionMode    PermissionMode
	Approval          *ApprovalManager
	Workspace         string
	WorkspaceMode     string
	WorkspaceBound    bool
	ToolCeilings      map[string]ToolCeiling
	ValidateWorkspace func(context.Context) error
	InvokeTool        func(context.Context, string, string) (string, error)
	Verification      *RunVerification
	FullAccess        *FullAccessGrant
	// MarkFullAccessUnverified records admitted operations whose external effects cannot be fully observed.
	MarkFullAccessUnverified func(context.Context) error
}

// RunVerification 只携带本实施 Run 已获确认的验证身份和命令。
type RunVerification struct {
	PlanID        string
	Version       int
	Commands      map[string]string
	FinishContext context.Context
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

// WorkspaceFrom 返回当前 Run 的有效工作区与是否存在有效根。
// 未绑定会话不会回退到应用目录；无 RunContext 时才兼容显式构造值。
func WorkspaceFrom(ctx context.Context, fallback string) (string, bool) {
	if rc, ok := RunContextFrom(ctx); ok && rc != nil {
		if rc.WorkspaceMode == "unbound" {
			return "", false
		}
		bound := rc.WorkspaceBound || rc.WorkspaceMode == "bound" || rc.WorkspaceMode == "legacy" || (rc.WorkspaceMode == "" && rc.Workspace != "")
		if !bound || rc.Workspace == "" {
			return "", false
		}
		return rc.Workspace, true
	}
	if fallback == "" {
		return "", false
	}
	return fallback, true
}

// PreToolHook 是工具执行前的钩子（T7 Hooks 接入点）。
// 返回 error 非 nil 表示拦截，工具不执行。
type PreToolHook func(ctx context.Context, name string, input json.RawMessage) error

// PostToolHook 是工具执行后的钩子（不阻断）。
type PostToolHook func(ctx context.Context, name string, input json.RawMessage, output string, execErr error)

// GuardedTool 包装 InvokableTool，加入审批与 Hook 链。
type GuardedTool struct {
	Entry
	registry *Registry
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
				if !e.Disabled {
					selected[n] = e
				}
			}
		case strings.HasSuffix(pattern, "*"):
			prefix := strings.TrimSuffix(pattern, "*")
			for n, e := range r.entries {
				if !e.Disabled && strings.HasPrefix(n, prefix) {
					selected[n] = e
				}
			}
		default:
			e, ok := r.entries[pattern]
			if !ok {
				return nil, fmt.Errorf("tool %q not registered", pattern)
			}
			if e.Disabled {
				return nil, fmt.Errorf("tool %q is disabled", pattern)
			}
			selected[pattern] = e
		}
	}

	out := make([]tool.BaseTool, 0, len(selected))
	for _, e := range selected {
		out = append(out, &GuardedTool{Entry: e, registry: r, preHook: preHook, postHook: postHook})
	}
	return out, nil
}

var _ tool.InvokableTool = (*GuardedTool)(nil)

func (g *GuardedTool) Info(ctx context.Context) (*schema.ToolInfo, error) {
	return g.Entry.Tool.Info(ctx)
}

func (g *GuardedTool) validate(ctx context.Context) error {
	rc, _ := RunContextFrom(ctx)
	if rc != nil && rc.FullAccess != nil {
		if rc.ValidateWorkspace == nil {
			return errFullAccessScope
		}
		if err := rc.ValidateWorkspace(ctx); err != nil {
			rc.FullAccess.Revoke()
			return err
		}
	}
	if g.registry != nil {
		if err := g.registry.ValidateEntry(g.Entry); err != nil {
			if rc != nil && rc.FullAccess != nil {
				rc.FullAccess.Revoke()
			}
			return err
		}
	}
	if rc != nil && rc.FullAccess == nil && rc.ValidateWorkspace != nil {
		return rc.ValidateWorkspace(ctx)
	}
	return nil
}

// ExecuteGuarded 执行链：PreToolHook → 审批 → 原工具。
// GuardedTool 与 PTC 桥共用此逻辑（单一事实来源）。
func ExecuteGuarded(ctx context.Context, e Entry, argsJSON string, preHook PreToolHook) (string, error) {
	out, _, err := executeGuarded(ctx, e, argsJSON, preHook, nil, nil)
	return out, err
}

func executeGuarded(ctx context.Context, e Entry, argsJSON string, preHook PreToolHook, validate func(context.Context) error, registry *Registry) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	rc, ok := RunContextFrom(ctx)
	if !ok || rc == nil {
		return "", false, fmt.Errorf("tool %s called without run context", e.Name)
	}

	reject := func(err error) (string, bool, error) {
		return fmt.Sprintf("[工具调用已拒绝] %v", err), false, nil
	}
	if rc.FullAccess != nil && !rc.FullAccess.matches(rc) {
		return reject(errFullAccessScope)
	}
	if validate != nil {
		if err := validate(ctx); err != nil {
			return reject(err)
		}
	}
	if rc.FullAccess != nil {
		if preHook != nil {
			return reject(fmt.Errorf("完全访问不允许运行 Hook"))
		}
		callCtx, finish, err := rc.Approval.admitFullAccess(ctx, rc, registry, e)
		if err != nil {
			return reject(err)
		}
		defer finish()
		if _, err := FullAccessInvocation(callCtx, e.Name); err != nil {
			return reject(err)
		}
		if rc.MarkFullAccessUnverified != nil && (e.Name == "shell_exec" || e.Name == "web_fetch") {
			if err := rc.MarkFullAccessUnverified(callCtx); err != nil {
				return reject(fmt.Errorf("无法保存完全访问的操作结果"))
			}
		}
		out, err := e.Tool.InvokableRun(callCtx, argsJSON)
		return out, true, err
	}

	if preHook != nil {
		if err := preHook(ctx, e.Name, json.RawMessage(argsJSON)); err != nil {
			return fmt.Sprintf("[被 Hook 拦截] %v", err), false, nil
		}
	}
	if validate != nil {
		if err := validate(ctx); err != nil {
			return reject(err)
		}
	}

	if NeedsApproval(rc.PermissionMode, e.Risk) {
		if rc.Approval == nil {
			return "[工具调用已拒绝] 审批服务不可用", false, nil
		}
		source := ApprovalSource{
			ProjectID: rc.ProjectID, ConversationID: rc.ConversationID, RunID: rc.RunID, MessageID: rc.MessageID,
			Workspace: rc.Workspace, WorkspaceMode: rc.WorkspaceMode,
			ToolIdentity: e.Identity, ToolVersion: e.Version, ToolRevision: e.Revision,
		}
		decision, err := rc.Approval.RequestWithSource(ctx, source, e.Name, json.RawMessage(argsJSON), e.Risk)
		if err != nil {
			return fmt.Sprintf("[审批未完成] %v", err), false, nil
		}
		if !decision.Allow {
			return "[用户拒绝了此次工具调用]", false, nil
		}
	}
	if validate != nil {
		if err := validate(ctx); err != nil {
			return reject(err)
		}
	}

	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	out, err := e.Tool.InvokableRun(ctx, argsJSON)
	return out, true, err
}

// InvokableRun 执行链：ExecuteGuarded（Hook→审批→执行）→ PostToolHook。
func (g *GuardedTool) InvokableRun(ctx context.Context, argumentsInJSON string, opts ...tool.Option) (string, error) {
	if rc, _ := RunContextFrom(ctx); rc != nil && rc.FullAccess != nil && g.postHook != nil {
		return "[工具调用已拒绝] 完全访问不允许运行 Hook", nil
	}
	out, executed, err := executeGuarded(ctx, g.Entry, argumentsInJSON, g.preHook, g.validate, g.registry)
	if executed && g.postHook != nil && ctx.Err() == nil && g.validate(ctx) == nil {
		g.postHook(ctx, g.Name, json.RawMessage(argumentsInJSON), out, err)
	}
	return out, err
}
