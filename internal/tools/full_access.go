package tools

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const MaxFullAccessDuration = 30 * time.Minute

var (
	errFullAccessScope   = errors.New("完全访问授权与当前调用不匹配")
	errFullAccessEnded   = errors.New("本轮完全访问已撤回或到期")
	errFullAccessMissing = errors.New("工具调用未取得本轮完全访问准入")
)

// FullAccessGrantSpec 是服务端已确认的一轮宿主访问范围。
type FullAccessGrantSpec struct {
	ID             string
	RunID          string
	ConversationID string
	ProjectID      string
	Workspace      string
	Tools          map[string]ToolCeiling
	ExpiresAt      time.Time
}

// FullAccessGrant 只在本次进程中有效。审批准入与撤回使用同一把锁。
type FullAccessGrant struct {
	spec    FullAccessGrantSpec
	mu      sync.Mutex
	revoked bool
	active  map[*fullAccessCall]context.CancelFunc
}

type fullAccessCall struct {
	grant    *FullAccessGrant
	registry *Registry
	entry    Entry
}

type fullAccessCallKey struct{}

// IsFullAccessBuiltinName 返回工程契约允许的内置工具名。
func IsFullAccessBuiltinName(name string) bool {
	switch name {
	case "file_read", "dir_list", "grep", "file_write", "shell_exec", "web_fetch":
		return true
	default:
		return false
	}
}

// NewFullAccessGrant 由完成桌面确认和准备事务的 Run 持有独立授权。
func NewFullAccessGrant(spec FullAccessGrantSpec) (*FullAccessGrant, error) {
	if strings.TrimSpace(spec.ID) == "" || strings.TrimSpace(spec.RunID) == "" || strings.TrimSpace(spec.ConversationID) == "" || !filepath.IsAbs(spec.Workspace) || len(spec.Tools) == 0 {
		return nil, errFullAccessScope
	}
	now := time.Now()
	if !spec.ExpiresAt.After(now) || spec.ExpiresAt.After(now.Add(MaxFullAccessDuration)) {
		return nil, errFullAccessEnded
	}
	for name, tool := range spec.Tools {
		if !IsFullAccessBuiltinName(name) || tool.Identity == "" || tool.Revision == 0 {
			return nil, errFullAccessScope
		}
		switch tool.Risk {
		case RiskLow, RiskMedium, RiskHigh:
		default:
			return nil, errFullAccessScope
		}
	}
	spec.Tools = maps.Clone(spec.Tools)
	return &FullAccessGrant{spec: spec, active: make(map[*fullAccessCall]context.CancelFunc)}, nil
}

// Revoke 禁止后续准入并取消所有已准入调用，支持重复撤回。
func (g *FullAccessGrant) Revoke() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.revoked = true
	for _, cancel := range g.active {
		cancel()
	}
	clear(g.active)
}

func (g *FullAccessGrant) matches(rc *RunContext) bool {
	return rc != nil && rc.FullAccess == g && rc.RunID == g.spec.RunID && rc.ConversationID == g.spec.ConversationID &&
		rc.ProjectID == g.spec.ProjectID && rc.Workspace == g.spec.Workspace && rc.WorkspaceBound && rc.WorkspaceMode != "unbound" && rc.ValidateWorkspace != nil
}

func (g *FullAccessGrant) admit(ctx context.Context, rc *RunContext, registry *Registry, entry Entry) (context.Context, func(), error) {
	if !g.matches(rc) || !entry.fullAccessBuiltin || entry.Disabled {
		return nil, nil, errFullAccessScope
	}
	ceiling := ToolCeiling{Identity: entry.Identity, Version: entry.Version, Revision: entry.Revision, Risk: entry.Risk}
	if allowed, ok := g.spec.Tools[entry.Name]; !ok || allowed != ceiling {
		return nil, nil, errFullAccessScope
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if g.revoked || !time.Now().Before(g.spec.ExpiresAt) {
		return nil, nil, errFullAccessEnded
	}
	call := &fullAccessCall{grant: g, registry: registry, entry: entry}
	callCtx, cancel := context.WithDeadline(ctx, g.spec.ExpiresAt)
	g.active[call] = cancel
	finish := func() {
		g.mu.Lock()
		delete(g.active, call)
		g.mu.Unlock()
		cancel()
	}
	return context.WithValue(callCtx, fullAccessCallKey{}, call), finish, nil
}

func fullAccessCallFrom(ctx context.Context, toolName string) (*fullAccessCall, error) {
	rc, _ := RunContextFrom(ctx)
	call, _ := ctx.Value(fullAccessCallKey{}).(*fullAccessCall)
	if rc == nil || rc.FullAccess == nil {
		if call != nil {
			return nil, errFullAccessScope
		}
		return nil, nil
	}
	if call == nil || call.entry.Name != toolName || !call.grant.matches(rc) {
		return nil, errFullAccessMissing
	}
	return call, nil
}

func (call *fullAccessCall) validateLocked(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if call.grant.revoked || !time.Now().Before(call.grant.spec.ExpiresAt) {
		return errFullAccessEnded
	}
	if _, ok := call.grant.active[call]; !ok {
		return errFullAccessMissing
	}
	return nil
}

// FullAccessInvocation 区分普通执行与由审批管理器授权的指定内置工具调用。
func FullAccessInvocation(ctx context.Context, toolName string) (bool, error) {
	call, err := fullAccessCallFrom(ctx, toolName)
	if err != nil || call == nil {
		return false, err
	}
	if err := call.registry.ValidateEntry(call.entry); err != nil {
		call.grant.Revoke()
		return false, err
	}
	call.grant.mu.Lock()
	defer call.grant.mu.Unlock()
	err = call.validateLocked(ctx)
	return err == nil, err
}

// WithFullAccessLaunch 在同一准入门控内启动已纳入管理的进程。回调仅恢复受管进程。
func WithFullAccessLaunch(ctx context.Context, toolName string, start func() error) error {
	call, err := fullAccessCallFrom(ctx, toolName)
	if err != nil {
		return err
	}
	if call == nil {
		return errFullAccessMissing
	}
	call.registry.mu.RLock()
	defer call.registry.mu.RUnlock()
	if err := call.registry.validateEntryLocked(call.entry); err != nil {
		call.grant.Revoke()
		return err
	}
	call.grant.mu.Lock()
	defer call.grant.mu.Unlock()
	if err := call.validateLocked(ctx); err != nil {
		return err
	}
	return start()
}
