package tools

import (
	"context"
	"encoding/json"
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

func TestNeedsApproval(t *testing.T) {
	cases := []struct {
		mode PermissionMode
		risk RiskLevel
		want bool
	}{
		{PermAuto, RiskHigh, false},
		{PermBalanced, RiskLow, false},
		{PermBalanced, RiskMedium, true},
		{PermBalanced, RiskHigh, true},
		{PermStrict, RiskLow, false},
		{PermStrict, RiskMedium, true},
	}
	for _, c := range cases {
		if got := NeedsApproval(c.mode, c.risk); got != c.want {
			t.Fatalf("NeedsApproval(%s,%s)=%v want %v", c.mode, c.risk, got, c.want)
		}
	}
}
