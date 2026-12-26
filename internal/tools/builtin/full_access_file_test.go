package builtin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
)

func TestFullAccessAuthorizesExplicitExternalFileOperations(t *testing.T) {
	parent := t.TempDir()
	workspace := filepath.Join(parent, "workspace")
	external := filepath.Join(parent, "external")
	for _, dir := range []string{workspace, external} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	input := filepath.Join(external, "input.txt")
	if err := os.WriteFile(input, []byte("outside-marker"), 0o644); err != nil {
		t.Fatal(err)
	}
	var recorded []string
	var changes []tools.RunFileChange
	record := func(_ context.Context, file *storage.RunFile) error {
		if file.RunID != "run" || file.WorkspacePath != workspace {
			t.Fatalf("unexpected full access evidence: %+v", file)
		}
		if filepath.FromSlash(file.RelativePath) == filepath.Join(external, "new", "output.txt") {
			if file.Diff != "" || file.DiffState != "excluded" {
				t.Fatalf("unexpected external full access evidence: %+v", file)
			}
		} else if (file.DiffState != "added" && file.DiffState != "modified") || file.Diff == "" {
			t.Fatalf("primary full access write lost managed evidence: %+v", file)
		}
		recorded = append(recorded, filepath.FromSlash(file.RelativePath))
		return nil
	}
	registry := tools.NewRegistry()
	var rawRead tool.InvokableTool
	for _, entry := range []struct {
		name   string
		risk   tools.RiskLevel
		effect tools.ToolEffectMode
		make   func(string) (tool.InvokableTool, error)
	}{
		{"file_read", tools.RiskLow, tools.EffectNone, NewFileRead},
		{"file_write", tools.RiskHigh, tools.EffectReported, func(ws string) (tool.InvokableTool, error) { return NewFileWriteWithRecorder(ws, record, nil) }},
		{"dir_list", tools.RiskLow, tools.EffectNone, NewDirList},
		{"grep", tools.RiskLow, tools.EffectNone, NewGrep},
	} {
		nativeTool, err := entry.make(workspace)
		if err != nil {
			t.Fatal(err)
		}
		if entry.name == "file_read" {
			rawRead = nativeTool
		}
		if err := registry.RegisterFullAccessBuiltin(tools.Entry{Name: entry.name, Risk: entry.risk, Effect: entry.effect, Tool: nativeTool}); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := registry.SnapshotFullAccessTools([]string{"*"})
	if err != nil {
		t.Fatal(err)
	}
	ceilings := make(map[string]tools.ToolCeiling, len(entries))
	for _, entry := range entries {
		ceilings[entry.Name] = tools.ToolCeiling{Identity: entry.Identity, Version: entry.Version, Revision: entry.Revision, Risk: entry.Risk}
	}
	guarded, err := registry.WrapWhitelist([]string{"*"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	byName := make(map[string]*tools.GuardedTool, len(guarded))
	for _, wrapped := range guarded {
		guard := wrapped.(*tools.GuardedTool)
		byName[guard.Name] = guard
	}
	expires := time.Now().Add(time.Minute)
	grant, err := tools.NewFullAccessGrant(tools.FullAccessGrantSpec{
		ID: "grant", ConversationID: "conversation", RunID: "run", Workspace: workspace,
		Tools: ceilings, ExpiresAt: &expires,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(grant.Revoke)
	rc := &tools.RunContext{
		ConversationID: "conversation", RunID: "run", Workspace: workspace, WorkspaceBound: true,
		WorkspaceMode: "bound", Approval: tools.NewApprovalManager(eventbus.New(8)),
		ValidateWorkspace:    func(context.Context) error { return nil },
		NotifyRunFileChanged: func(change tools.RunFileChange) { changes = append(changes, change) },
	}
	args := func(values map[string]string) string {
		t.Helper()
		data, err := json.Marshal(values)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	readArgs := args(map[string]string{"path": input})
	if out, err := byName["file_read"].InvokableRun(tools.WithRunContext(context.Background(), rc), readArgs); err != nil || !strings.Contains(out, "已拒绝") || strings.Contains(out, "outside-marker") {
		t.Fatalf("ordinary read reached project-external data: %q, %v", out, err)
	}
	rc.FullAccess = grant
	ctx := tools.WithRunContext(context.Background(), rc)
	if out, err := rawRead.InvokableRun(ctx, readArgs); err == nil || out != "" {
		t.Fatalf("unguarded read reached project-external data: %q, %v", out, err)
	}
	observed := make(map[string]string)
	rc.ObserveTaskFileRead = func(path string, data []byte) { observed[path] = string(data) }
	for _, tc := range []struct {
		name string
		args map[string]string
		want string
	}{
		{"file_read", map[string]string{"path": input}, "outside-marker"},
		{"dir_list", map[string]string{"path": external}, "input.txt"},
		{"grep", map[string]string{"path": external, "pattern": "outside-marker"}, "outside-marker"},
		{"file_write", map[string]string{"path": filepath.Join(external, "new", "output.txt"), "content": "approved"}, "已写入"},
		{"file_write", map[string]string{"path": filepath.Join(external, "new", "output.txt"), "oldText": "approved", "content": "approved-edit"}, "已替换"},
		{"file_write", map[string]string{"path": "inside.txt", "content": "inside"}, "已写入"},
		{"file_write", map[string]string{"path": "inside.txt", "oldText": "inside", "content": "inside-edit"}, "已替换"},
	} {
		if out, err := byName[tc.name].InvokableRun(ctx, args(tc.args)); err != nil || !strings.Contains(out, tc.want) {
			t.Fatalf("%s result = %q, %v", tc.name, out, err)
		}
	}
	if len(observed) != 0 {
		t.Fatalf("external full access read entered task evidence: %+v", observed)
	}
	if out, err := byName["file_read"].InvokableRun(ctx, args(map[string]string{"path": "inside.txt"})); err != nil || !strings.Contains(out, "inside") {
		t.Fatalf("primary full access read = %q, %v", out, err)
	}
	if got := observed["inside.txt"]; got != "inside-edit" {
		t.Fatalf("primary read evidence = %q, all %+v", got, observed)
	}
	for path := range observed {
		if path == input {
			t.Fatalf("external read entered task evidence: %+v", observed)
		}
	}
	if out, err := byName["file_read"].InvokableRun(ctx, args(map[string]string{"path": filepath.Join("..", "external", "input.txt")})); err != nil || !strings.Contains(out, "已拒绝") || strings.Contains(out, "outside-marker") {
		t.Fatalf("relative external read should require an explicit absolute path: %q, %v", out, err)
	}
	output := filepath.Join(external, "new", "output.txt")
	if actual, err := os.ReadFile(output); err != nil || string(actual) != "approved-edit" {
		t.Fatalf("external write = %q, %v", actual, err)
	}
	if len(recorded) != 4 || !strings.EqualFold(recorded[0], output) || !strings.EqualFold(recorded[1], output) || recorded[2] != "inside.txt" || recorded[3] != "inside.txt" {
		t.Fatalf("file evidence paths = %q", recorded)
	}
	if len(changes) != 2 || changes[0].Path != "inside.txt" || changes[1].Path != "inside.txt" {
		t.Fatalf("full access display events must exclude host paths: %+v", changes)
	}
	inside := filepath.Join(workspace, "inside.txt")
	if err := os.WriteFile(inside, []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := byName["file_write"].InvokableRun(ctx, args(map[string]string{"path": "inside.txt", "content": "overwrite"})); err != nil || !strings.Contains(out, "已拒绝") || !strings.Contains(out, "已变化") {
		t.Fatalf("full access primary conflict = %q, %v", out, err)
	}
	if got, err := os.ReadFile(inside); err != nil || string(got) != "external" {
		t.Fatalf("full access conflict overwrote external change: %q, %v", got, err)
	}
}
