package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

func newRevocationTool(t *testing.T, name string, calls *atomic.Int32) tool.InvokableTool {
	t.Helper()
	tl, err := utils.InferTool(name, "revocation test tool", func(context.Context, struct{}) (string, error) {
		calls.Add(1)
		return "executed", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tl
}

func TestGuardedToolRejectsRevokedIdentity(t *testing.T) {
	for _, scenario := range []string{"replace", "disable", "remove"} {
		t.Run(scenario, func(t *testing.T) {
			registry := NewRegistry()
			var oldCalls, newCalls, postCalls atomic.Int32
			if err := registry.Register(Entry{Name: "dynamic", Identity: "plugin:dynamic", Version: "1", Risk: RiskLow, Tool: newRevocationTool(t, "dynamic", &oldCalls)}); err != nil {
				t.Fatal(err)
			}
			guarded, err := registry.WrapWhitelist([]string{"dynamic"}, nil, func(context.Context, string, json.RawMessage, string, error) error {
				postCalls.Add(1)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "replace":
				if err := registry.Register(Entry{Name: "dynamic", Identity: "plugin:dynamic", Version: "1", Risk: RiskLow, Tool: newRevocationTool(t, "dynamic", &newCalls)}); err != nil {
					t.Fatal(err)
				}
			case "disable":
				registry.SetEnabled("dynamic", false)
			case "remove":
				registry.Remove("dynamic")
			}

			ctx := WithRunContext(context.Background(), &RunContext{PermissionMode: PermAuto})
			out, err := guarded[0].(*GuardedTool).InvokableRun(ctx, `{}`)
			if err != nil || !strings.Contains(out, "工具调用已拒绝") {
				t.Fatalf("revoked call = %q, %v", out, err)
			}
			if oldCalls.Load() != 0 || newCalls.Load() != 0 || postCalls.Load() != 0 {
				t.Fatalf("revoked call executed: old=%d new=%d post=%d", oldCalls.Load(), newCalls.Load(), postCalls.Load())
			}
		})
	}
}

func TestGuardedToolApprovalWaitRevocation(t *testing.T) {
	bus := eventbus.New(32)
	approval := NewApprovalManager(bus)
	registry := NewRegistry()
	var calls, postCalls atomic.Int32
	if err := registry.Register(Entry{Name: "danger", Identity: "plugin:danger", Version: "1", Risk: RiskHigh, Tool: newRevocationTool(t, "danger", &calls)}); err != nil {
		t.Fatal(err)
	}
	guarded, err := registry.WrapWhitelist([]string{"danger"}, nil, func(context.Context, string, json.RawMessage, string, error) error {
		postCalls.Add(1)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithRunContext(context.Background(), &RunContext{
		ConversationID: "conversation", RunID: "run", MessageID: "message",
		PermissionMode: PermBalanced, Approval: approval,
	})
	eventsCh, unsub := bus.Subscribe("chat:event")
	defer unsub()
	type result struct {
		out string
		err error
	}
	resultCh := make(chan result, 1)
	go func() {
		out, err := guarded[0].(*GuardedTool).InvokableRun(ctx, `{}`)
		resultCh <- result{out: out, err: err}
	}()

	var toolCallID string
	select {
	case value := <-eventsCh:
		event := value.(events.StreamEvent)
		if event.Type != events.EventInterrupt {
			t.Fatalf("event = %s, want interrupt", event.Type)
		}
		toolCallID = event.Payload.(ApprovalRequest).ToolCallID
	case <-time.After(2 * time.Second):
		t.Fatal("no interrupt event")
	}
	if err := registry.Register(Entry{Name: "danger", Identity: "plugin:danger", Version: "2", Risk: RiskHigh, Tool: newRevocationTool(t, "danger", &calls)}); err != nil {
		t.Fatal(err)
	}
	if err := approval.Resolve(toolCallID, ApprovalDecision{Allow: true}); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-resultCh:
		if result.err != nil || !strings.Contains(result.out, "工具调用已拒绝") {
			t.Fatalf("approval after revocation = %q, %v", result.out, result.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("guarded call did not finish")
	}
	if calls.Load() != 0 || postCalls.Load() != 0 {
		t.Fatalf("revoked approval executed: calls=%d post=%d", calls.Load(), postCalls.Load())
	}
}

func TestGuardedToolPostHookRequiresActualExecution(t *testing.T) {
	registry := NewRegistry()
	var calls, postCalls atomic.Int32
	if err := registry.Register(Entry{Name: "blocked", Risk: RiskLow, Tool: newRevocationTool(t, "blocked", &calls)}); err != nil {
		t.Fatal(err)
	}
	guarded, err := registry.WrapWhitelist([]string{"blocked"}, func(context.Context, string, json.RawMessage) error {
		return errors.New("blocked by hook")
	}, func(context.Context, string, json.RawMessage, string, error) error {
		postCalls.Add(1)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithRunContext(context.Background(), &RunContext{PermissionMode: PermAuto})
	out, err := guarded[0].(*GuardedTool).InvokableRun(ctx, `{}`)
	if err != nil || !strings.Contains(out, "被 Hook 拦截") || calls.Load() != 0 || postCalls.Load() != 0 {
		t.Fatalf("blocked call = %q, %v, calls=%d post=%d", out, err, calls.Load(), postCalls.Load())
	}
}

func TestToolCeilingRejectsSameVersionReplacement(t *testing.T) {
	registry := NewRegistry()
	var calls atomic.Int32
	entry := Entry{Name: "versioned", Identity: "plugin:versioned", Version: "1", Risk: RiskLow, Tool: newRevocationTool(t, "versioned", &calls)}
	if err := registry.Register(entry); err != nil {
		t.Fatal(err)
	}
	registered, _ := registry.Get("versioned")
	ceiling := ToolCeiling{Identity: registered.Identity, Version: registered.Version, Revision: registered.Revision, Risk: registered.Risk}
	if !ceiling.Allows(registered) {
		t.Fatal("current registration should satisfy its ceiling")
	}
	if err := registry.Register(entry); err != nil {
		t.Fatal(err)
	}
	replaced, _ := registry.Get("versioned")
	if ceiling.Allows(replaced) {
		t.Fatal("same-name replacement must invalidate inherited ceiling")
	}
}

func TestToolCeilingIncludesPostExecutionReview(t *testing.T) {
	entry := Entry{Identity: "deploy", Version: "1", Revision: 7, Risk: RiskHigh}
	ceiling := ToolCeiling{Identity: "deploy", Version: "1", Revision: 7, Risk: RiskHigh}
	if !ceiling.Allows(entry) {
		t.Fatal("identical review policy must be admitted")
	}
	entry.PostExecutionReview = PostExecutionReviewRequired
	if ceiling.Allows(entry) {
		t.Fatal("post-execution policy change must invalidate the ceiling")
	}
}
