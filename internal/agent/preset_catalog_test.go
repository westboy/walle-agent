package agent

import (
	"context"
	"slices"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

func TestEmbeddedPresetCatalog(t *testing.T) {
	presets, err := LoadBuiltinPresets()
	if err != nil {
		t.Fatal(err)
	}
	if len(presets) != 7 {
		t.Fatalf("preset count = %d, want 7", len(presets))
	}
	if presets[0].ID != "standard" {
		t.Fatalf("first preset = %q, want standard", presets[0].ID)
	}

	seen := make(map[string]bool, len(presets))
	for _, preset := range presets {
		if seen[preset.ID] {
			t.Fatalf("duplicate preset id %q", preset.ID)
		}
		seen[preset.ID] = true
		if !preset.Builtin {
			t.Fatalf("embedded preset %q is not builtin", preset.ID)
		}
		if preset.Selectable && preset.Description == "" {
			t.Fatalf("selectable preset %q has no description", preset.ID)
		}
		if len(preset.Entries) == 0 {
			t.Fatalf("embedded preset %q has no explicit entries", preset.ID)
		}
	}
	chat, ok := FindBuiltinPreset("chat")
	if !ok {
		t.Fatal("chat preset not found")
	}
	if chat.Order != 15 || chat.Tools == nil || len(chat.Tools) != 0 || chat.Selectable != true {
		t.Fatalf("chat preset = %+v", chat)
	}
	if len(chat.Entries) != 1 || chat.Entries[0] != PresetEntryCompare {
		t.Fatalf("chat entries = %v, want [compare]", chat.Entries)
	}
	if DefaultPreset().ID != "standard" {
		t.Fatalf("default preset = %q", DefaultPreset().ID)
	}
}

func TestEmbeddedTaskPresetsExposeRestrictedTaskTools(t *testing.T) {
	taskTools := []string{"TaskCreate", "TaskList", "TaskGet", "TaskUpdate", "TaskComplete"}
	for _, id := range []string{"minimal", "creator"} {
		preset, ok := FindBuiltinPreset(id)
		if !ok {
			t.Fatalf("preset %q not found", id)
		}
		for _, name := range taskTools {
			if !slices.Contains(preset.Tools, name) {
				t.Fatalf("preset %q does not expose task tool %q: %v", id, name, preset.Tools)
			}
		}
		if id == "creator" {
			for _, name := range []string{"file_write", "shell_exec"} {
				if slices.Contains(preset.Tools, name) {
					t.Fatalf("creator preset unexpectedly exposes mutable host tool %q", name)
				}
			}
		}
	}
	for _, id := range []string{"chat", "plan"} {
		preset, ok := FindBuiltinPreset(id)
		if !ok {
			t.Fatalf("preset %q not found", id)
		}
		for _, name := range taskTools {
			if slices.Contains(preset.Tools, name) {
				t.Fatalf("tool-free/read-only preset %q unexpectedly exposes %q", id, name)
			}
		}
	}
}

func TestEmbeddedPresetCatalogKeepsPlanReadOnly(t *testing.T) {
	preset, ok := FindBuiltinPreset("plan")
	if !ok {
		t.Fatal("plan preset not found")
	}
	for _, name := range preset.Tools {
		if name == "file_write" || name == "shell_exec" {
			t.Fatalf("plan preset contains mutable tool %q", name)
		}
	}
}

func TestEmbeddedProjectMapExposureFollowsPresetPolicy(t *testing.T) {
	for _, id := range []string{"creator", "plan"} {
		preset, ok := FindBuiltinPreset(id)
		if !ok || !slices.Contains(preset.Tools, "project_map") {
			t.Fatalf("preset %q does not expose project_map: %+v", id, preset)
		}
	}
	for _, id := range []string{"standard", "auto", "ptc"} {
		preset, ok := FindBuiltinPreset(id)
		if !ok || !slices.Contains(preset.Tools, "*") {
			t.Fatalf("wildcard preset %q does not automatically expose project_map: %+v", id, preset)
		}
	}
	for _, id := range []string{"minimal", "chat"} {
		preset, ok := FindBuiltinPreset(id)
		if !ok || slices.Contains(preset.Tools, "project_map") {
			t.Fatalf("preset %q unexpectedly exposes project_map: %+v", id, preset)
		}
	}
}

func TestEmbeddedPresetCatalogReturnsIndependentCopies(t *testing.T) {
	first, err := LoadBuiltinPresets()
	if err != nil {
		t.Fatal(err)
	}
	first[0].Tools[0] = "mutated"
	second, err := LoadBuiltinPresets()
	if err != nil {
		t.Fatal(err)
	}
	if second[0].Tools[0] == "mutated" {
		t.Fatal("preset catalog copy was mutated")
	}
}

func TestResolvePresetPrefersEmbeddedAndSupportsLegacy(t *testing.T) {
	_, db := newTestEnv(t)
	repo := storage.NewPresetRepo(db)
	shadow := &storage.Preset{
		ID: "standard", Name: "数据库影子", SystemPrompt: "shadow", ToolsJSON: storage.MarshalTools([]string{"*"}),
		PermissionMode: "auto", MaxIterations: 999, Builtin: true,
	}
	legacy := &storage.Preset{
		ID: "legacy-custom", Name: "旧自定义", SystemPrompt: "legacy", ToolsJSON: storage.MarshalTools([]string{"file_read"}),
		PermissionMode: "strict", MaxIterations: 8,
	}
	for _, preset := range []*storage.Preset{shadow, legacy} {
		if err := repo.Upsert(context.Background(), preset); err != nil {
			t.Fatal(err)
		}
	}

	engine := NewEngine(EngineDeps{PresetRepo: repo})
	embedded, err := engine.ResolvePreset(context.Background(), "standard", "")
	if err != nil {
		t.Fatal(err)
	}
	if embedded.Name != "标准" || embedded.PermissionMode != tools.PermBalanced {
		t.Fatalf("stored preset shadowed embedded definition: %+v", embedded)
	}
	auto, err := engine.ResolvePreset(context.Background(), "auto", "")
	if err != nil {
		t.Fatalf("auto preset = %+v, %v", auto, err)
	}

	old, err := engine.ResolvePreset(context.Background(), legacy.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if old.Name != legacy.Name || old.Selectable || old.Builtin {
		t.Fatalf("legacy preset resolution = %+v", old)
	}
}

func TestValidatePresetManifest(t *testing.T) {
	base := Preset{
		SchemaVersion:  presetSchemaVersion,
		ID:             "test",
		Name:           "测试",
		Description:    "测试预设",
		SystemPrompt:   "测试提示词",
		Tools:          []string{"file_read"},
		PermissionMode: tools.PermStrict,
		Selectable:     true,
	}
	if err := validatePresetManifest(base); err != nil {
		t.Fatal(err)
	}
	toolFree := base
	toolFree.Tools = []string{}
	if err := validatePresetManifest(toolFree); err != nil {
		t.Fatalf("empty tools must be valid: %v", err)
	}
	for name, mutate := range map[string]func(*Preset){
		"schema": func(p *Preset) { p.SchemaVersion++ },
		"id":     func(p *Preset) { p.ID = "" },
		"prompt": func(p *Preset) { p.SystemPrompt = "" },
		"tools":  func(p *Preset) { p.Tools = nil },
		"mode":   func(p *Preset) { p.PermissionMode = "invalid" },
		"desc":   func(p *Preset) { p.Description = "" },
		"entries": func(p *Preset) {
			p.Entries = []string{"invalid"}
		},
		"builtin entries": func(p *Preset) {
			p.Builtin = true
			p.Entries = nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			candidate := base
			mutate(&candidate)
			if err := validatePresetManifest(candidate); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}
