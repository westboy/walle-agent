package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"walle-agent/internal/storage"
)

func createAuditCodexAccount(t *testing.T, repo *storage.ProviderRepo, credentials *CredentialManager, enabled bool) {
	t.Helper()
	credential := testCodexCredential(time.Now().Add(time.Hour))
	if err := repo.Create(context.Background(), &storage.Provider{ID: "audit-account", Type: ProtocolOpenAICodex,
		Name: "ChatGPT", BaseURL: credentials.endpoints.BackendBaseURL, ModelsJSON: `[{"id":"gpt-test","name":"Test","type":"chat"}]`,
		Enabled: enabled, AuthKind: AuthKindCodexOAuth, AuthStatus: "ready", AuthRevision: credential.AuthRevision, AccountID: credential.AccountID}); err != nil {
		t.Fatal(err)
	}
	if err := credentials.Save(context.Background(), "audit-account", credential); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = credentials.Delete(context.Background(), "audit-account") })
}

func TestCodexRevokePreventsLateRefreshCommit(t *testing.T) {
	for _, permanentFailure := range []bool{false, true} {
		t.Run(fmt.Sprintf("permanent_failure_%t", permanentFailure), func(t *testing.T) {
			repo, _ := newCodexTestRepo(t)
			started, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth/token" {
					close(started)
					<-release
					if permanentFailure {
						w.WriteHeader(http.StatusBadRequest)
						_, _ = fmt.Fprint(w, `{"error":"invalid_grant"}`)
						return
					}
					writeCodexTokenResponse(t, w)
				}
			}))
			defer server.Close()
			defer unblock()
			credentials := NewCredentialManager(repo, WithCodexEndpoints(testCodexEndpoints(server.URL)))
			createAuditCodexAccount(t, repo, credentials, true)
			manager := NewOAuthManager(repo, credentials, nil)
			defer manager.Close()
			changes := make(chan string, 4)
			manager.ConfigureChanged(func() {
				p, err := repo.Get(context.Background(), "audit-account")
				if err == nil {
					changes <- p.AuthStatus
				}
			})
			result := make(chan error, 1)
			go func() { _, err := credentials.EnsureFresh(context.Background(), "audit-account", true); result <- err }()
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("refresh request did not start")
			}
			if err := manager.Revoke(context.Background(), "audit-account"); err != nil {
				t.Fatal(err)
			}
			if len(changes) != 2 || <-changes != "revoking" || <-changes != "revoked" {
				t.Fatal("authorization changes must notify at revoke admission and completion")
			}
			unblock()
			select {
			case err := <-result:
				if !errors.Is(err, ErrOAuthRefreshRequired) {
					t.Fatalf("late refresh error = %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("late refresh did not finish")
			}
			if _, err := credentials.Load(context.Background(), "audit-account"); !errors.Is(err, ErrCredentialNotFound) {
				t.Fatalf("revoked credential was restored: %v", err)
			}
			stored, err := repo.Get(context.Background(), "audit-account")
			if err != nil || stored.AuthStatus != "revoked" || stored.Enabled {
				t.Fatalf("revoke was overwritten: %+v, %v", stored, err)
			}
		})
	}
}

func TestCodexLoginCannotOverwriteChangedAuthRevision(t *testing.T) {
	repo, _ := newCodexTestRepo(t)
	started, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/token" {
			close(started)
			<-release
			writeCodexTokenResponse(t, w)
			return
		}
		t.Error("stale login must not fetch models")
	}))
	defer server.Close()
	defer unblock()
	credentials := NewCredentialManager(repo, WithCodexEndpoints(testCodexEndpoints(server.URL)))
	createAuditCodexAccount(t, repo, credentials, true)
	manager := NewOAuthManager(repo, credentials, nil)
	defer manager.Close()
	login, err := manager.Begin(context.Background(), "audit-account")
	if err != nil {
		t.Fatal(err)
	}
	completeCodexCallback(t, login.AuthURL, "")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("login exchange did not start")
	}
	p, err := repo.Get(context.Background(), "audit-account")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateAuth(context.Background(), p.ID, authUpdateFromProvider(p, "revoked", "new-auth-revision", nil, false)); err != nil {
		t.Fatal(err)
	}
	if err := credentials.Delete(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	unblock()
	waitForCodexLogin(t, manager, login.AttemptID, "failed")
	if _, err := credentials.Load(context.Background(), p.ID); !errors.Is(err, ErrCredentialNotFound) {
		t.Fatalf("stale login saved credentials: %v", err)
	}
	stored, err := repo.Get(context.Background(), p.ID)
	if err != nil || stored.AuthRevision != "new-auth-revision" || stored.AuthStatus != "revoked" || stored.Enabled {
		t.Fatalf("stale login overwrote revoked account: %+v, %v", stored, err)
	}
}

func TestCodexRevokeCancelsInFlightLogin(t *testing.T) {
	repo, _ := newCodexTestRepo(t)
	credentials := NewCredentialManager(repo)
	createAuditCodexAccount(t, repo, credentials, true)
	manager := NewOAuthManager(repo, credentials, nil)
	defer manager.Close()
	// 本测试只验证本地取消和删除，不向外部服务发送撤销请求。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()
	credentials.endpoints = testCodexEndpoints(server.URL)
	login, err := manager.Begin(context.Background(), "audit-account")
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Revoke(context.Background(), "audit-account"); err != nil {
		t.Fatal(err)
	}
	waitForCodexLogin(t, manager, login.AttemptID, "cancelled")
	if _, err := credentials.Load(context.Background(), "audit-account"); !errors.Is(err, ErrCredentialNotFound) {
		t.Fatalf("credential remains after revoke: %v", err)
	}
}

func TestCodexRecoverPreservesDisabledAccount(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("enabled_%t", enabled), func(t *testing.T) {
			repo, _ := newCodexTestRepo(t)
			credentials := NewCredentialManager(repo)
			createAuditCodexAccount(t, repo, credentials, enabled)
			manager := NewOAuthManager(repo, credentials, nil)
			defer manager.Close()
			if err := manager.Recover(context.Background()); err != nil {
				t.Fatal(err)
			}
			stored, err := repo.Get(context.Background(), "audit-account")
			if err != nil || stored.Enabled != enabled || stored.AuthStatus != "ready" {
				t.Fatalf("recovery changed enablement: %+v, %v", stored, err)
			}
		})
	}
}

func TestCodexCatalogSyncPreservesDisabledReadyAccount(t *testing.T) {
	repo, _ := newCodexTestRepo(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"models":[{"slug":"gpt-test","visibility":"list"}]}`)
	}))
	defer server.Close()
	credentials := NewCredentialManager(repo, WithCodexEndpoints(testCodexEndpoints(server.URL)))
	createAuditCodexAccount(t, repo, credentials, false)
	if _, err := credentials.SyncCodexModels(context.Background(), "audit-account"); err != nil {
		t.Fatal(err)
	}
	stored, err := repo.Get(context.Background(), "audit-account")
	if err != nil || stored.Enabled || stored.AuthStatus != "ready" {
		t.Fatalf("catalog sync changed enablement: %+v, %v", stored, err)
	}
}
