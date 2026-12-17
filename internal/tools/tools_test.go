package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

type echoInput struct {
	Text string `json:"text" jsonschema_description:"要回显的文本"`
}

func newEchoTool(t *testing.T) *fakeEcho {
	t.Helper()
	echo, err := utils.InferTool("echo", "回显工具", func(ctx context.Context, in echoInput) (string, error) {
		return in.Text, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return &fakeEcho{InvokableTool: echo}
}

// fakeEcho 包装 InvokableTool 以便在 Entry 中复用同一实例。
type fakeEcho struct {
	tool.InvokableTool
}

func TestRegistryResolve(t *testing.T) {
	r := NewRegistry()
	echo := newEchoTool(t)

	if err := r.Register(Entry{Name: "echo", Risk: RiskLow, Tool: echo}); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(Entry{Name: "danger", Risk: RiskHigh, Tool: echo}); err != nil {
		t.Fatal(err)
	}

	all, err := r.Resolve([]string{"*"})
	if err != nil || len(all) != 2 {
		t.Fatalf("resolve *: %v len=%d", err, len(all))
	}
	one, err := r.Resolve([]string{"echo"})
	if err != nil || len(one) != 1 {
		t.Fatalf("resolve echo: %v len=%d", err, len(one))
	}
	some, err := r.Resolve([]string{"e*"})
	if err != nil || len(some) != 1 {
		t.Fatalf("resolve e*: %v len=%d", err, len(some))
	}
	if _, err := r.Resolve([]string{"missing"}); err == nil {
		t.Fatal("expected error for unregistered tool")
	}
	if r.RiskOf("unknown") != RiskHigh {
		t.Fatal("unknown tool should default to high risk")
	}
	if r.RiskOf("echo") != RiskLow {
		t.Fatal("echo should be low risk")
	}
}

func TestResolvePath(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "ws")

	got, err := ResolvePath(ws, "a/b.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(got) {
		t.Fatal("expected absolute path")
	}

	if _, err := ResolvePath(ws, filepath.Join(t.TempDir(), "evil.txt")); err == nil {
		t.Fatal("expected outside-workspace rejection")
	}

	ws2 := ws + "2"
	if _, err := ResolvePath(ws, filepath.Join(ws2, "x")); err == nil {
		t.Fatal("expected sibling-prefix rejection")
	}

	if _, err := ResolvePath(ws, ws); err != nil {
		t.Fatalf("workspace itself should be allowed: %v", err)
	}
}

func TestApprovalFlow(t *testing.T) {
	bus := eventbus.New(64)
	m := NewApprovalManager(bus)

	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()

	type result struct {
		d   ApprovalDecision
		err error
	}
	resCh := make(chan result, 1)
	go func() {
		d, err := m.Request(context.Background(), "conv1", "run1", "msg1", "shell_exec", json.RawMessage(`{"cmd":"ls"}`), RiskHigh)
		resCh <- result{d, err}
	}()

	// 1. 收到 interrupt 事件并取出 toolCallId
	var toolCallID string
	select {
	case v := <-ch:
		ev := v.(events.StreamEvent)
		if ev.Type != events.EventInterrupt {
			t.Fatalf("expected interrupt event, got %s", ev.Type)
		}
		req := ev.Payload.(ApprovalRequest)
		toolCallID = req.ToolCallID
		if req.RememberScope != "conversation" {
			t.Fatalf("ordinary approval scope = %q", req.RememberScope)
		}
		if req.ToolName != "shell_exec" || req.Risk != RiskHigh {
			t.Fatalf("unexpected approval request: %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no interrupt event")
	}

	// 2. 未知 ID 报错
	if err := m.Resolve("bogus", ApprovalDecision{Allow: true}); err == nil {
		t.Fatal("expected error for unknown approval id")
	}

	// 3. 允许 + 记住
	if err := m.Resolve(toolCallID, ApprovalDecision{Allow: true, Remember: true}); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-resCh:
		if r.err != nil || !r.d.Allow || !r.d.Remember {
			t.Fatalf("unexpected decision: %+v %v", r.d, r.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("approval did not resolve")
	}

	// 4. Remember 后同会话同工具直接放行且不发事件
	done := make(chan ApprovalDecision, 1)
	go func() {
		d, _ := m.Request(context.Background(), "conv1", "run1", "msg1", "shell_exec", nil, RiskHigh)
		done <- d
	}()
	select {
	case d := <-done:
		if !d.Allow {
			t.Fatal("remembered tool should auto-allow")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("remembered approval did not auto-resolve")
	}
	select {
	case <-ch:
		t.Fatal("remembered approval should not emit event")
	default:
	}
}

func TestApprovalCtxCancel(t *testing.T) {
	bus := eventbus.New(8)
	m := NewApprovalManager(bus)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan ApprovalDecision, 1)
	go func() {
		d, err := m.Request(ctx, "c", "r", "m", "shell_exec", nil, RiskHigh)
		if err == nil {
			t.Error("expected ctx error")
		}
		done <- d
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case d := <-done:
		if d.Allow {
			t.Fatal("cancelled approval must deny")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not unblock approval")
	}
}

func TestNonInteractiveApprovalDeniesWithoutPrompt(t *testing.T) {
	bus := eventbus.New(8)
	approval := NewApprovalManager(bus)
	eventsCh, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	decision, err := approval.Request(WithoutApprovalPrompts(ctx), "conversation", "run", "message", "shell_exec", nil, RiskHigh)
	if decision.Allow || !errors.Is(err, errInteractiveApprovalUnavailable) {
		t.Fatalf("non-interactive approval = %+v, %v", decision, err)
	}
	select {
	case event := <-eventsCh:
		t.Fatalf("non-interactive approval published an event: %+v", event)
	default:
	}
}

func TestNeedsApproval(t *testing.T) {
	cases := []struct {
		mode PermissionMode
		risk RiskLevel
		want bool
	}{
		{PermAuto, RiskLow, false},
		{PermAuto, RiskMedium, false},
		{PermAuto, RiskHigh, true},
		{PermBalanced, RiskLow, false},
		{PermBalanced, RiskMedium, true},
		{PermBalanced, RiskHigh, true},
		{PermStrict, RiskLow, false},
		{PermStrict, RiskMedium, true},
		{PermStrict, RiskHigh, true},
	}
	for _, c := range cases {
		if got := NeedsApproval(c.mode, c.risk); got != c.want {
			t.Fatalf("NeedsApproval(%s,%s)=%v want %v", c.mode, c.risk, got, c.want)
		}
	}
}

func TestWorkspaceFromModes(t *testing.T) {
	workspace := t.TempDir()
	if got, ok := WorkspaceFrom(context.Background(), workspace); !ok || got != workspace {
		t.Fatalf("without run context = %q, %v", got, ok)
	}

	cases := []struct {
		name string
		rc   RunContext
		want bool
	}{
		{name: "未绑定优先于残留路径", rc: RunContext{WorkspaceMode: "unbound", WorkspaceBound: true, Workspace: workspace}, want: false},
		{name: "已绑定模式", rc: RunContext{WorkspaceMode: "bound", Workspace: workspace}, want: true},
		{name: "旧兼容模式", rc: RunContext{WorkspaceMode: "legacy", Workspace: workspace}, want: true},
		{name: "旧调用方空模式", rc: RunContext{Workspace: workspace}, want: true},
		{name: "空根", rc: RunContext{WorkspaceMode: "bound", WorkspaceBound: true}, want: false},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ctx := WithRunContext(context.Background(), &tt.rc)
			got, ok := WorkspaceFrom(ctx, workspace)
			if ok != tt.want || (ok && got != workspace) {
				t.Fatalf("WorkspaceFrom = %q, %v; want %v", got, ok, tt.want)
			}
		})
	}

	ctx := WithRunContext(context.Background(), &RunContext{WorkspaceMode: "unbound", WorkspaceBound: true, Workspace: workspace})
	if _, _, err := OpenWorkspacePath(ctx, workspace, "a.txt"); err == nil {
		t.Fatal("unbound run must not open the fallback workspace")
	}
}

func TestWhitelistForRegisteredWorkspace(t *testing.T) {
	registry := NewRegistry()
	echo := newEchoTool(t)
	for _, name := range []string{"web_fetch", "file_read", "shell_exec"} {
		if err := registry.Register(Entry{Name: name, Tool: echo}); err != nil {
			t.Fatal(err)
		}
	}
	if got := registry.WhitelistForRegisteredWorkspace([]string{"*"}, false); len(got) != 1 || got[0] != "web_fetch" {
		t.Fatalf("unbound tools = %v, want [web_fetch]", got)
	}
	if got := registry.WhitelistForRegisteredWorkspace([]string{"*"}, true); len(got) != 1 || got[0] != "*" {
		t.Fatalf("bound tools = %v, want [*]", got)
	}

	partial := NewRegistry()
	if err := partial.Register(Entry{Name: "file_read", Tool: echo}); err != nil {
		t.Fatal(err)
	}
	if got := partial.WhitelistForRegisteredWorkspace([]string{"*"}, false); len(got) != 0 {
		t.Fatalf("unregistered safe tools must be omitted, got %v", got)
	}
}

func TestOpenWorkspacePathBoundRoot(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := WithRunContext(context.Background(), &RunContext{WorkspaceMode: "bound", Workspace: workspace})
	root, rel, err := OpenWorkspacePath(ctx, t.TempDir(), "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	data, err := root.ReadFile(rel)
	if err != nil || string(data) != "a" {
		t.Fatalf("ReadFile = %q, %v", data, err)
	}
}

func TestPluginEntryBatchesAreAtomic(t *testing.T) {
	registry := NewRegistry()
	echo := newEchoTool(t)
	builtin := Entry{Name: "file_read", Identity: "builtin:file_read", Tool: echo, Risk: RiskLow}
	if err := registry.Register(builtin); err != nil {
		t.Fatal(err)
	}
	original := Entry{Name: "alpha", Identity: "plugin:alpha", Version: "1", Tool: echo, Risk: RiskHigh}
	if err := registry.RegisterUnique(original); err != nil {
		t.Fatal(err)
	}
	originalSnapshot, _ := registry.Get("alpha")

	err := registry.ReplacePluginEntries([]Entry{
		{Name: "alpha", Identity: "plugin:alpha", Version: "2", Tool: echo, Risk: RiskHigh},
		{Name: "file_read", Identity: "plugin:file_read", Tool: echo, Risk: RiskHigh},
	})
	if err == nil {
		t.Fatal("conflicting replacement must fail")
	}
	current, _ := registry.Get("alpha")
	if current.Revision != originalSnapshot.Revision || current.Version != "1" {
		t.Fatalf("failed replacement changed existing plugin: %+v", current)
	}

	unchanged := originalSnapshot
	changed := originalSnapshot
	changed.Version = "2"
	beta := Entry{Name: "beta", Identity: "plugin:beta", Version: "1", Tool: echo, Risk: RiskHigh}
	if err := registry.ReplacePluginEntries([]Entry{unchanged, changed, beta}); err == nil {
		t.Fatal("duplicate names in one batch must fail")
	}
	if err := registry.ReplacePluginEntries([]Entry{unchanged, changed, beta}); err == nil {
		t.Fatal("duplicate names must not be partially applied")
	}

	if err := registry.ReplacePluginEntries([]Entry{unchanged, beta}); err != nil {
		t.Fatalf("valid replacement: %v", err)
	}
	current, _ = registry.Get("alpha")
	if current.Revision != originalSnapshot.Revision {
		t.Fatalf("unchanged plugin revision changed: %d -> %d", originalSnapshot.Revision, current.Revision)
	}
	registry.RemoveEntry(changed)
	if _, ok := registry.Get("alpha"); !ok {
		t.Fatal("mismatched snapshot removed the current plugin")
	}
	registry.RemoveEntry(originalSnapshot)
	if _, ok := registry.Get("alpha"); ok {
		t.Fatal("matching snapshot did not remove plugin")
	}

	if err := registry.RegisterUniqueBatch([]Entry{originalSnapshot, beta}); err == nil {
		t.Fatal("unique batch must reject an existing name without partial registration")
	}
	if _, ok := registry.Get("alpha"); ok {
		t.Fatal("failed unique batch partially registered alpha")
	}
	gamma := Entry{Name: "gamma", Identity: "plugin:gamma", Version: "1", Tool: echo, Risk: RiskHigh}
	if err := registry.RegisterUniqueBatch([]Entry{originalSnapshot, gamma}); err != nil {
		t.Fatalf("valid unique batch: %v", err)
	}
}

func TestApprovalRememberScopeRun(t *testing.T) {
	bus := eventbus.New(8)
	manager := NewApprovalManager(bus)
	ctx := WithRunContext(context.Background(), &RunContext{RequireFreshApproval: true, RunID: "run1", ConversationID: "conv1"})
	decision := make(chan ApprovalDecision, 1)
	go func() {
		value, _ := manager.RequestWithSource(ctx, ApprovalSource{ConversationID: "conv1", RunID: "run1", ToolIdentity: "shell_exec"}, "shell_exec", nil, RiskHigh)
		decision <- value
	}()
	changes, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	value := <-changes
	request := value.(events.StreamEvent).Payload.(ApprovalRequest)
	if request.RememberScope != "run" {
		t.Fatalf("continuation approval scope = %q", request.RememberScope)
	}
	if err := manager.Resolve(request.ToolCallID, ApprovalDecision{Allow: true}); err != nil {
		t.Fatal(err)
	}
	<-decision
}
