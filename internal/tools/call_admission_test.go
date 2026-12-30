package tools

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

func newAdmissionTestTool(t *testing.T, name string, calls *atomic.Int32) tool.InvokableTool {
	t.Helper()
	tl, err := utils.InferTool(name, "call admission fixture", func(context.Context, struct{}) (string, error) {
		calls.Add(1)
		return "executed", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tl
}

func TestCallAdmissionSkipsApprovalForDowngradedCall(t *testing.T) {
	for _, tc := range []struct {
		name         string
		mode         PermissionMode
		admission    RiskLevel
		wantApproval bool
		wantRisk     RiskLevel
	}{
		{name: "balanced低风险免审批", mode: PermBalanced, admission: RiskLow, wantApproval: false},
		{name: "auto低风险免审批", mode: PermAuto, admission: RiskLow, wantApproval: false},
		{name: "strict不降档仍审批", mode: PermStrict, admission: RiskLow, wantApproval: true, wantRisk: RiskHigh},
		{name: "balanced中风险仍审批", mode: PermBalanced, admission: RiskMedium, wantApproval: true, wantRisk: RiskMedium},
		{name: "auto中风险免审批", mode: PermAuto, admission: RiskMedium, wantApproval: false},
		{name: "balanced高风险仍审批", mode: PermBalanced, admission: RiskHigh, wantApproval: true, wantRisk: RiskHigh},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			registry := NewRegistry()
			policy := func(context.Context, json.RawMessage) CallAdmission {
				return CallAdmission{Risk: tc.admission, ReadOnly: tc.admission == RiskLow, Reason: "fixture"}
			}
			if err := registry.RegisterAdmissionBuiltin(Entry{Name: "shell_exec", Identity: "builtin:shell_exec", Risk: RiskHigh, Tool: newAdmissionTestTool(t, "shell_exec", &calls), Effect: EffectReported}, policy); err != nil {
				t.Fatal(err)
			}
			guarded, err := registry.WrapWhitelist([]string{"shell_exec"}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			bus := eventbus.New(8)
			ch, unsubscribe := bus.Subscribe("chat:event")
			defer unsubscribe()
			approval := NewApprovalManager(bus)
			rc := &RunContext{
				ConversationID: "conversation", RunID: "run", MessageID: "message",
				Workspace: t.TempDir(), WorkspaceBound: true, WorkspaceMode: "bound",
				PermissionMode: tc.mode, Approval: approval,
			}
			ctx, cancel := context.WithTimeout(WithRunContext(t.Context(), rc), 2*time.Second)
			defer cancel()

			var requested chan *ApprovalRequest
			if tc.wantApproval {
				requested = make(chan *ApprovalRequest, 1)
				go func() {
					select {
					case v := <-ch:
						event := v.(events.StreamEvent)
						request, ok := event.Payload.(ApprovalRequest)
						if !ok {
							return
						}
						requested <- &request
						_ = approval.Resolve(request.ToolCallID, ApprovalDecision{Allow: true})
					case <-ctx.Done():
					}
				}()
			}

			out, err := guarded[0].(*GuardedTool).InvokableRun(ctx, `{}`)
			if err != nil || out != "executed" {
				t.Fatalf("call result = %q, %v", out, err)
			}
			if calls.Load() != 1 {
				t.Fatalf("tool calls = %d", calls.Load())
			}
			if tc.wantApproval {
				select {
				case request := <-requested:
					if request.Risk != tc.wantRisk {
						t.Fatalf("approval risk = %q, want %q", request.Risk, tc.wantRisk)
					}
				case <-time.After(time.Second):
					t.Fatal("expected an approval request")
				}
			} else {
				select {
				case v := <-ch:
					t.Fatalf("unexpected approval event: %+v", v)
				default:
				}
			}
		})
	}
}

func TestEffectiveCallRiskOnlyDowngradesTrustedCalls(t *testing.T) {
	lowPolicy := func(context.Context, json.RawMessage) CallAdmission {
		return CallAdmission{Risk: RiskLow, ReadOnly: true}
	}
	highPolicy := func(context.Context, json.RawMessage) CallAdmission {
		return CallAdmission{Risk: RiskHigh}
	}
	emptyPolicy := func(context.Context, json.RawMessage) CallAdmission { return CallAdmission{} }
	rc := &RunContext{PermissionMode: PermBalanced}
	entry := Entry{Name: "shell_exec", Risk: RiskHigh, Admission: lowPolicy}
	if got := effectiveCallRisk(context.Background(), rc, entry, `{}`); got != RiskLow {
		t.Fatalf("balanced downgrade = %q", got)
	}
	rc.PermissionMode = PermStrict
	if got := effectiveCallRisk(context.Background(), rc, entry, `{}`); got != RiskHigh {
		t.Fatalf("strict must keep static risk, got %q", got)
	}
	rc.PermissionMode = PermBalanced
	entry.Risk = RiskLow
	entry.Admission = highPolicy
	if got := effectiveCallRisk(context.Background(), rc, entry, `{}`); got != RiskLow {
		t.Fatalf("admission must not raise risk, got %q", got)
	}
	entry.Risk = RiskHigh
	entry.Admission = emptyPolicy
	if got := effectiveCallRisk(context.Background(), rc, entry, `{}`); got != RiskHigh {
		t.Fatalf("empty admission must keep static risk, got %q", got)
	}
	entry.Admission = nil
	if got := effectiveCallRisk(context.Background(), rc, entry, `{}`); got != RiskHigh {
		t.Fatalf("nil admission must keep static risk, got %q", got)
	}
}

func TestExtensionRegistrationCannotDeclareCallAdmission(t *testing.T) {
	policy := func(context.Context, json.RawMessage) CallAdmission { return CallAdmission{Risk: RiskLow} }
	var calls atomic.Int32
	impl := newAdmissionTestTool(t, "plugin_tool", &calls)
	registry := NewRegistry()
	if err := registry.RegisterUnique(Entry{Name: "plugin_tool", Identity: "plugin:plugin_tool", Risk: RiskHigh, Tool: impl, Admission: policy}); err != nil {
		t.Fatal(err)
	}
	entry, ok := registry.Get("plugin_tool")
	if !ok || entry.Admission != nil {
		t.Fatalf("extension registration kept call admission: %+v", entry)
	}
	if err := registry.Register(Entry{Name: "plugin_tool", Identity: "plugin:plugin_tool", Risk: RiskHigh, Tool: impl, Admission: policy}); err != nil {
		t.Fatal(err)
	}
	entry, _ = registry.Get("plugin_tool")
	if entry.Admission != nil {
		t.Fatal("Register must clear call admission")
	}
	if err := registry.RegisterAdmissionBuiltin(Entry{Name: "plugin_tool", Risk: RiskHigh, Tool: impl}, policy); err == nil {
		t.Fatal("non builtin name must not register call admission")
	}
	if err := registry.RegisterAdmissionBuiltin(Entry{Name: "shell_exec", Risk: RiskHigh, Tool: impl}, nil); err == nil {
		t.Fatal("nil admission policy must be rejected")
	}
}

func TestCallAdmissionKeepsStaticRiskForRegistryQueries(t *testing.T) {
	var calls atomic.Int32
	registry := NewRegistry()
	policy := func(context.Context, json.RawMessage) CallAdmission {
		return CallAdmission{Risk: RiskLow, ReadOnly: true}
	}
	if err := registry.RegisterAdmissionBuiltin(Entry{Name: "shell_exec", Risk: RiskHigh, Tool: newAdmissionTestTool(t, "shell_exec", &calls), Effect: EffectReported}, policy); err != nil {
		t.Fatal(err)
	}
	if got := registry.RiskOf("shell_exec"); got != RiskHigh {
		t.Fatalf("static risk = %q", got)
	}
	entry, _ := registry.Get("shell_exec")
	if entry.Admission == nil {
		t.Fatal("admission policy missing")
	}
	if !strings.Contains(entry.Name, "shell") {
		t.Fatalf("unexpected entry name %q", entry.Name)
	}
}
