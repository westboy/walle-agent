package tools

import (
	"context"
	"encoding/json"
	"errors"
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
	scope := FullAccessGrantSpec{
		ID: "grant", RunID: "run", ConversationID: "conversation", ProjectID: "project", Workspace: t.TempDir(),
		ExpiresAt: time.Now().Add(time.Minute),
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
	hooked, err := registry.WrapWhitelist([]string{toolName}, func(context.Context, string, json.RawMessage) error {
		t.Fatal("executable Hook was entered")
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	assertRejected(ctx, hooked[0].(*GuardedTool))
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
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("revoked launch returned %v", err)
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
