package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/secret"
	"walle-agent/internal/storage"
)

func TestCodexOAuthLoginSyncsAccountModels(t *testing.T) {
	repo, _ := newCodexTestRepo(t)
	var exchanges atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			if err := r.ParseForm(); err != nil {
				t.Errorf("parse token form: %v", err)
			}
			if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("code_verifier") == "" {
				t.Errorf("unexpected token form: %v", r.Form)
			}
			exchanges.Add(1)
			writeCodexTokenResponse(t, w)
		case "/backend-api/codex/models":
			if r.Header.Get("Authorization") != "Bearer "+testCodexAccessToken(t, time.Now().Add(time.Hour)) {
				t.Error("model catalog missing access token")
			}
			if r.Header.Get("ChatGPT-Account-Id") != "account-1" {
				t.Error("model catalog missing account id")
			}
			w.Header().Set("ETag", `"catalog-1"`)
			_, _ = fmt.Fprint(w, `{"models":[{"slug":"gpt-5.2-codex","display_name":"GPT-5.2 Codex","visibility":"list","supported_in_api":false,"context_window":272000,"default_reasoning_level":"medium","supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"}],"supports_reasoning_summary_parameter":true,"input_modalities":["text","image"]}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	manager := NewOAuthManager(repo, NewCredentialManager(repo, WithCodexEndpoints(testCodexEndpoints(server.URL))), nil)
	t.Cleanup(manager.Close)
	login, err := manager.Begin(context.Background(), "")
	if err != nil {
		t.Fatalf("begin login: %v", err)
	}
	callbackURL := completeCodexCallback(t, login.AuthURL, "")
	waitForCodexLogin(t, manager, login.AttemptID, "ready")

	providers, err := repo.List(context.Background())
	if err != nil || len(providers) != 1 {
		t.Fatalf("providers = %+v, %v", providers, err)
	}
	provider := providers[0]
	if provider.AuthStatus != "ready" || !provider.Enabled || provider.AccountID != "account-1" || provider.AccountLabel != "dev@example.com" {
		t.Fatalf("provider auth state = %+v", provider)
	}
	var models []ModelMeta
	if err := json.Unmarshal([]byte(provider.ModelsJSON), &models); err != nil || len(models) != 1 || models[0].ID != "gpt-5.2-codex" {
		t.Fatalf("account models = %+v, %v", models, err)
	}
	credential, err := manager.credentials.Load(context.Background(), provider.ID)
	if err != nil || credential.Kind != AuthKindCodexOAuth || credential.AccountID != "account-1" {
		t.Fatalf("saved credential = %+v, %v", credential, err)
	}
	if exchanges.Load() != 1 || callbackURL == "" {
		t.Fatalf("exchange count = %d", exchanges.Load())
	}
}

func TestCodexOAuthCallbackFailuresCleanPendingProvider(t *testing.T) {
	for _, tc := range []struct {
		name       string
		wrongState bool
		wantCode   string
	}{
		{name: "state mismatch", wrongState: true, wantCode: "oauth_state_mismatch"},
		{name: "access denied", wantCode: "oauth_cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, _ := newCodexTestRepo(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Error("token endpoint must not be called for rejected callback")
			}))
			defer server.Close()
			manager := NewOAuthManager(repo, NewCredentialManager(repo, WithCodexEndpoints(testCodexEndpoints(server.URL))), nil)
			t.Cleanup(manager.Close)
			login, err := manager.Begin(context.Background(), "")
			if err != nil {
				t.Fatal(err)
			}
			state := ""
			if tc.wrongState {
				state = "wrong-state"
			}
			if !tc.wrongState {
				state = codexStateFromAuthURL(t, login.AuthURL)
			}
			query := url.Values{"state": {state}, "error": {"access_denied"}}
			if tc.wrongState {
				query = url.Values{"state": {state}, "code": {"unused"}}
			}
			resp, err := http.Get(codexCallbackFromAuthURL(t, login.AuthURL) + "?" + query.Encode())
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			waitForCodexLogin(t, manager, login.AttemptID, "failed")
			got, err := manager.Get(login.AttemptID)
			if err != nil || got.ErrorCode != tc.wantCode {
				t.Fatalf("login error = %+v, %v", got, err)
			}
			providers, err := repo.List(context.Background())
			if err != nil || len(providers) != 0 {
				t.Fatalf("pending provider leaked: %+v, %v", providers, err)
			}
		})
	}
}

func TestCodexCredentialForceRefreshIsSingleFlight(t *testing.T) {
	repo, _ := newCodexTestRepo(t)
	var refreshes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth/token" {
			http.NotFound(w, r)
			return
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["grant_type"] != "refresh_token" {
			t.Errorf("unexpected refresh body: %v, %v", body, err)
		}
		refreshes.Add(1)
		time.Sleep(20 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"access_token":  testCodexAccessToken(t, time.Now().Add(time.Hour)),
			"refresh_token": "rotated-refresh",
		})
	}))
	defer server.Close()
	credentials := NewCredentialManager(repo, WithCodexEndpoints(testCodexEndpoints(server.URL)))
	credential := testCodexCredential(time.Now().Add(time.Hour))
	if err := repo.Create(context.Background(), &storage.Provider{ID: "p", Type: ProtocolOpenAICodex, Name: "ChatGPT", BaseURL: server.URL,
		ModelsJSON: "[]", Enabled: true, AuthKind: AuthKindCodexOAuth, AuthStatus: "ready", AuthRevision: credential.AuthRevision}); err != nil {
		t.Fatal(err)
	}
	if err := credentials.Save(context.Background(), "p", credential); err != nil {
		t.Fatal(err)
	}

	const callers = 8
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := credentials.EnsureFresh(context.Background(), "p", true)
			if err == nil && (got.TokenRevision != 2 || got.RefreshToken != "rotated-refresh") {
				err = fmt.Errorf("unexpected refreshed credential: %+v", got)
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if refreshes.Load() != 1 {
		t.Fatalf("refresh calls = %d, want 1", refreshes.Load())
	}
}

func TestCodexCredentialPermanentRefreshFailureRequiresReauth(t *testing.T) {
	repo, _ := newCodexTestRepo(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprint(w, `{"error":{"code":"invalid_grant"}}`)
	}))
	defer server.Close()
	credentials := NewCredentialManager(repo, WithCodexEndpoints(testCodexEndpoints(server.URL)))
	credential := testCodexCredential(time.Now().Add(-time.Hour))
	if err := repo.Create(context.Background(), &storage.Provider{ID: "p", Type: ProtocolOpenAICodex, Name: "ChatGPT", BaseURL: server.URL,
		ModelsJSON: "[]", Enabled: true, AuthKind: AuthKindCodexOAuth, AuthStatus: "ready", AuthRevision: credential.AuthRevision}); err != nil {
		t.Fatal(err)
	}
	if err := credentials.Save(context.Background(), "p", credential); err != nil {
		t.Fatal(err)
	}
	if _, err := credentials.EnsureFresh(context.Background(), "p", true); !errors.Is(err, ErrOAuthRefreshRequired) {
		t.Fatalf("refresh error = %v", err)
	}
	stored, err := repo.Get(context.Background(), "p")
	if err != nil || stored.AuthStatus != "reauth_required" || stored.Enabled {
		t.Fatalf("provider after permanent refresh failure = %+v, %v", stored, err)
	}
}

func TestCodexCredentialRejectsLegacyAPIKey(t *testing.T) {
	if err := secret.SetProviderKey("legacy", "sk-test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = secret.DeleteProviderKey("legacy") })
	if _, err := NewCredentialManager(nil).Load(context.Background(), "legacy"); !errors.Is(err, ErrCredentialCorrupt) {
		t.Fatalf("legacy key error = %v", err)
	}
}

func TestCodexCredentialLargeTokensRoundTrip(t *testing.T) {
	repo, _ := newCodexTestRepo(t)
	credentials := NewCredentialManager(repo)
	credential := testCodexCredential(time.Now().Add(time.Hour))
	credential.AccessToken = strings.Repeat("access-", 600)
	credential.RefreshToken = strings.Repeat("refresh-", 300)
	if err := credentials.Save(context.Background(), "large-oauth", credential); err != nil {
		t.Fatalf("save large oauth credential: %v", err)
	}
	t.Cleanup(func() { _ = credentials.Delete(context.Background(), "large-oauth") })
	loaded, err := credentials.Load(context.Background(), "large-oauth")
	if err != nil {
		t.Fatalf("load large oauth credential: %v", err)
	}
	if loaded.AccessToken != credential.AccessToken || loaded.RefreshToken != credential.RefreshToken {
		t.Fatal("large oauth tokens did not round trip")
	}
}

func TestCodexOAuthCloseCancelsAttemptAndCleansPendingProvider(t *testing.T) {
	repo, _ := newCodexTestRepo(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()
	manager := NewOAuthManager(repo, NewCredentialManager(repo, WithCodexEndpoints(testCodexEndpoints(server.URL))), nil)
	login, err := manager.Begin(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	manager.Close()
	got, err := manager.Get(login.AttemptID)
	if err != nil || got.Status != "cancelled" {
		t.Fatalf("login after close = %+v, %v", got, err)
	}
	providers, err := repo.List(context.Background())
	if err != nil || len(providers) != 0 {
		t.Fatalf("pending provider leaked after close: %+v, %v", providers, err)
	}
}

func TestCodexRecoverClearsModelsWhenCredentialAccountRevisionChanges(t *testing.T) {
	repo, _ := newCodexTestRepo(t)
	credential := testCodexCredential(time.Now().Add(time.Hour))
	credential.AccountID = "account-2"
	credential.AuthRevision = "auth-2"
	if err := repo.Create(context.Background(), &storage.Provider{ID: "p", Type: ProtocolOpenAICodex, Name: "ChatGPT", BaseURL: "https://chatgpt.com/backend-api/codex",
		ModelsJSON: `[{"id":"old-account-model","name":"Old","type":"chat"}]`, Enabled: true, AuthKind: AuthKindCodexOAuth,
		AccountID: "account-1", AuthStatus: "ready", AuthRevision: "auth-1"}); err != nil {
		t.Fatal(err)
	}
	credentials := NewCredentialManager(repo)
	if err := credentials.Save(context.Background(), "p", credential); err != nil {
		t.Fatal(err)
	}
	manager := NewOAuthManager(repo, credentials, nil)
	if err := manager.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	stored, err := repo.Get(context.Background(), "p")
	if err != nil {
		t.Fatal(err)
	}
	if stored.AuthStatus != "catalog_required" || stored.Enabled || stored.AccountID != "account-2" || stored.AuthRevision != "auth-2" || stored.ModelsJSON != "[]" {
		t.Fatalf("recovered provider = %+v", stored)
	}
}

func newCodexTestRepo(t *testing.T) (*storage.ProviderRepo, *storage.DB) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return storage.NewProviderRepo(db), db
}

func testCodexEndpoints(serverURL string) CodexEndpoints {
	endpoints := DefaultCodexEndpoints()
	endpoints.Issuer = serverURL
	endpoints.BackendBaseURL = serverURL + "/backend-api/codex"
	endpoints.CallbackPorts = []int{0}
	return endpoints
}

func testCodexCredential(expiresAt time.Time) *OAuthCredential {
	return &OAuthCredential{Version: codexCredentialVersion, Kind: AuthKindCodexOAuth, AccessToken: "access", RefreshToken: "refresh",
		ExpiresAt: expiresAt, AccountID: "account-1", AuthRevision: "auth-1", TokenRevision: 1, AccountLabel: "dev@example.com", PlanType: "plus"}
}

func testCodexJWT(t *testing.T, payload map[string]any) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return header + "." + base64.RawURLEncoding.EncodeToString(raw) + "."
}

func testCodexAccessToken(t *testing.T, expiresAt time.Time) string {
	return testCodexJWT(t, map[string]any{"exp": expiresAt.Unix()})
}

func writeCodexTokenResponse(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token":  testCodexAccessToken(t, time.Now().Add(time.Hour)),
		"refresh_token": "refresh-1",
		"id_token": testCodexJWT(t, map[string]any{
			"exp": time.Now().Add(time.Hour).Unix(), "email": "dev@example.com", "chatgpt_account_id": "account-1",
			"chatgpt_user_id": "user-1", "chatgpt_plan_type": "plus",
		}),
		"expires_in": 3600,
	})
}

func codexStateFromAuthURL(t *testing.T, raw string) string {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.Query().Get("state")
}

func codexCallbackFromAuthURL(t *testing.T, raw string) string {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.Query().Get("redirect_uri")
}

func completeCodexCallback(t *testing.T, authURL, code string) string {
	t.Helper()
	if code == "" {
		code = "authorization-code"
	}
	callback := codexCallbackFromAuthURL(t, authURL) + "?" + url.Values{"state": {codexStateFromAuthURL(t, authURL)}, "code": {code}}.Encode()
	resp, err := http.Get(callback)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("callback status = %d", resp.StatusCode)
	}
	return callback
}

func waitForCodexLogin(t *testing.T, manager *OAuthManager, attemptID, want string) *CodexLogin {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		login, err := manager.Get(attemptID)
		if err != nil {
			t.Fatal(err)
		}
		if login.Status == want {
			return login
		}
		if strings.HasPrefix(login.Status, "failed") || login.Status == "cancelled" {
			t.Fatalf("login ended early: %+v", login)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("login did not reach %s", want)
	return nil
}
