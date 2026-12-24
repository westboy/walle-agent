package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/skills"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool/utils"
)

func TestDocumentAuthoringPresetAndSourceSnapshots(t *testing.T) {
	bus, db := newTestEnv(t)
	workspace := t.TempDir()
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{
		Title: "文档工具快照", ModelID: MakeModelRef("p", "m"), PresetID: "standard",
		WorkspaceMode: storage.WorkspaceBound, WorkspacePath: workspace,
	}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}

	registry := tools.NewRegistry()
	uniqueTools := map[string]bool{documentRenderToolName: true, "load_skill": true}
	for _, preset := range BuiltinPresets() {
		for _, name := range preset.Tools {
			if name != "*" {
				uniqueTools[name] = true
			}
		}
	}
	for name := range uniqueTools {
		echo, err := utils.InferTool(name, "snapshot test tool", func(context.Context, struct{}) (string, error) {
			return "ok", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.Register(tools.Entry{Name: name, Tool: echo, Risk: tools.RiskLow, Effect: tools.EffectNone}); err != nil {
			t.Fatal(err)
		}
	}
	skillRegistry, err := skills.New("", "")
	if err != nil {
		t.Fatal(err)
	}
	var captures []*workspaceCaptureModel
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: storage.NewRunRepo(db, testTaskPolicy()),
		Workspace: workspace, ToolReg: registry, Approval: tools.NewApprovalManager(bus), Skills: skillRegistry,
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			capture := &workspaceCaptureModel{}
			captures = append(captures, capture)
			return capture, nil
		},
	})

	for _, tc := range []struct {
		name       string
		presetID   string
		source     string
		planMode   bool
		background bool
		want       bool
	}{
		{name: "standard", presetID: "standard", want: true},
		{name: "ptc", presetID: "ptc", want: true},
		{name: "minimal", presetID: "minimal"},
		{name: "plan", presetID: "plan"},
		{name: "creator", presetID: "creator"},
		{name: "chat", presetID: "chat"},
		{name: "plan mode", presetID: "standard", planMode: true},
		{name: "goal", presetID: "standard", source: storage.RunSourceGoal, want: true},
		{name: "background task", presetID: "standard", background: true},
		{name: "subagent", presetID: "standard", source: storage.RunSourceSubagent},
		{name: "compare", presetID: "standard", source: storage.RunSourceCompare},
		{name: "goal criteria", presetID: "standard", source: storage.RunSourceGoalCriteria},
		{name: "plan generation", presetID: "standard", source: storage.RunSourcePlanGeneration},
	} {
		t.Run(tc.name, func(t *testing.T) {
			preset, ok := FindBuiltinPreset(tc.presetID)
			if !ok {
				t.Fatalf("preset %q not found", tc.presetID)
			}
			originalTools := append([]string(nil), preset.Tools...)
			originalSkills := append([]string(nil), preset.Skills...)
			options := RunOptions{Source: tc.source, PlanMode: tc.planMode}
			before := len(captures)
			var assistant *storage.Message
			var done <-chan RunResult
			var err error
			if tc.background {
				_, assistant, done, err = engine.RunBackgroundWithOptions(context.Background(), conversation.ID, "生成文档", MakeModelRef("p", "m"), tc.presetID, options)
			} else {
				_, assistant, done, err = engine.RunWithPresetAndOptions(context.Background(), conversation.ID, "生成文档", MakeModelRef("p", "m"), preset, options)
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case result := <-done:
				if result.Err != nil {
					t.Fatal(result.Err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("run did not finish")
			}
			if len(captures) != before+1 {
				t.Fatalf("model calls = %d, want 1", len(captures)-before)
			}
			capture := captures[before]
			if got := documentToolSnapshot(capture.toolNames)[documentRenderToolName]; got != tc.want {
				t.Fatalf("document_render = %v, want %v; tools=%v", got, tc.want, capture.toolNames)
			}
			if got := strings.Contains(capture.system, "document-authoring"); got != tc.want {
				t.Fatalf("document-authoring instruction = %v, want %v; system=%q", got, tc.want, capture.system)
			}
			if got := strings.Contains(capture.system, documentFileInstruction); got != tc.want {
				t.Fatalf("document file instruction = %v, want %v", got, tc.want)
			}
			if tc.presetID == "minimal" && !strings.Contains(capture.system, legacyFileInstruction) {
				t.Fatal("minimal preset lost the unchanged legacy file instruction")
			}
			if !slices.Equal(preset.Tools, originalTools) {
				t.Fatalf("run mutated preset tools: %v -> %v", originalTools, preset.Tools)
			}
			if !slices.Equal(preset.Skills, originalSkills) {
				t.Fatalf("run mutated preset skills: %v -> %v", originalSkills, preset.Skills)
			}

			run, err := engine.runRepo.Get(context.Background(), assistant.RunID)
			if err != nil {
				t.Fatal(err)
			}
			var config struct {
				Tools []string `json:"tools"`
			}
			if err := json.Unmarshal([]byte(run.ConfigJSON), &config); err != nil {
				t.Fatal(err)
			}
			if !tc.want && documentToolSnapshot(config.Tools)[documentRenderToolName] {
				t.Fatalf("persisted tool snapshot exposed document_render: %v", config.Tools)
			}
		})
	}
}

func documentToolSnapshot(names []string) map[string]bool {
	out := make(map[string]bool, len(names))
	for _, name := range names {
		out[name] = true
	}
	return out
}

func TestDocumentToolScopeFiltersWildcardWithoutMutatingPreset(t *testing.T) {
	registry := tools.NewRegistry()
	for _, name := range []string{"file_read", documentRenderToolName} {
		echo, err := utils.InferTool(name, "scope test tool", func(context.Context, struct{}) (string, error) { return "", nil })
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.Register(tools.Entry{Name: name, Tool: echo, Risk: tools.RiskLow, Effect: tools.EffectNone}); err != nil {
			t.Fatal(err)
		}
	}
	engine := NewEngine(EngineDeps{ToolReg: registry})
	preset := &Preset{ID: "standard", Tools: []string{"*"}, Skills: []string{"unchanged"}}
	filtered := engine.presetWithDocumentRenderScope(preset, RunOptions{Source: storage.RunSourceSubagent})
	names := documentToolSnapshot(filtered.Tools)
	if names[documentRenderToolName] || !names["file_read"] {
		t.Fatalf("filtered tools = %v", filtered.Tools)
	}
	if !reflect.DeepEqual(preset.Tools, []string{"*"}) || !reflect.DeepEqual(preset.Skills, []string{"unchanged"}) {
		t.Fatalf("source filter mutated preset: %+v", preset)
	}
}

func TestSkillIndexFiltersEveryRequiredTool(t *testing.T) {
	dir := t.TempDir()
	for name, required := range map[string]string{
		"unrestricted": "",
		"one":          "required_tools: [file_read]\n",
		"two":          "required_tools: [file_read, document_render]\n",
	} {
		skillDir := filepath.Join(dir, name)
		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			t.Fatal(err)
		}
		content := "---\nname: " + name + "\ndescription: test\n" + required + "---\n正文\n"
		if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	registry, err := skills.New(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(EngineDeps{Skills: registry})
	for _, tc := range []struct {
		tools []string
		want  []string
	}{
		{tools: []string{"file_read"}, want: []string{"one", "unrestricted"}},
		{tools: []string{"file_read", documentRenderToolName}, want: []string{"one", "two", "unrestricted"}},
	} {
		index := engine.skillIndexForTools(tc.tools)
		got := make([]string, 0, len(index))
		for _, summary := range index {
			if summary.Name == "one" || summary.Name == "two" || summary.Name == "unrestricted" {
				got = append(got, summary.Name)
			}
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("tools %v produced skills %v, want %v", tc.tools, got, tc.want)
		}
	}
	registryWithReader := tools.NewRegistry()
	reader, err := utils.InferTool("file_read", "reader", func(context.Context, struct{}) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := registryWithReader.Register(tools.Entry{Name: "file_read", Tool: reader, Risk: tools.RiskLow, Effect: tools.EffectNone}); err != nil {
		t.Fatal(err)
	}
	engine.toolReg = registryWithReader
	instruction := engine.buildWorkspaceInstruction(context.Background(), &Preset{SystemPrompt: "base", Tools: []string{"*"}}, "")
	if strings.Contains(instruction, "two") || strings.Contains(instruction, "document-authoring") {
		t.Fatalf("preset wildcard leaked skills whose tools are not registered: %q", instruction)
	}
}
