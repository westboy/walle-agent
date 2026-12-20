package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudwego/eino/components/tool/utils"
	"walle-agent/internal/tools"
)

func TestFullAccessTaskToolsAreSeparateFromHostCeilings(t *testing.T) {
	host, err := utils.InferTool("file_read", "host", func(context.Context, struct{}) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	task, err := utils.InferTool("TaskCreate", "task", func(context.Context, struct{}) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	if err := registry.RegisterFullAccessBuiltin(tools.Entry{Name: "file_read", Risk: tools.RiskLow, Tool: host}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "TaskCreate", Risk: tools.RiskLow, Tool: task, Effect: tools.EffectNone}); err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(EngineDeps{ToolReg: registry})
	names, ceilings, err := engine.fullAccessTaskTools(&Preset{ID: "test", Tools: []string{"file_read", "TaskCreate"}})
	if err != nil || len(names) != 1 || names[0] != "TaskCreate" || ceilings["TaskCreate"].Identity == "" {
		t.Fatalf("task tools = %+v, %+v, %v", names, ceilings, err)
	}
	if _, ok := ceilings["file_read"]; ok {
		t.Fatal("host tool entered restricted task ceilings")
	}
}

func TestFullAccessInstructionDigestTracksAgentsFile(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "AGENTS.md"), []byte("first"), 0o644); err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(EngineDeps{})
	preset := &Preset{ID: "test", SystemPrompt: "base"}
	first := engine.fullAccessInstructionDigest(context.Background(), preset, workspace)
	if err := os.WriteFile(filepath.Join(workspace, "AGENTS.md"), []byte("second"), 0o644); err != nil {
		t.Fatal(err)
	}
	second := engine.fullAccessInstructionDigest(context.Background(), preset, workspace)
	if first == second {
		t.Fatal("AGENTS.md change did not invalidate the trusted instruction digest")
	}
}
