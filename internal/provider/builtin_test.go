package provider

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"walle-agent/internal/secret"
	"walle-agent/internal/storage"
)

const builtinTestConfig = `{
  "schemaVersion": 2,
  "providers": [{
    "id": "walle",
    "name": "Walle 内置模型",
    "type": "openai-compatible",
    "baseUrl": "https://api.example.com/v1",
    "enabled": true,
    "models": [{
      "id": "step-5",
      "name": "Step 5",
      "type": "chat",
      "contextWindow": 1000000,
      "inputTokenLimit": 1000000,
      "outputTokenLimit": 65536,
      "capabilities": ["tools", "vision", "reasoning"],
      "inputModalities": ["text", "image", "video"],
      "imageOverride": "allow",
      "reasoningEfforts": ["low", "medium", "high", "xhigh", "max"],
      "reasoningEffort": "max"
    }]
  }]
}`

func expectedBuiltinStep5Model() ModelMeta {
	return ModelMeta{
		ID:               BuiltinModelID,
		Name:             "Step 5",
		Type:             ModelTypeChat,
		ContextWindow:    1000000,
		InputTokenLimit:  1000000,
		OutputTokenLimit: 65536,
		Capabilities:     []string{"tools", "vision", "reasoning"},
		InputModalities:  []string{"text", "image", "video"},
		ImageOverride:    "allow",
		ReasoningEfforts: []string{"low", "medium", "high", "xhigh", "max"},
		ReasoningEffort:  "max",
	}
}

func newBuiltinProviderTestDB(t *testing.T) (*storage.DB, *storage.ProviderRepo, *storage.SettingsRepo) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	t.Setenv("WALLE_INSECURE_MEM_KEYRING", "1")
	_ = secret.DeleteProviderKey(BuiltinProviderID)
	t.Cleanup(func() { _ = secret.DeleteProviderKey(BuiltinProviderID) })
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, storage.NewProviderRepo(db), storage.NewSettingsRepo(db)
}

func TestBuiltinModelsJSONMatchesStep5Metadata(t *testing.T) {
	providers, err := parseBuiltinProviders(builtinModelsJSON)
	if err != nil {
		t.Fatalf("parse embedded builtin models: %v", err)
	}
	if len(providers) != 1 || providers[0].ID != BuiltinProviderID || len(providers[0].Models) != 1 {
		t.Fatalf("unexpected embedded builtin providers: %+v", providers)
	}
	if got := providers[0].Models[0]; !reflect.DeepEqual(got, expectedBuiltinStep5Model()) {
		t.Fatalf("embedded Step 5 metadata = %+v, want %+v", got, expectedBuiltinStep5Model())
	}
}

func TestEnsureBuiltinProvidersSeedsRealProviderOnceAndRespectsDeletion(t *testing.T) {
	_, repo, settings := newBuiltinProviderTestDB(t)
	ctx := context.Background()
	if err := ensureBuiltinProviders(ctx, repo, settings, []byte(builtinTestConfig), "builtin-key"); err != nil {
		t.Fatalf("seed builtin providers: %v", err)
	}
	p, err := repo.Get(ctx, BuiltinProviderID)
	if err != nil {
		t.Fatalf("get builtin provider: %v", err)
	}
	if p.Type != ProtocolOpenAICompatible || !p.Enabled || p.BaseURL != "https://api.example.com/v1" {
		t.Fatalf("builtin provider = %+v", p)
	}
	var models []ModelMeta
	if err := json.Unmarshal([]byte(p.ModelsJSON), &models); err != nil {
		t.Fatalf("decode builtin models: %v", err)
	}
	if len(models) != 1 || !reflect.DeepEqual(models[0], expectedBuiltinStep5Model()) {
		t.Fatalf("builtin models = %+v", models)
	}
	key, err := secret.GetProviderKey(BuiltinProviderID)
	if err != nil || key != "builtin-key" {
		t.Fatalf("builtin key = %q, %v", key, err)
	}

	if err := ensureBuiltinProviders(ctx, repo, settings, []byte(builtinTestConfig), "builtin-key"); err != nil {
		t.Fatalf("seed builtin providers twice: %v", err)
	}
	providers, err := repo.List(ctx)
	if err != nil || len(providers) != 1 {
		t.Fatalf("providers after second seed = %d, %v", len(providers), err)
	}

	if err := repo.Delete(ctx, BuiltinProviderID); err != nil {
		t.Fatal(err)
	}
	if err := secret.DeleteProviderKey(BuiltinProviderID); err != nil {
		t.Fatal(err)
	}
	if err := ensureBuiltinProviders(ctx, repo, settings, []byte(builtinTestConfig), "builtin-key"); err != nil {
		t.Fatalf("seed after deletion: %v", err)
	}
	providers, err = repo.List(ctx)
	if err != nil || len(providers) != 0 {
		t.Fatalf("deleted builtin provider must stay deleted, got %d, %v", len(providers), err)
	}
}

func TestEnsureBuiltinProvidersDoesNotOverwriteExistingProvider(t *testing.T) {
	_, repo, settings := newBuiltinProviderTestDB(t)
	ctx := context.Background()
	if err := repo.Create(ctx, &storage.Provider{
		ID: BuiltinProviderID, Type: ProtocolOpenAICompatible, Name: "用户自定义", BaseURL: "http://walle.test/v1",
		ModelsJSON: `[]`, Enabled: false,
	}); err != nil {
		t.Fatal(err)
	}
	if err := secret.SetProviderKey(BuiltinProviderID, "user-value"); err != nil {
		t.Fatal(err)
	}

	if err := ensureBuiltinProviders(ctx, repo, settings, []byte(builtinTestConfig), "builtin-key"); err != nil {
		t.Fatal(err)
	}
	p, err := repo.Get(ctx, BuiltinProviderID)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "用户自定义" || p.Enabled || p.BaseURL != "http://walle.test/v1" || p.ModelsJSON != `[]` {
		t.Fatalf("existing provider overwritten: %+v", p)
	}
	key, err := secret.GetProviderKey(BuiltinProviderID)
	if err != nil || key != "user-value" {
		t.Fatalf("existing key overwritten: %q, %v", key, err)
	}
}

func TestEnsureBuiltinProvidersDoesNotRepairSeedMarker(t *testing.T) {
	_, repo, settings := newBuiltinProviderTestDB(t)
	ctx := context.Background()
	if err := settings.Set(ctx, builtinModelsSeedSettingKey, "1"); err != nil {
		t.Fatal(err)
	}
	if err := ensureBuiltinProviders(ctx, repo, settings, []byte(builtinTestConfig), "builtin-key"); err != nil {
		t.Fatalf("seed with existing marker: %v", err)
	}
	if _, err := repo.Get(ctx, BuiltinProviderID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("existing seed marker must not be repaired: %v", err)
	}
}

func TestEnsureBuiltinProvidersRequiresKeyForFreshSeed(t *testing.T) {
	_, repo, settings := newBuiltinProviderTestDB(t)
	if err := ensureBuiltinProviders(context.Background(), repo, settings, []byte(builtinTestConfig), ""); err == nil {
		t.Fatal("fresh seed without API key must fail")
	}
	if _, err := repo.Get(context.Background(), BuiltinProviderID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("provider must not be partially seeded: %v", err)
	}
}

func TestParseBuiltinProvidersRejectsEmbeddedAPIKey(t *testing.T) {
	withKey := strings.Replace(builtinTestConfig, `"baseUrl": "https://api.example.com/v1",`, `"baseUrl": "https://api.example.com/v1", "apiKey": "must-not-be-embedded",`, 1)
	if _, err := parseBuiltinProviders([]byte(withKey)); err == nil {
		t.Fatal("builtin models.json must reject apiKey fields")
	}
}
