package services

import (
	"context"
	"strings"
	"testing"

	"walle-agent/internal/storage"
)

// setupConfigSvc 搭建 ConfigService 测试环境。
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

	// 种子内置预设
	seeds := []storage.Preset{
		{ID: "standard", Name: "标准", ToolsJSON: storage.MarshalTools([]string{"*"}), PermissionMode: "balanced", MaxIterations: 25, Builtin: true},
		{ID: "plan", Name: "计划", ToolsJSON: storage.MarshalTools([]string{"file_read"}), PermissionMode: "strict", MaxIterations: 10, Builtin: true},
	}
	for i := range seeds {
		if err := presetRepo.Upsert(context.Background(), &seeds[i]); err != nil {
			t.Fatal(err)
		}
	}
	return svc, presetRepo
}

// TestPresetExportImport 覆盖 T7 验收：导出 → 导入得副本（新 ID 不覆盖）。
func TestPresetExportImport(t *testing.T) {
	svc, repo := setupConfigSvc(t)

	// 先建一个自定义预设
	custom := &storage.Preset{
		ID: "custom-1", Name: "我的预设", SystemPrompt: "你是测试预设",
		ToolsJSON:      storage.MarshalTools([]string{"file_read", "grep"}),
		PermissionMode: "strict", MaxIterations: 8,
	}
	if err := repo.Upsert(context.Background(), custom); err != nil {
		t.Fatal(err)
	}

	// 导出
	exported, err := svc.ExportPreset("custom-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(exported, "我的预设") || !strings.Contains(exported, "file_read") {
		t.Fatalf("export incomplete: %s", exported)
	}

	// 导入：新 ID，不覆盖原预设
	imported, err := svc.ImportPreset(exported)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if imported.ID == "custom-1" {
		t.Fatal("import must generate new ID")
	}
	if imported.Builtin {
		t.Fatal("imported preset must not be builtin")
	}
	if imported.Name != "我的预设 (导入)" {
		t.Fatalf("name conflict handling failed: %s", imported.Name)
	}
	// 原预设仍在
	orig, err := repo.Get(context.Background(), "custom-1")
	if err != nil || orig.Name != "我的预设" {
		t.Fatalf("original preset changed: %v", err)
	}
	// 导入的字段完整
	if len(imported.Tools) != 2 || imported.MaxIterations != 8 {
		t.Fatalf("imported fields lost: %+v", imported)
	}

	// 再次导入：名称冲突递进
	imported2, err := svc.ImportPreset(exported)
	if err != nil {
		t.Fatal(err)
	}
	if imported2.Name == imported.Name {
		t.Fatalf("second import should get distinct name, got %s", imported2.Name)
	}

	// ListPresets：内置优先 + 全部可见
	list, err := svc.ListPresets()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 4 { // standard + plan + custom + imported
		t.Fatalf("expected 4 presets, got %d", len(list))
	}
	if !list[0].Builtin {
		t.Fatal("builtin presets should come first")
	}
}

// TestImportPresetValidation 导入非法输入报错。
func TestImportPresetValidation(t *testing.T) {
	svc, _ := setupConfigSvc(t)

	if _, err := svc.ImportPreset("not json"); err == nil {
		t.Fatal("expected parse error")
	}
	if _, err := svc.ImportPreset(`{"systemPrompt":"x"}`); err == nil {
		t.Fatal("expected missing name error")
	}
	// 缺省值补齐
	p, err := svc.ImportPreset(`{"name":"最小导入"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Tools) != 1 || p.Tools[0] != "*" || p.PermissionMode != "balanced" || p.MaxIterations != 25 {
		t.Fatalf("defaults not applied: %+v", p)
	}
}
