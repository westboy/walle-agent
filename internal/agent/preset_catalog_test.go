package agent

import (
	"context"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

func TestEmbeddedPresetCatalog(t *testing.T) {
	presets, err := LoadBuiltinPresets()
	if err != nil {
		t.Fatal(err)
	}
	if len(presets) != 6 {
		t.Fatalf("preset count = %d, want 6", len(presets))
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
		if preset.MaxIterations != 1000 {
			t.Fatalf("embedded preset %q maxIterations = %d, want 1000", preset.ID, preset.MaxIterations)
		}
		if preset.Selectable && preset.Description == "" {
			t.Fatalf("selectable preset %q has no description", preset.ID)
		}
	}
	if DefaultPreset().ID != "standard" {
		t.Fatalf("default preset = %q", DefaultPreset().ID)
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
	if embedded.Name != "标准" || embedded.PermissionMode != tools.PermBalanced || embedded.MaxIterations != 1000 {
		t.Fatalf("stored preset shadowed embedded definition: %+v", embedded)
	}
	auto, err := engine.ResolvePreset(context.Background(), "auto", "")
	if err != nil || auto.MaxIterations != 1000 {
		t.Fatalf("auto preset = %+v, %v", auto, err)
	}

	old, err := engine.ResolvePreset(context.Background(), legacy.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if old.Name != legacy.Name || old.Selectable || old.Builtin || old.MaxIterations != 8 {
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
		MaxIterations:  10,
		Selectable:     true,
	}
	if err := validatePresetManifest(base); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Preset){
		"schema": func(p *Preset) { p.SchemaVersion++ },
		"id":     func(p *Preset) { p.ID = "" },
		"prompt": func(p *Preset) { p.SystemPrompt = "" },
		"tools":  func(p *Preset) { p.Tools = nil },
		"mode":   func(p *Preset) { p.PermissionMode = "invalid" },
		"limit":  func(p *Preset) { p.MaxIterations = 0 },
		"desc":   func(p *Preset) { p.Description = "" },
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
