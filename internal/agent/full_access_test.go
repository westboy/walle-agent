package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/tool/utils"
	"walle-agent/internal/hostprobe"
	"walle-agent/internal/skills"
	"walle-agent/internal/tools"
	workspacepkg "walle-agent/internal/workspace"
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
	first := engine.fullAccessInstructionDigest(context.Background(), preset, workspace, nil)
	if err := os.WriteFile(filepath.Join(workspace, "AGENTS.md"), []byte("second"), 0o644); err != nil {
		t.Fatal(err)
	}
	second := engine.fullAccessInstructionDigest(context.Background(), preset, workspace, nil)
	if first == second {
		t.Fatal("AGENTS.md change did not invalidate the trusted instruction digest")
	}
}

func TestFullAccessInstructionDigestFiltersSkillsByScopeToolNames(t *testing.T) {
	skillRegistry, err := skills.New("", "")
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(EngineDeps{Skills: skillRegistry})
	preset := DefaultPreset()
	workspace := t.TempDir()
	hostTools := []string{"file_read", "file_write", "shell_exec", "load_skill"}
	withDocumentRender := append(append([]string(nil), hostTools...), documentRenderToolName)

	hostInstruction := engine.buildWorkspaceInstructionForTools(context.Background(), preset, workspace, hostTools)
	if strings.Contains(hostInstruction, "document-authoring") {
		t.Fatalf("full-access instruction exposed document-authoring: %q", hostInstruction)
	}
	documentInstruction := engine.buildWorkspaceInstructionForTools(context.Background(), preset, workspace, withDocumentRender)
	if !strings.Contains(documentInstruction, "document-authoring") {
		t.Fatal("document_render scope did not expose document-authoring")
	}
	hostDigest := engine.fullAccessInstructionDigest(context.Background(), preset, workspace, hostTools)
	documentDigest := engine.fullAccessInstructionDigest(context.Background(), preset, workspace, withDocumentRender)
	if hostDigest == documentDigest {
		t.Fatal("full-access digest did not bind the filtered skill index to scope.ToolNames")
	}
}

func TestFullAccessInstructionDigestIgnoresHostCapabilityRefresh(t *testing.T) {
	available := true
	engine := NewEngine(EngineDeps{HostCapabilities: func() hostprobe.Snapshot {
		status := hostprobe.StatusUnavailable
		if available {
			status = hostprobe.StatusAvailable
		}
		return hostprobe.Snapshot{Entries: []hostprobe.Entry{{Name: "git", Status: status}}}
	}})
	preset := &Preset{ID: "test", SystemPrompt: "base"}
	workspace := t.TempDir()
	first := engine.fullAccessInstructionDigest(context.Background(), preset, workspace, nil)
	available = false
	second := engine.fullAccessInstructionDigest(context.Background(), preset, workspace, nil)
	if first != second {
		t.Fatal("host capability refresh changed the full-access instruction digest")
	}
}

func TestFullAccessInstructionDigestSkipsObservationalProjectContext(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "go.mod"), []byte("module example.com/bench\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	probed := false
	engine := NewEngine(EngineDeps{ProjectMapStatus: func(context.Context, string) (workspacepkg.ProjectMapStatus, bool) {
		probed = true
		return workspacepkg.ProjectMapStatus{Exists: true}, true
	}})
	preset := &Preset{ID: "test", SystemPrompt: "base"}
	engine.fullAccessInstructionDigest(context.Background(), preset, workspace, nil)
	if probed {
		t.Fatal("full-access authorization digest performed observational project context detection")
	}
}

func TestStableInstructionForDigestIgnoresObservationalContext(t *testing.T) {
	first := stableInstructionForDigest("base\n## 运行环境\n当前日期：2026-12-26\nhost: git✓\n## 项目执行上下文（自动检测）\nfreshness: 2026-12-26T08:00:00+08:00\ngit: main@abc (dirty: 1)\n## 可用技能\n- file_read：读取文件")
	second := stableInstructionForDigest("base\n## 运行环境\n当前日期：2026-12-27\nhost: git!\n## 项目执行上下文（自动检测）\nfreshness: 2026-12-27T09:00:00+08:00\ngit: main@def (dirty: 511)\n## 可用技能\n- file_read：读取文件")
	want := "base\n## 可用技能\n- file_read：读取文件"
	if first != second || first != want {
		t.Fatalf("stable instruction = %q, second = %q", first, second)
	}
}
