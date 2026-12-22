package services

import (
	"context"
	"testing"

	"walle-agent/internal/storage"
)

func setupConfigSvc(t *testing.T) (*ConfigService, *storage.PresetRepo) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	presetRepo := storage.NewPresetRepo(db)
	svc := NewConfigService(storage.NewProviderRepo(db), storage.NewSettingsRepo(db), presetRepo, nil)
	return svc, presetRepo
}

func TestListPresetsUsesEmbeddedCatalog(t *testing.T) {
	svc, _ := setupConfigSvc(t)
	presets, err := svc.ListPresets()
	if err != nil {
		t.Fatal(err)
	}
	if len(presets) != 7 {
		t.Fatalf("preset count = %d, want 7", len(presets))
	}
	if presets[0].ID != "standard" || presets[0].Name != "标准" || !presets[0].Selectable {
		t.Fatalf("first preset = %+v", presets[0])
	}
	if presets[0].Description == "" || len(presets[0].Capabilities) == 0 {
		t.Fatalf("selectable preset metadata missing: %+v", presets[0])
	}
	if len(presets[0].Entries) != 3 {
		t.Fatalf("standard entries = %v", presets[0].Entries)
	}
	if presets[1].ID != "chat" || len(presets[1].Entries) != 1 || presets[1].Entries[0] != "compare" {
		t.Fatalf("chat preset = %+v", presets[1])
	}

	selectable := 0
	for _, preset := range presets {
		if preset.Selectable {
			selectable++
		}
		if preset.ID == "plan" && preset.Selectable {
			t.Fatal("legacy plan preset must not be selectable")
		}
	}
	if selectable != 5 {
		t.Fatalf("selectable preset count = %d, want 5", selectable)
	}
}

func TestListPresetsIncludesLegacyCustomAsReadOnly(t *testing.T) {
	svc, repo := setupConfigSvc(t)
	legacy := &storage.Preset{
		ID: "legacy-custom", Name: "旧自定义", SystemPrompt: "旧提示词",
		ToolsJSON: storage.MarshalTools([]string{"file_read"}), PermissionMode: "strict", MaxIterations: 8,
	}
	if err := repo.Upsert(context.Background(), legacy); err != nil {
		t.Fatal(err)
	}

	presets, err := svc.ListPresets()
	if err != nil {
		t.Fatal(err)
	}
	for _, preset := range presets {
		if preset.ID == legacy.ID {
			if preset.Selectable || preset.Builtin || preset.Description == "" || preset.Entries != nil {
				t.Fatalf("legacy preset must be read-only with nil entries: %+v", preset)
			}
			return
		}
	}
	t.Fatal("legacy preset not listed")
}

func TestListPresetsIgnoresStoredBuiltinShadow(t *testing.T) {
	svc, repo := setupConfigSvc(t)
	shadow := &storage.Preset{
		ID: "standard", Name: "被数据库覆盖的标准", SystemPrompt: "shadow",
		ToolsJSON: storage.MarshalTools([]string{"*"}), PermissionMode: "auto", MaxIterations: 999, Builtin: true,
	}
	if err := repo.Upsert(context.Background(), shadow); err != nil {
		t.Fatal(err)
	}

	presets, err := svc.ListPresets()
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, preset := range presets {
		if preset.ID == "standard" {
			count++
			if preset.Name != "标准" || preset.PermissionMode != "balanced" {
				t.Fatalf("stored builtin shadowed embedded preset: %+v", preset)
			}
		}
	}
	if count != 1 {
		t.Fatalf("standard preset count = %d, want 1", count)
	}
}
