package services

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/provider"
	"walle-agent/internal/secret"
	"walle-agent/internal/storage"
)

type fakeConfigRegistry struct {
	reloadErr   error
	invalidated []string
}

func (f *fakeConfigRegistry) Reload(context.Context) error { return f.reloadErr }
func (f *fakeConfigRegistry) Invalidate(providerID string) {
	f.invalidated = append(f.invalidated, providerID)
}
func (f *fakeConfigRegistry) TestConnection(context.Context, string) error { return nil }

func newConfigServiceForTest(t *testing.T) (*ConfigService, *storage.ProviderRepo, *fakeConfigRegistry) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	t.Setenv("WALLE_INSECURE_MEM_KEYRING", "1")
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo := storage.NewProviderRepo(db)
	registry := &fakeConfigRegistry{}
	service := NewConfigService(repo, storage.NewSettingsRepo(db), storage.NewPresetRepo(db), registry)
	return service, repo, registry
}

func TestConfigServiceProtectsCodexOAuthProvider(t *testing.T) {
	service, repo, _ := newConfigServiceForTest(t)
	credential := provider.OAuthCredential{Version: 1, Kind: provider.AuthKindCodexOAuth, AccessToken: "secret-access", RefreshToken: "secret-refresh",
		ExpiresAt: time.Now().Add(time.Hour), AccountID: "account-1", AuthRevision: "auth-1"}
	raw, err := json.Marshal(credential)
	if err != nil {
		t.Fatal(err)
	}
	if err := secret.SetProviderKey("codex", string(raw)); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(context.Background(), &storage.Provider{ID: "codex", Type: provider.ProtocolOpenAICodex, Name: "ChatGPT",
		BaseURL: "https://chatgpt.com/backend-api/codex", ModelsJSON: "[]", Enabled: true, AuthKind: provider.AuthKindCodexOAuth,
		AccountID: "account-1", AuthStatus: "ready", AuthRevision: "auth-1"}); err != nil {
		t.Fatal(err)
	}
	dto, err := toProviderDTO(&storage.Provider{ID: "codex", Type: provider.ProtocolOpenAICodex, Name: "ChatGPT",
		BaseURL: "https://chatgpt.com/backend-api/codex", ModelsJSON: "[]", Enabled: true, AuthKind: provider.AuthKindCodexOAuth,
		AccountID: "account-1", AuthStatus: "ready", AuthRevision: "auth-1"})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(dto)
	if err != nil {
		t.Fatal(err)
	}
	if dto.HasKey || !dto.HasCredential || dto.BillingKind != "subscription" || strings.Contains(string(encoded), "secret-access") || strings.Contains(string(encoded), "secret-refresh") {
		t.Fatalf("unsafe OAuth DTO: %s", encoded)
	}
	if _, err := service.SaveProvider(ProviderInput{ID: "codex", Type: provider.ProtocolOpenAICodex, Name: "changed", BaseURL: "https://example.com", Enabled: true}); err == nil {
		t.Fatal("expected OAuth provider edit to be rejected")
	}
}

func TestSaveProviderKeyFailureRestoresPreviousProvider(t *testing.T) {
	service, repo, _ := newConfigServiceForTest(t)
	previous := &storage.Provider{ID: "p", Name: "old", BaseURL: "http://old", ModelsJSON: "[]", Enabled: true}
	if err := repo.Create(context.Background(), previous); err != nil {
		t.Fatal(err)
	}
	service.setProviderKey = func(string, string) error { return errors.New("injected keychain failure") }
	_, err := service.SaveProvider(ProviderInput{ID: "p", Name: "new", BaseURL: "http://new", Enabled: true, APIKey: "secret"})
	if err == nil {
		t.Fatal("expected keychain failure")
	}
	stored, err := repo.Get(context.Background(), "p")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Name != "old" || stored.BaseURL != "http://old" {
		t.Fatalf("provider was not restored: %+v", stored)
	}
}

func TestDeleteProviderKeyFailureRestoresProvider(t *testing.T) {
	service, repo, _ := newConfigServiceForTest(t)
	if err := repo.Create(context.Background(), &storage.Provider{ID: "p", Name: "keep", BaseURL: "http://old", ModelsJSON: "[]", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	service.deleteProviderKey = func(string) error { return errors.New("injected keychain failure") }
	if err := service.DeleteProvider("p"); err == nil {
		t.Fatal("expected keychain failure")
	}
	if _, err := repo.Get(context.Background(), "p"); err != nil {
		t.Fatalf("provider was not restored after delete failure: %v", err)
	}
}

func TestSaveProviderReloadFailureInvalidatesTarget(t *testing.T) {
	service, repo, registry := newConfigServiceForTest(t)
	if err := repo.Create(context.Background(), &storage.Provider{ID: "p", Name: "old", BaseURL: "http://old", ModelsJSON: "[]", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	registry.reloadErr = errors.New("injected reload failure")
	_, err := service.SaveProvider(ProviderInput{ID: "p", Name: "new", BaseURL: "http://new", Enabled: true})
	if err == nil {
		t.Fatal("expected reload failure")
	}
	if len(registry.invalidated) != 1 || registry.invalidated[0] != "p" {
		t.Fatalf("invalidated providers = %v", registry.invalidated)
	}
}

func TestAttachmentStorageConfigSaveTestAndApply(t *testing.T) {
	service, _, _ := newConfigServiceForTest(t)
	root := t.TempDir()
	applied := ""
	service.OnAttachmentStorageChanged = func(config storage.AttachmentStorageConfig) error {
		applied = config.LocalRoot
		return nil
	}
	dto, err := service.SaveAttachmentStorage(AttachmentStorageInput{Provider: storage.AttachmentProviderLocal, LocalRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	if dto.Provider != storage.AttachmentProviderLocal || dto.LocalRoot != root || dto.SupportsS3 {
		t.Fatalf("dto = %+v", dto)
	}
	if applied != root {
		t.Fatalf("applied root = %q", applied)
	}
	loaded, err := service.GetAttachmentStorage()
	if err != nil || loaded.LocalRoot != root {
		t.Fatalf("loaded = %+v, %v", loaded, err)
	}
	result, err := service.TestAttachmentStorage(root)
	if err != nil || !result.OK {
		t.Fatalf("test = %+v, %v", result, err)
	}
}

func TestAttachmentStorageConfigRollsBackWhenApplyFails(t *testing.T) {
	service, _, _ := newConfigServiceForTest(t)
	previous := t.TempDir()
	if _, err := service.SaveAttachmentStorage(AttachmentStorageInput{Provider: storage.AttachmentProviderLocal, LocalRoot: previous}); err != nil {
		t.Fatal(err)
	}
	service.OnAttachmentStorageChanged = func(storage.AttachmentStorageConfig) error {
		return errors.New("injected apply failure")
	}
	if _, err := service.SaveAttachmentStorage(AttachmentStorageInput{Provider: storage.AttachmentProviderLocal, LocalRoot: t.TempDir()}); err == nil {
		t.Fatal("expected apply failure")
	}
	loaded, err := service.GetAttachmentStorage()
	if err != nil || loaded.LocalRoot != previous {
		t.Fatalf("configuration was not rolled back: %+v, %v", loaded, err)
	}
}

func TestAttachmentStorageConfigRejectsUnimplementedS3(t *testing.T) {
	service, _, _ := newConfigServiceForTest(t)
	_, err := service.SaveAttachmentStorage(AttachmentStorageInput{Provider: "s3", LocalRoot: t.TempDir()})
	if !errors.Is(err, storage.ErrAttachmentStorageProvider) {
		t.Fatalf("s3 error = %v", err)
	}
}

func TestDeleteCodexProviderRollbackKeepsRevokedState(t *testing.T) {
	service, repo, _ := newConfigServiceForTest(t)
	if err := repo.Create(context.Background(), &storage.Provider{ID: "codex-delete", Type: provider.ProtocolOpenAICodex,
		Name: "ChatGPT", ModelsJSON: "[]", Enabled: true, AuthKind: provider.AuthKindCodexOAuth, AuthStatus: "ready", AuthRevision: "auth-old"}); err != nil {
		t.Fatal(err)
	}
	service.ConfigureProviderAuth(func(ctx context.Context, id string) error {
		return repo.UpdateAuth(ctx, id, storage.ProviderAuthUpdate{ExpectedAuthRevision: "auth-old", AuthRevision: "auth-revoked",
			AuthStatus: "revoked", AuthMetadataJSON: "{}", ModelsJSON: "[]", Enabled: false})
	})
	service.deleteProviderKey = func(string) error { return errors.New("injected keychain failure") }
	if err := service.DeleteProvider("codex-delete"); err == nil {
		t.Fatal("expected delete failure")
	}
	stored, err := repo.Get(context.Background(), "codex-delete")
	if err != nil || stored.AuthStatus != "revoked" || stored.AuthRevision != "auth-revoked" || stored.Enabled {
		t.Fatalf("delete rollback restored active authorization: %+v, %v", stored, err)
	}
}
