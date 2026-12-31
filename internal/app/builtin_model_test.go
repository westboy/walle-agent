package app

import (
	"context"
	"testing"

	"walle-agent/internal/provider"
	"walle-agent/internal/secret"
	"walle-agent/internal/storage"
)

func TestNewSeedsBuiltinRealModelWhenEnabled(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	t.Setenv("WALLE_WORKSPACE", t.TempDir())
	t.Setenv("WALLE_INSECURE_MEM_KEYRING", "1")
	t.Setenv("WALLE_BUILTIN_API_KEY", "app-test-key")
	t.Cleanup(func() { _ = secret.DeleteProviderKey(provider.BuiltinProviderID) })

	a, err := New(Options{EnableBuiltinModels: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })

	p, err := storage.NewProviderRepo(a.db).Get(context.Background(), provider.BuiltinProviderID)
	if err != nil {
		t.Fatalf("get builtin provider: %v", err)
	}
	if !p.Enabled || p.Type != provider.ProtocolOpenAICompatible {
		t.Fatalf("builtin provider = %+v", p)
	}
	key, err := secret.GetProviderKey(provider.BuiltinProviderID)
	if err != nil || key != "app-test-key" {
		t.Fatalf("builtin key = %q, %v", key, err)
	}
	ref, err := a.FirstModelRef(context.Background())
	if err != nil {
		t.Fatalf("FirstModelRef: %v", err)
	}
	if ref != provider.BuiltinProviderID+"::"+provider.BuiltinModelID {
		t.Fatalf("FirstModelRef = %q", ref)
	}
}
