package services

import (
	"context"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/workspace"
)

func TestProjectServiceMapRefreshStatusAndMetrics(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conversations := storage.NewConversationRepo(db)
	manager := workspace.NewManager(storage.NewProjectRepo(db), conversations)
	resolver := workspace.NewResolver(conversations, t.TempDir())
	service := NewProjectService(manager, resolver)
	explorer := workspace.NewProjectMapExplorer(t.TempDir(), nil, nil)
	defer explorer.Stop()
	settings := storage.NewSettingsRepo(db)
	service.ConfigureProjectContext(explorer, storage.NewProjectContextRepo(db), settings)

	project, err := service.OpenProject(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := service.StartProjectContext(context.Background()); err != nil {
		t.Fatal(err)
	}

	initial, err := service.GetProjectMapStatus(project.ID)
	if err != nil || initial.Exists {
		t.Fatalf("initial status = %+v, %v", initial, err)
	}
	status, err := service.RefreshProjectMap(project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Exists || status.Stale || status.WorkspaceKey == "" {
		t.Fatalf("refresh status = %+v", status)
	}
	loaded, err := service.GetProjectMapStatus(project.ID)
	if err != nil || !loaded.Exists || loaded.WorkspaceKey != status.WorkspaceKey {
		t.Fatalf("loaded status = %+v, %v", loaded, err)
	}
	metrics, err := service.GetProjectContextMetrics()
	if err != nil || metrics == nil || len(metrics.Variants) != 0 {
		t.Fatalf("metrics = %+v, %v", metrics, err)
	}

	if err := settings.Set(context.Background(), "project.contextEnhancements", "0"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.RefreshProjectMap(project.ID); err == nil {
		t.Fatal("disabled context allowed manual refresh")
	}
	if err := settings.Set(context.Background(), "project.contextEnhancements", "1"); err != nil {
		t.Fatal(err)
	}
	if err := service.CloseProject(project.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.RefreshProjectMap(project.ID); err == nil {
		t.Fatal("closed project allowed manual refresh")
	}
	service.StopProjectContext()
	service.StopProjectContext()
}
