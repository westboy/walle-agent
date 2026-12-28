package builtin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"walle-agent/internal/tools"
)

func TestNewShellAdmissionClassifiesReadOnlyCommands(t *testing.T) {
	workspace := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workspace, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "README.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	policy := NewShellAdmission()
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
		Workspace: workspace, WorkspaceBound: true, WorkspaceMode: "bound",
	})

	for _, tc := range []struct {
		args     string
		wantRisk tools.RiskLevel
	}{
		{args: `{"command":"ls"}`, wantRisk: tools.RiskLow},
		{args: `{"command":"cat README.md"}`, wantRisk: tools.RiskLow},
		{args: `{"command":"ls docs","cwd":"."}`, wantRisk: tools.RiskLow},
		{args: `{"command":"ls","cwd":"docs"}`, wantRisk: tools.RiskLow},
		{args: `{"command":"rm -rf ."}`, wantRisk: tools.RiskHigh},
		{args: `{"command":"ls && rm -rf ."}`, wantRisk: tools.RiskHigh},
		{args: `{"command":"go test ./..."}`, wantRisk: tools.RiskHigh},
		{args: `{"command":"ls","cwd":".."}`, wantRisk: tools.RiskHigh},
		{args: `{"command":"cat ../outside.txt"}`, wantRisk: tools.RiskHigh},
		{args: `{"command":""}`, wantRisk: tools.RiskHigh},
	} {
		got := policy(ctx, json.RawMessage(tc.args))
		if got.Risk != tc.wantRisk {
			t.Fatalf("admission(%s) risk = %q, want %q (%+v)", tc.args, got.Risk, tc.wantRisk, got)
		}
		if got.Risk == tools.RiskLow && !got.ReadOnly {
			t.Fatalf("admission(%s) low risk must be read-only", tc.args)
		}
	}
}

func TestNewShellAdmissionRequiresBoundWorkspace(t *testing.T) {
	policy := NewShellAdmission()
	args := json.RawMessage(`{"command":"ls"}`)
	if got := policy(context.Background(), args); got.Risk != tools.RiskHigh {
		t.Fatalf("missing run context = %+v", got)
	}
	unbound := tools.WithRunContext(context.Background(), &tools.RunContext{WorkspaceMode: "unbound"})
	if got := policy(unbound, args); got.Risk != tools.RiskHigh {
		t.Fatalf("unbound workspace = %+v", got)
	}
}
