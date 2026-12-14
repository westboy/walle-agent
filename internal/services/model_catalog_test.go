package services

import (
	"context"
	"errors"
	"testing"

	"walle-agent/internal/provider"
)

func TestModelCatalogRefreshKeepsLastSnapshotAndDoesNotConfigureProvider(t *testing.T) {
	service, _, registry := newConfigServiceForTest(t)
	calls := 0
	service.fetchCatalog = func(context.Context) (*provider.ModelCatalog, error) {
		calls++
		if calls > 1 {
			return nil, errors.New("offline")
		}
		return &provider.ModelCatalog{UpdatedAt: "2026-12-14T00:00:00Z", Providers: []provider.CatalogProvider{{ID: "test"}}}, nil
	}
	if cached, err := service.GetModelCatalog(false); err != nil || len(cached.Providers) != 0 || calls != 0 {
		t.Fatalf("cache miss: %+v, %v", cached, err)
	}
	if _, err := service.GetModelCatalog(true); err != nil {
		t.Fatal(err)
	}
	if _, err := service.GetModelCatalog(true); err == nil {
		t.Fatal("network failure must be visible")
	}
	reopened := NewConfigService(service.repo, service.settings, service.presetRepo, registry)
	cached, err := reopened.GetModelCatalog(false)
	if err != nil || len(cached.Providers) != 1 || cached.Providers[0].ID != "test" || calls != 2 {
		t.Fatalf("cache: %+v, %v", cached, err)
	}
	if saved, err := service.ListProviders(); err != nil || len(saved) != 0 {
		t.Fatalf("refresh changed accounts: %+v, %v", saved, err)
	}
}
