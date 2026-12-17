package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildWorkspaceInstructionIncludesDetectedProjectToolchain(t *testing.T) {
	workspace := t.TempDir()
	frontend := filepath.Join(workspace, "frontend")
	if err := os.MkdirAll(frontend, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"package.json":   `{"name":"web","packageManager":"pnpm@12.11.2","scripts":{"build":"vite build","test":"vitest"}}`,
		"pnpm-lock.yaml": "lockfileVersion: '9.0'\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(frontend, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	engine := &Engine{workspace: workspace}
	instruction := engine.buildInstruction(&Preset{SystemPrompt: "base"})
	for _, want := range []string{"项目执行上下文", "frontend", "pnpm", "package.json.packageManager", "build", "test", "cwd"} {
		if !strings.Contains(instruction, want) {
			t.Fatalf("instruction missing %q:\n%s", want, instruction)
		}
	}
}
