package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/eventbus"

	"github.com/cloudwego/eino/components/tool/utils"
)

func fullAccessTestGuard(t *testing.T, toolName string, run func(context.Context, struct{}) (string, error)) (*Registry, *RunContext, *GuardedTool, *eventbus.Bus) {
	t.Helper()
	builtin, err := utils.InferTool(toolName, "test guarded builtin", run)
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry()
	if err := registry.RegisterFullAccessBuiltin(Entry{Name: toolName, Risk: RiskHigh, Tool: builtin}); err != nil {
		t.Fatal(err)
	}
	entry, _ := registry.Get(toolName)
	expires := time.Now().Add(time.Minute)
	scope := FullAccessGrantSpec{
		ID: "grant", RunID: "run", ConversationID: "conversation", ProjectID: "project", Workspace: t.TempDir(),
		ExpiresAt: &expires,
		Tools:     map[string]ToolCeiling{entry.Name: {Identity: entry.Identity, Version: entry.Version, Revision: entry.Revision, Risk: entry.Risk}},
	}
	grant, err := NewFullAccessGrant(scope)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(grant.Revoke)
	bus := eventbus.New(8)
	rc := &RunContext{
		FullAccess: grant, RunID: scope.RunID, ConversationID: scope.ConversationID, ProjectID: scope.ProjectID,
		Workspace: scope.Workspace, WorkspaceBound: true, WorkspaceMode: "bound", Approval: NewApprovalManager(bus),
		ValidateWorkspace: func(context.Context) error { return nil },
	}
	guarded, err := registry.WrapWhitelist([]string{toolName}, nil, nil)
	if err != nil || len(guarded) != 1 {
		t.Fatalf("wrap builtin: %v", err)
	}
	return registry, rc, guarded[0].(*GuardedTool), bus
}

func TestFullAccessUsesOnlyAdmittedLiveBuiltin(t *testing.T) {
	const toolName = "file_write"
	calls := 0
	registry, rc, guard, bus := fullAccessTestGuard(t, toolName, func(ctx context.Context, _ struct{}) (string, error) {
		ok, err := FullAccessInvocation(ctx, toolName)
		if err != nil || !ok {
			return "", errors.New("missing live admission")
		}
		calls++
		return "executed", nil
	})
	events, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	ctx := WithRunContext(context.Background(), rc)
	if ok, err := FullAccessInvocation(ctx, toolName); ok || err == nil {
		t.Fatalf("raw Run context alone gave access: %v %v", ok, err)
	}
	wrongRun := *rc
	wrongRun.RunID = "other-run"
	assertRejected := func(callCtx context.Context, tool *GuardedTool) {
		t.Helper()
		if out, err := tool.InvokableRun(callCtx, `{}`); err != nil || !strings.Contains(out, "工具调用已拒绝") {
			t.Fatalf("ineligible invocation result = %q, %v", out, err)
		}
	}
	assertRejected(WithRunContext(context.Background(), &wrongRun), guard)
	assertRejected(WithoutApprovalPrompts(ctx), guard)
	if out, err := guard.InvokableRun(ctx, `{}`); err != nil || out != "executed" {
		t.Fatalf("authorized builtin result = %q, %v", out, err)
	}
	select {
	case event := <-events:
		t.Fatalf("preapproved tool requested another approval: %+v", event)
	default:
	}

	entry, _ := registry.Get(toolName)
	if err := registry.Register(entry); err != nil {
		t.Fatal(err)
	}
	eligible, err := registry.SnapshotFullAccessTools([]string{"*"})
	if err != nil || len(eligible) != 0 {
		t.Fatalf("ordinary replacement retained builtin provenance: %+v, %v", eligible, err)
	}
	assertRejected(ctx, guard)
	if calls != 1 {
		t.Fatalf("builtin ran %d times, want 1", calls)
	}
}

func TestFullAccessRevokeRejectsLaunchAndNewCalls(t *testing.T) {
	started := make(chan struct{}, 1)
	resumed := make(chan struct{}, 1)
	_, rc, guard, _ := fullAccessTestGuard(t, "shell_exec", func(ctx context.Context, _ struct{}) (string, error) {
		started <- struct{}{}
		<-ctx.Done()
		return "", WithFullAccessLaunch(ctx, "shell_exec", func() error {
			resumed <- struct{}{}
			return nil
		})
	})
	ctx, cancel := context.WithTimeout(WithRunContext(context.Background(), rc), 3*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := guard.InvokableRun(ctx, `{}`)
		result <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("admitted call did not start")
	}
	rc.FullAccess.Revoke()
	select {
	case err := <-result:
		// 撤权取消的是已准入调用的派生上下文，守卫交模型非致命结果；撤权后恢复启动必须被阻断。
		if err != nil {
			t.Fatalf("revoked launch escaped guard as fatal error: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("revocation did not cancel the admitted call")
	}
	if out, err := guard.InvokableRun(ctx, `{}`); err != nil || !strings.Contains(out, "已撤回") {
		t.Fatalf("re-entry after revocation = %q, %v", out, err)
	}
	select {
	case <-resumed:
		t.Fatal("process resumed after revocation")
	default:
	}
}

func TestFullAccessSessionGrantBindsAuthorityAndRevalidates(t *testing.T) {
	builtin, err := utils.InferTool("file_read", "test session builtin", func(context.Context, struct{}) (string, error) { return "ok", nil })
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry()
	if err := registry.RegisterFullAccessBuiltin(Entry{Name: "file_read", Risk: RiskLow, Tool: builtin}); err != nil {
		t.Fatal(err)
	}
	authority := NewFullAccessAuthority()
	if err := registry.BindFullAccessAuthority(authority); err != nil {
		t.Fatal(err)
	}
	entry, _ := registry.Get("file_read")
	validations := 0
	grant, err := NewFullAccessGrant(FullAccessGrantSpec{ID: "session-grant", RunID: "run", ConversationID: "conversation",
		Workspace: t.TempDir(), SessionID: "session", Authority: authority,
		Tools:    map[string]ToolCeiling{"file_read": {Identity: entry.Identity, Version: entry.Version, Revision: entry.Revision, Risk: entry.Risk}},
		Validate: func(context.Context) error { validations++; return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer grant.Revoke()
	rc := &RunContext{FullAccess: grant, RunID: "run", ConversationID: "conversation", Workspace: grant.spec.Workspace,
		WorkspaceBound: true, WorkspaceMode: "bound", Approval: NewApprovalManager(eventbus.New(8)), ValidateWorkspace: func(context.Context) error { return nil }}
	guarded, err := registry.WrapWhitelist([]string{"file_read"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithRunContext(context.Background(), rc)
	if out, err := guarded[0].(*GuardedTool).InvokableRun(ctx, `{}`); err != nil || out != "ok" || validations == 0 {
		t.Fatalf("session grant invocation = %q, %v, validations %d", out, err, validations)
	}

	otherRegistry := NewRegistry()
	if err := otherRegistry.RegisterFullAccessBuiltin(entry); err != nil {
		t.Fatal(err)
	}
	otherEntry, _ := otherRegistry.Get("file_read")
	otherGrant, err := NewFullAccessGrant(FullAccessGrantSpec{ID: "other", RunID: "run", ConversationID: "conversation",
		Workspace: grant.spec.Workspace, SessionID: "session", Authority: NewFullAccessAuthority(),
		Tools:    map[string]ToolCeiling{"file_read": {Identity: otherEntry.Identity, Version: otherEntry.Version, Revision: otherEntry.Revision, Risk: otherEntry.Risk}},
		Validate: func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer otherGrant.Revoke()
	otherRC := *rc
	otherRC.FullAccess = otherGrant
	otherGuarded, err := otherRegistry.WrapWhitelist([]string{"file_read"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := otherGuarded[0].(*GuardedTool).InvokableRun(WithRunContext(context.Background(), &otherRC), `{}`); err != nil || !strings.Contains(out, "已拒绝") {
		t.Fatalf("cross-instance grant invoked: %q, %v", out, err)
	}
}

func TestFullAccessTransientValidationFailureDoesNotRevoke(t *testing.T) {
	_, rc, guard, _ := fullAccessTestGuard(t, "file_read", func(context.Context, struct{}) (string, error) { return "ok", nil })
	validations := 0
	rc.ValidateWorkspace = func(context.Context) error {
		validations++
		if validations == 1 {
			return errors.New("temporary validation failure")
		}
		return nil
	}
	ctx := WithRunContext(context.Background(), rc)
	if out, err := guard.InvokableRun(ctx, `{}`); err != nil || !strings.Contains(out, "temporary validation failure") {
		t.Fatalf("transient validation result = %q, %v", out, err)
	}
	if out, err := guard.InvokableRun(ctx, `{}`); err != nil || out != "ok" {
		t.Fatalf("grant after transient validation = %q, %v", out, err)
	}
}

func TestFullAccessScopeChangedValidationRevokes(t *testing.T) {
	_, rc, guard, _ := fullAccessTestGuard(t, "file_read", func(context.Context, struct{}) (string, error) { return "ok", nil })
	validations := 0
	rc.ValidateWorkspace = func(context.Context) error {
		validations++
		if validations == 1 {
			return ErrFullAccessScopeChanged
		}
		return nil
	}
	ctx := WithRunContext(context.Background(), rc)
	if out, err := guard.InvokableRun(ctx, `{}`); err != nil || !strings.Contains(out, ErrFullAccessScopeChanged.Error()) {
		t.Fatalf("scope change result = %q, %v", out, err)
	}
	if out, err := guard.InvokableRun(ctx, `{}`); err != nil || !strings.Contains(out, "已撤回") {
		t.Fatalf("entry after scope change = %q, %v", out, err)
	}
}

func TestFullAccessInvocationTransientValidationDoesNotRevoke(t *testing.T) {
	registry, rc, guard, _ := fullAccessTestGuard(t, "file_read", func(ctx context.Context, _ struct{}) (string, error) {
		ok, err := FullAccessInvocation(ctx, "file_read")
		if err != nil || !ok {
			return "", err
		}
		return "ok", nil
	})
	validations := 0
	rc.FullAccess.spec.Validate = func(context.Context) error {
		validations++
		if validations == 2 {
			return errors.New("temporary live validation failure")
		}
		return nil
	}
	ctx := WithRunContext(context.Background(), rc)
	if out, err := guard.InvokableRun(ctx, `{}`); err != nil || !strings.Contains(out, "temporary live validation failure") {
		t.Fatalf("live transient validation result = %q, %v", out, err)
	}
	if out, err := guard.InvokableRun(ctx, `{}`); err != nil || out != "ok" {
		t.Fatalf("grant after live transient validation = %q, %v", out, err)
	}
	if err := registry.ValidateEntry(guard.Entry); err != nil {
		t.Fatalf("registry changed during transient validation: %v", err)
	}
}

func TestFullAccessAuthorizesNonHostTaskTool(t *testing.T) {
	host, err := utils.InferTool("file_read", "host", func(context.Context, struct{}) (string, error) { return "host", nil })
	if err != nil {
		t.Fatal(err)
	}
	task, err := utils.InferTool("TaskCreate", "task", func(context.Context, struct{}) (string, error) { return "task", nil })
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry()
	if err := registry.RegisterFullAccessBuiltin(Entry{Name: "file_read", Risk: RiskLow, Tool: host}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(Entry{Name: "TaskCreate", Risk: RiskLow, Tool: task, Effect: EffectNone}); err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(time.Minute)
	if _, err := NewFullAccessGrant(FullAccessGrantSpec{ID: "grant", RunID: "run", ConversationID: "conversation",
		Workspace: t.TempDir(), ExpiresAt: &expires, Tools: map[string]ToolCeiling{}}); err == nil {
		t.Fatal("empty grant was accepted")
	}
	hostEntry, _ := registry.Get("file_read")
	taskEntry, _ := registry.Get("TaskCreate")
	grant, err := NewFullAccessGrant(FullAccessGrantSpec{ID: "grant", RunID: "run", ConversationID: "conversation",
		Workspace: t.TempDir(), ExpiresAt: &expires, Tools: map[string]ToolCeiling{
			"file_read":  {Identity: hostEntry.Identity, Version: hostEntry.Version, Revision: hostEntry.Revision, Risk: hostEntry.Risk},
			"TaskCreate": {Identity: taskEntry.Identity, Version: taskEntry.Version, Revision: taskEntry.Revision, Risk: taskEntry.Risk},
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer grant.Revoke()
	rc := &RunContext{FullAccess: grant, RunID: "run", ConversationID: "conversation", Workspace: grant.spec.Workspace,
		WorkspaceBound: true, WorkspaceMode: "bound", Approval: NewApprovalManager(eventbus.New(8)), ValidateWorkspace: func(context.Context) error { return nil }}
	guarded, err := registry.WrapWhitelist([]string{"TaskCreate"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := guarded[0].(*GuardedTool).InvokableRun(WithRunContext(context.Background(), rc), `{}`); err != nil || out != "task" {
		t.Fatalf("non-host task tool = %q, %v", out, err)
	}
	grant.spec.Validate = func(context.Context) error { return errors.New("revoked") }
	if out, err := guarded[0].(*GuardedTool).InvokableRun(WithRunContext(context.Background(), rc), `{}`); err != nil || !strings.Contains(out, "已拒绝") {
		t.Fatalf("revoked task tool = %q, %v", out, err)
	}
}

func TestFullAccessNonHostToolSkipsApprovalAndRunsHooks(t *testing.T) {
	var calls, validations, preHooks, postHooks int
	implementation, err := utils.InferTool("save_memory", "full access non-host fixture", func(context.Context, struct{}) (string, error) {
		calls++
		return "saved", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry()
	if err := registry.Register(Entry{Name: "save_memory", Risk: RiskHigh, Tool: implementation, Effect: EffectNone,
		ValidateInput: func(context.Context, string) error { validations++; return nil }}); err != nil {
		t.Fatal(err)
	}
	entry, _ := registry.Get("save_memory")
	expires := time.Now().Add(time.Minute)
	grant, err := NewFullAccessGrant(FullAccessGrantSpec{ID: "grant", RunID: "run", ConversationID: "conversation",
		Workspace: t.TempDir(), ExpiresAt: &expires,
		Tools: map[string]ToolCeiling{"save_memory": {Identity: entry.Identity, Version: entry.Version, Revision: entry.Revision, Risk: entry.Risk}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer grant.Revoke()
	bus := eventbus.New(8)
	events, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	rc := &RunContext{FullAccess: grant, RunID: "run", ConversationID: "conversation", Workspace: grant.spec.Workspace,
		WorkspaceBound: true, WorkspaceMode: "bound", PermissionMode: PermStrict, Approval: NewApprovalManager(bus),
		ValidateWorkspace: func(context.Context) error { return nil }}
	guarded, err := registry.WrapWhitelist([]string{"save_memory"}, func(context.Context, string, json.RawMessage) error {
		preHooks++
		return nil
	}, func(context.Context, string, json.RawMessage, string, error) error {
		postHooks++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := guarded[0].(*GuardedTool).InvokableRun(WithRunContext(context.Background(), rc), `{}`)
	if err != nil || out != "saved" || calls != 1 || validations != 1 || preHooks != 1 || postHooks != 1 {
		t.Fatalf("result=%q err=%v calls=%d validate=%d pre=%d post=%d", out, err, calls, validations, preHooks, postHooks)
	}
	select {
	case event := <-events:
		t.Fatalf("full access requested approval: %+v", event)
	default:
	}
}

func TestFullAccessNonHostToolCannotUseHostPath(t *testing.T) {
	workspace := t.TempDir()
	external := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(external, []byte("host-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	implementation, err := utils.InferTool("project_map", "non-host path fixture", func(ctx context.Context, in struct{ Path string }) (string, error) {
		target, err := OpenFileToolPath(ctx, "project_map", workspace, in.Path)
		if err != nil {
			return "", err
		}
		defer target.Close()
		data, err := target.ReadFile(ctx, target.Relative)
		return string(data), err
	})
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry()
	if err := registry.Register(Entry{Name: "project_map", Risk: RiskLow, Tool: implementation, Effect: EffectNone}); err != nil {
		t.Fatal(err)
	}
	entry, _ := registry.Get("project_map")
	expires := time.Now().Add(time.Minute)
	grant, err := NewFullAccessGrant(FullAccessGrantSpec{ID: "grant", RunID: "run", ConversationID: "conversation",
		Workspace: workspace, ExpiresAt: &expires,
		Tools: map[string]ToolCeiling{"project_map": {Identity: entry.Identity, Version: entry.Version, Revision: entry.Revision, Risk: entry.Risk}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer grant.Revoke()
	rc := &RunContext{FullAccess: grant, RunID: "run", ConversationID: "conversation", Workspace: workspace,
		WorkspaceBound: true, WorkspaceMode: "bound", Approval: NewApprovalManager(eventbus.New(8)),
		ValidateWorkspace: func(context.Context) error { return nil }}
	guarded, err := registry.WrapWhitelist([]string{"project_map"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"path": external})
	out, err := guarded[0].(*GuardedTool).InvokableRun(WithRunContext(context.Background(), rc), string(args))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "host-secret") || !strings.Contains(out, "已授权工作区") {
		t.Fatalf("non-host tool escaped workspace boundary: %q", out)
	}
}

func TestFullAccessStableIdentityAllowsRegistryRevisionChange(t *testing.T) {
	implementation, err := utils.InferTool("load_skill", "stable identity fixture", func(context.Context, struct{}) (string, error) { return "ok", nil })
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry()
	if err := registry.Register(Entry{Name: "load_skill", Identity: "skill:load_skill", Version: "1", Risk: RiskLow, Tool: implementation, Effect: EffectNone}); err != nil {
		t.Fatal(err)
	}
	entry, _ := registry.Get("load_skill")
	expires := time.Now().Add(time.Minute)
	grant, err := NewFullAccessGrant(FullAccessGrantSpec{ID: "grant", RunID: "run", ConversationID: "conversation",
		Workspace: t.TempDir(), ExpiresAt: &expires,
		Tools: map[string]ToolCeiling{"load_skill": {Identity: entry.Identity, Version: entry.Version, Revision: entry.Revision, Risk: entry.Risk}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer grant.Revoke()
	if err := registry.Register(Entry{Name: "load_skill", Identity: "skill:load_skill", Version: "1", Risk: RiskLow, Tool: implementation, Effect: EffectNone}); err != nil {
		t.Fatal(err)
	}
	current, _ := registry.Get("load_skill")
	if current.Revision == entry.Revision {
		t.Fatal("fixture did not change registry revision")
	}
	guarded, err := registry.WrapWhitelist([]string{"load_skill"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rc := &RunContext{FullAccess: grant, RunID: "run", ConversationID: "conversation", Workspace: grant.spec.Workspace,
		WorkspaceBound: true, WorkspaceMode: "bound", Approval: NewApprovalManager(eventbus.New(8)),
		ValidateWorkspace: func(context.Context) error { return nil }}
	if out, err := guarded[0].(*GuardedTool).InvokableRun(WithRunContext(context.Background(), rc), `{}`); err != nil || out != "ok" {
		t.Fatalf("stable identity after revision change = %q, %v", out, err)
	}
}

func TestFullAccessChildGrantInheritsAndRevokesWithParent(t *testing.T) {
	host, err := utils.InferTool("file_read", "child host fixture", func(context.Context, struct{}) (string, error) { return "host", nil })
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	childTool, err := utils.InferTool("save_memory", "child non-host fixture", func(ctx context.Context, _ struct{}) (string, error) {
		started <- struct{}{}
		<-ctx.Done()
		return "", ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry()
	if err := registry.RegisterFullAccessBuiltin(Entry{Name: "file_read", Risk: RiskLow, Tool: host}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(Entry{Name: "save_memory", Risk: RiskHigh, Tool: childTool, Effect: EffectNone}); err != nil {
		t.Fatal(err)
	}
	hostEntry, _ := registry.Get("file_read")
	childEntry, _ := registry.Get("save_memory")
	ceilings := map[string]ToolCeiling{
		"file_read":   {Identity: hostEntry.Identity, Version: hostEntry.Version, Revision: hostEntry.Revision, Risk: hostEntry.Risk},
		"save_memory": {Identity: childEntry.Identity, Version: childEntry.Version, Revision: childEntry.Revision, Risk: childEntry.Risk},
	}
	expires := time.Now().Add(time.Minute)
	parent, err := NewFullAccessGrant(FullAccessGrantSpec{ID: "parent", RunID: "parent-run", ConversationID: "parent-conversation",
		Workspace: t.TempDir(), ExpiresAt: &expires, Tools: ceilings})
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Revoke()
	child, err := parent.DeriveChild(FullAccessGrantSpec{ID: "child", RunID: "child-run", ConversationID: "child-conversation",
		Workspace: t.TempDir(), Tools: ceilings})
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancelRun := context.WithCancel(context.Background())
	stopRevoke := child.OnRevoke(cancelRun)
	defer stopRevoke()
	guarded, err := registry.WrapWhitelist([]string{"save_memory"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rc := &RunContext{FullAccess: child, RunID: "child-run", ConversationID: "child-conversation", Workspace: child.spec.Workspace,
		WorkspaceBound: true, WorkspaceMode: "bound", Approval: NewApprovalManager(eventbus.New(8)),
		ValidateWorkspace: func(context.Context) error { return nil }}
	ctx, cancel := context.WithTimeout(WithRunContext(context.Background(), rc), 3*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := guarded[0].(*GuardedTool).InvokableRun(ctx, `{}`)
		result <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("child tool did not start")
	}
	parent.Revoke()
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("child revocation escaped as fatal error: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("parent revocation did not cancel child tool")
	}
	select {
	case <-runCtx.Done():
	default:
		t.Fatal("parent revocation did not cancel derived run context")
	}
	if err := child.Validate(context.Background()); err == nil {
		t.Fatal("child grant remained valid after parent revocation")
	}
}
func TestFullAccessToolIntersectionDoesNotAdmitNewOrChangedTools(t *testing.T) {
	registry := NewRegistry()
	original, err := utils.InferTool("load_skill", "original", func(context.Context, struct{}) (string, error) { return "original", nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(Entry{Name: "load_skill", Identity: "skill:load_skill", Version: "1", Risk: RiskLow, Tool: original}); err != nil {
		t.Fatal(err)
	}
	entry, _ := registry.Get("load_skill")
	ceilings := map[string]ToolCeiling{"load_skill": {Identity: entry.Identity, Version: entry.Version, Revision: entry.Revision, Risk: entry.Risk}}
	added, err := utils.InferTool("plugin_new", "added later", func(context.Context, struct{}) (string, error) { return "new", nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(Entry{Name: "plugin_new", Identity: "plugin:plugin_new", Version: "1", Risk: RiskLow, Tool: added}); err != nil {
		t.Fatal(err)
	}
	names, err := registry.WhitelistForCeilingsIntersection([]string{"*"}, ceilings)
	if err != nil || len(names) != 1 || names[0] != "load_skill" {
		t.Fatalf("new tool entered authorized intersection: %v, %v", names, err)
	}
	changed, err := utils.InferTool("load_skill", "changed", func(context.Context, struct{}) (string, error) { return "changed", nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(Entry{Name: "load_skill", Identity: "skill:load_skill", Version: "2", Risk: RiskLow, Tool: changed}); err != nil {
		t.Fatal(err)
	}
	names, err = registry.WhitelistForCeilingsIntersection([]string{"*"}, ceilings)
	if err != nil || len(names) != 0 {
		t.Fatalf("changed tool retained authorization: %v, %v", names, err)
	}
}

func TestFullAccessRevocationCancelsPostHook(t *testing.T) {
	implementation, err := utils.InferTool("save_memory", "post-hook revocation fixture", func(context.Context, struct{}) (string, error) { return "saved", nil })
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry()
	if err := registry.Register(Entry{Name: "save_memory", Risk: RiskHigh, Tool: implementation, Effect: EffectNone}); err != nil {
		t.Fatal(err)
	}
	entry, _ := registry.Get("save_memory")
	expires := time.Now().Add(time.Minute)
	grant, err := NewFullAccessGrant(FullAccessGrantSpec{ID: "grant", RunID: "run", ConversationID: "conversation",
		Workspace: t.TempDir(), ExpiresAt: &expires,
		Tools: map[string]ToolCeiling{"save_memory": {Identity: entry.Identity, Version: entry.Version, Revision: entry.Revision, Risk: entry.Risk}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer grant.Revoke()
	started := make(chan struct{}, 1)
	guarded, err := registry.WrapWhitelist([]string{"save_memory"}, nil, func(ctx context.Context, _ string, _ json.RawMessage, _ string, _ error) error {
		started <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	rc := &RunContext{FullAccess: grant, RunID: "run", ConversationID: "conversation", Workspace: grant.spec.Workspace,
		WorkspaceBound: true, WorkspaceMode: "bound", Approval: NewApprovalManager(eventbus.New(8)),
		ValidateWorkspace: func(context.Context) error { return nil }}
	ctx, cancel := context.WithTimeout(WithRunContext(context.Background(), rc), 3*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := guarded[0].(*GuardedTool).InvokableRun(ctx, `{}`)
		result <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("post hook did not start")
	}
	grant.Revoke()
	select {
	case <-result:
	case <-ctx.Done():
		t.Fatal("revocation did not cancel post hook")
	}
}
