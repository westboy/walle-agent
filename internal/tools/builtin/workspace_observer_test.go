package builtin

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"walle-agent/internal/plan"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
)

func TestPlanningToolsRecordActualWorkspaceReads(t *testing.T) {
	for _, tc := range []struct {
		name      string
		create    func(string) (tool.InvokableTool, error)
		args      string
		directory bool
	}{
		{name: "file_read", create: NewFileRead, args: `{"path":"src/dependency.txt"}`},
		{name: "grep", create: NewGrep, args: `{"path":"src","pattern":"beta"}`},
		{name: "dir_list", create: NewDirList, args: `{"path":"src","depth":1}`, directory: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "src")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			dependency := filepath.Join(dir, "dependency.txt")
			if err := os.WriteFile(dependency, []byte("alfa"), 0o644); err != nil {
				t.Fatal(err)
			}
			before := time.Now().Add(-time.Hour).Truncate(time.Second)
			if err := os.Chtimes(dependency, before, before); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(dir, before, before); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			tracker, err := plan.NewGenerationBaseline(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			invokable, err := tc.create(root)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := invokable.InvokableRun(tools.WithWorkspaceObserver(ctx, tracker), tc.args); err != nil {
				t.Fatal(err)
			}
			if tc.directory {
				if err := os.Rename(dependency, filepath.Join(dir, "renamed.txt")); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(dir, before, before); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.WriteFile(dependency, []byte("beta"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(dependency, before, before); err != nil {
					t.Fatal(err)
				}
			}
			structured := &plan.StructuredPlan{
				Goal: "test", WritePaths: []string{"target.txt"},
				Steps:       []plan.Step{{Title: "step"}},
				Validations: []plan.ValidationItem{{ID: "v1", Name: "test", Action: "test", Expected: "pass"}},
			}
			if _, err := tracker.Capture(ctx, structured); err == nil {
				t.Fatal("published a changed dependency used by the planning tool")
			}
		})
	}
}
