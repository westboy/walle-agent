package storage

import (
	"context"
	"testing"
)

func TestPresetSeedAndList(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := NewPresetRepo(db)

	seeds := []Preset{
		{ID: "standard", Name: "标准", SystemPrompt: "sp", ToolsJSON: MarshalTools([]string{"*"}), PermissionMode: "balanced", MaxIterations: 25},
		{ID: "plan", Name: "计划", ToolsJSON: MarshalTools([]string{"file_read"}), PermissionMode: "strict", MaxIterations: 10},
	}
	if err := repo.SeedBuiltins(context.Background(), seeds); err != nil {
		t.Fatal(err)
	}
	// 重复种子幂等
	if err := repo.SeedBuiltins(context.Background(), seeds); err != nil {
		t.Fatal(err)
	}

	list, err := repo.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 presets, got %d", len(list))
	}
	// 内置优先排序
	if list[0].ID != "standard" && list[0].ID != "plan" {
		t.Fatalf("unexpected first: %s", list[0].ID)
	}
	if tools := UnmarshalTools(list[1].ToolsJSON); len(tools) != 1 {
		t.Fatalf("unexpected tools: %v", tools)
	}

	// 会话新列：preset_id 默认 standard
	convRepo := NewConversationRepo(db)
	conv := &Conversation{Title: "t"}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	if conv.PresetID != "standard" {
		t.Fatalf("default preset_id = %s", conv.PresetID)
	}
	got, err := convRepo.Get(context.Background(), conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PresetID != "standard" {
		t.Fatalf("persisted preset_id = %s", got.PresetID)
	}
}
