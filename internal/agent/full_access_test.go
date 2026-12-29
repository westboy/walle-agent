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

func TestFullAccessIncludesPresetToolsAndSeparatesHostCeilings(t *testing.T) {
	host, err := utils.InferTool("file_read", "host", func(context.Context, struct{}) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	task, err := utils.InferTool("TaskCreate", "task", func(context.Context, struct{}) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	skill, err := utils.InferTool("load_skill", "skill", func(context.Context, struct{}) (string, error) { return "", nil })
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
	if err := registry.Register(tools.Entry{Name: "load_skill", Risk: tools.RiskLow, Tool: skill, Effect: tools.EffectNone}); err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(EngineDeps{ToolReg: registry})
	names, ceilings, hostNames, hostCeilings, _, err := engine.fullAccessSnapshot(&Preset{ID: "test", Tools: []string{"*"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 3 || ceilings["TaskCreate"].Identity == "" || ceilings["load_skill"].Identity == "" {
		t.Fatalf("full-access tools = %v, %+v", names, ceilings)
	}
	if len(hostNames) != 1 || hostNames[0] != "file_read" || len(hostCeilings) != 1 {
		t.Fatalf("host tools = %v, %+v", hostNames, hostCeilings)
	}
	if _, ok := hostCeilings["TaskCreate"]; ok {
		t.Fatal("task tool entered host ceilings")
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

func TestFullAccessPresetMatrixKeepsCapabilitySet(t *testing.T) {
	registry := tools.NewRegistry()
	host, err := utils.InferTool("file_read", "host", func(context.Context, struct{}) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterFullAccessBuiltin(tools.Entry{Name: "file_read", Risk: tools.RiskLow, Tool: host}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"load_skill", "document_render", "run_program", "task", "plugin_fixture", "mcp__fixture__tool", "project_map", "create_tool", "test_tool", "register_tool", "TaskCreate", "TaskList", "TaskGet", "TaskUpdate", "TaskComplete"} {
		implementation, err := utils.InferTool(name, name, func(context.Context, struct{}) (string, error) { return "", nil })
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.Register(tools.Entry{Name: name, Risk: tools.RiskMedium, Tool: implementation}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"file_write", "shell_exec", "dir_list", "grep", "web_fetch"} {
		implementation, err := utils.InferTool(name, name, func(context.Context, struct{}) (string, error) { return "", nil })
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.RegisterFullAccessBuiltin(tools.Entry{Name: name, Risk: tools.RiskHigh, Tool: implementation}); err != nil {
			t.Fatal(err)
		}
	}
	engine := NewEngine(EngineDeps{ToolReg: registry})
	standard := &Preset{ID: "standard", Tools: []string{"*"}}
	names, _, hostNames, _, _, err := engine.fullAccessSnapshot(standard)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != len(registry.Names()) {
		t.Fatalf("standard full-access tools = %v, registry = %v", names, registry.Names())
	}
	if strings.Join(hostNames, ",") != "dir_list,file_read,file_write,grep,shell_exec,web_fetch" {
		t.Fatalf("host subset = %v", hostNames)
	}
	creator, _ := FindBuiltinPreset("creator")
	creatorNames, _, _, _, _, err := engine.fullAccessSnapshot(creator)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"create_tool", "test_tool", "register_tool"} {
		if !containsString(creatorNames, name) {
			t.Fatalf("creator lost %s: %v", name, creatorNames)
		}
	}
	for _, name := range []string{"file_write", "shell_exec", "document_render", "run_program"} {
		if containsString(creatorNames, name) {
			t.Fatalf("full access added %s to creator: %v", name, creatorNames)
		}
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
