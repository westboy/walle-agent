package storage

import (
	"context"
	"testing"
)

func TestPresetLegacyRepoList(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := NewPresetRepo(db)

	presets := []Preset{
		{ID: "legacy-a", Name: "旧版 A", SystemPrompt: "sp", ToolsJSON: MarshalTools([]string{"*"}), PermissionMode: "balanced", MaxIterations: 25},
		{ID: "legacy-b", Name: "旧版 B", ToolsJSON: MarshalTools([]string{"file_read"}), PermissionMode: "strict", MaxIterations: 10},
	}
	for i := range presets {
		if err := repo.Upsert(context.Background(), &presets[i]); err != nil {
			t.Fatal(err)
		}
	}

	list, err := repo.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 legacy presets, got %d", len(list))
	}
	if tools := UnmarshalTools(list[0].ToolsJSON); len(tools) == 0 {
		t.Fatalf("unexpected tools: %v", tools)
	}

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
