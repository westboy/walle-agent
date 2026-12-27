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
	// ErrFullAccessScopeChanged 表示已确认的授权边界发生变化，必须停止后续准入。
	// 暂时无法完成复核的错误不得使用该哨兵，避免把观察性刷新或临时故障升级为撤权。
	ErrFullAccessScopeChanged = errors.New("完全访问的对话或工具范围已变化，请重新确认")
	errFullAccessScope        = errors.New("完全访问授权与当前调用不匹配")
	errFullAccessEnded        = errors.New("本轮完全访问已撤回或到期")
	errFullAccessMissing      = errors.New("工具调用未取得本轮完全访问准入")
)

// FullAccessAuthority 是应用实例内不可跨实例借用的签发能力。
// 授权对象必须绑定当前工具注册表，单独构造参数不能取得受保护工具权限。
type FullAccessAuthority struct {
	marker byte
}

// NewFullAccessAuthority 由应用装配创建一次；测试可创建隔离实例。
func NewFullAccessAuthority() *FullAccessAuthority { return &FullAccessAuthority{} }

// FullAccessGrantSpec 是服务端已确认的一轮宿主访问范围。
// SessionID 非空表示会话授权；旧调用可保留 ExpiresAt 作为兼容回执。
type FullAccessGrantSpec struct {
	ID             string
	RunID          string
	ConversationID string
	ProjectID      string
	Workspace      string
	Tools          map[string]ToolCeiling
	ExpiresAt      *time.Time
	SessionID      string
	Authority      *FullAccessAuthority
	Validate       func(context.Context) error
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

// IsRestrictedTaskToolName 返回完全访问下单独准入的受限任务工具名。
func IsRestrictedTaskToolName(name string) bool {
	switch name {
	case "TaskCreate", "TaskList", "TaskGet", "TaskUpdate", "TaskComplete":
		return true
	default:
		return false
	}
}

// NewFullAccessGrant 由完成桌面确认和准备事务的 Run 持有独立授权。
// 会话授权还必须绑定当前应用实例的签发能力和逐次校验回调。
func NewFullAccessGrant(spec FullAccessGrantSpec) (*FullAccessGrant, error) {
	if strings.TrimSpace(spec.ID) == "" || strings.TrimSpace(spec.RunID) == "" || strings.TrimSpace(spec.ConversationID) == "" || !filepath.IsAbs(spec.Workspace) || len(spec.Tools) == 0 {
		return nil, errFullAccessScope
	}
	if spec.SessionID != "" {
		if spec.ExpiresAt != nil || spec.Authority == nil || spec.Validate == nil {
			return nil, errFullAccessScope
		}
	} else {
		if spec.ExpiresAt == nil || !spec.ExpiresAt.After(time.Now()) || spec.ExpiresAt.After(time.Now().Add(MaxFullAccessDuration)) {
			return nil, errFullAccessEnded
		}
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
	if g == nil {
		return
	}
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

func (g *FullAccessGrant) validateAuthority(registry *Registry) error {
	if g.spec.SessionID == "" {
		return nil
	}
	if registry == nil || registry.fullAccessAuthority == nil || registry.fullAccessAuthority != g.spec.Authority {
		return errFullAccessScope
	}
	if g.spec.Validate == nil {
		return errFullAccessScope
	}
	return nil
}

func (g *FullAccessGrant) admit(ctx context.Context, rc *RunContext, registry *Registry, entry Entry) (context.Context, func(), error) {
	if !g.matches(rc) || !entry.fullAccessBuiltin || entry.Disabled {
		return nil, nil, errFullAccessScope
	}
	if err := g.validateAuthority(registry); err != nil {
		return nil, nil, err
	}
	ceiling := ToolCeiling{Identity: entry.Identity, Version: entry.Version, Revision: entry.Revision, Risk: entry.Risk}
	if allowed, ok := g.spec.Tools[entry.Name]; !ok || allowed != ceiling {
		return nil, nil, errFullAccessScope
	}
	if g.spec.Validate != nil {
		if err := g.spec.Validate(ctx); err != nil {
			return nil, nil, err
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if g.revoked || g.expired() {
		return nil, nil, errFullAccessEnded
	}
	call := &fullAccessCall{grant: g, registry: registry, entry: entry}
	callCtx, cancel := context.WithCancel(ctx)
	if g.spec.ExpiresAt != nil {
		callCtx, cancel = context.WithDeadline(ctx, *g.spec.ExpiresAt)
	}
	g.active[call] = cancel
	finish := func() {
		g.mu.Lock()
		delete(g.active, call)
		g.mu.Unlock()
		cancel()
	}
	return context.WithValue(callCtx, fullAccessCallKey{}, call), finish, nil
}

func (g *FullAccessGrant) expired() bool {
	return g.spec.ExpiresAt != nil && !time.Now().Before(*g.spec.ExpiresAt)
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
	if call.grant.revoked || call.grant.expired() {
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
	if call.grant.spec.Validate != nil {
		if err := call.grant.spec.Validate(ctx); err != nil {
			if errors.Is(err, ErrFullAccessScopeChanged) {
				call.grant.Revoke()
			}
			return false, err
		}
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
	if call.grant.spec.Validate != nil {
		if err := call.grant.spec.Validate(ctx); err != nil {
			if errors.Is(err, ErrFullAccessScopeChanged) {
				call.grant.Revoke()
			}
			return err
		}
	}
	call.grant.mu.Lock()
	defer call.grant.mu.Unlock()
	if err := call.validateLocked(ctx); err != nil {
		return err
	}
	return start()
}
