package provider

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"walle-agent/internal/storage"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

const (
	codexOAuthTimeout = 10 * time.Minute
	codexCallbackPath = "/auth/callback"
)

// CodexRegistry 是 OAuth 完成后失效模型缓存所需的最小注册表边界。
type CodexRegistry interface {
	Reload(context.Context) error
	Invalidate(string)
}

// CodexLogin 是登录 attempt 的安全 DTO；AuthURL 只在发起登录时返回。
type CodexLogin struct {
	AttemptID string `json:"attemptId"`
	AuthURL   string `json:"authUrl,omitempty"`
	Status    string `json:"status"`
	ExpiresAt string `json:"expiresAt,omitempty"`
	ErrorCode string `json:"errorCode,omitempty"`
	Message   string `json:"message,omitempty"`
}

type oauthCallback struct {
	code        string
	errorCode   string
	description string
}

type oauthAttempt struct {
	mu           sync.Mutex
	login        CodexLogin
	providerID   string
	verifier     string
	redirectURI  string
	reauth       bool
	previous     *storage.Provider
	nextRevision string
	claimed      atomic.Bool
	callbackCh   chan oauthCallback
	cancel       context.CancelFunc
	done         chan struct{}
}

// OAuthManager 管理 Codex 登录 attempt、回调、token 交换、目录同步与退出恢复。
type OAuthManager struct {
	repo        *storage.ProviderRepo
	credentials *CredentialManager
	registry    CodexRegistry
	logger      *zap.Logger
	onChanged   func()

	mu       sync.Mutex
	attempts map[string]*oauthAttempt
	activeID string
	closed   bool
	ctx      context.Context
	cancel   context.CancelFunc
}

// NewOAuthManager 创建登录管理器；同一进程最多允许一个 Codex 登录 attempt。
func NewOAuthManager(repo *storage.ProviderRepo, credentials *CredentialManager, registry CodexRegistry) *OAuthManager {
	if credentials == nil {
		credentials = NewCredentialManager(repo)
	}
	ctx, cancel := context.WithCancel(context.Background())
	manager := &OAuthManager{repo: repo, credentials: credentials, registry: registry, logger: zap.NewNop(),
		attempts: make(map[string]*oauthAttempt), ctx: ctx, cancel: cancel}
	credentials.onAuthChanged = manager.reloadRegistry
	return manager
}

// ConfigureChanged 在应用装配阶段注入授权范围变化回调，使异步登录与撤销即时复核在途授权。
func (m *OAuthManager) ConfigureChanged(changed func()) {
	m.onChanged = changed
}

// SetLogger 注入脱敏应用日志。
func (m *OAuthManager) SetLogger(logger *zap.Logger) {
	if logger == nil {
		m.logger = zap.NewNop()
		return
	}
	m.logger = logger
}

// Begin 创建 pending Provider 并启动回环回调；重新登录在成功前保留旧账号。
func (m *OAuthManager) Begin(ctx context.Context, providerID string) (*CodexLogin, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, oauthError("oauth_unavailable", "应用正在退出，请稍后重试", false, nil)
	}
	if m.activeID != "" {
		return nil, oauthError("oauth_in_progress", "已有登录正在进行，请先完成或取消", false, nil)
	}
	for id, existing := range m.attempts {
		existing.mu.Lock()
		terminal := existing.login.Status != "authenticating" && existing.login.Status != "exchanging_token" && existing.login.Status != "syncing_models"
		existing.mu.Unlock()
		if terminal {
			delete(m.attempts, id)
		}
	}
	var previous *storage.Provider
	reauth := strings.TrimSpace(providerID) != ""
	if reauth {
		p, err := m.repo.Get(ctx, providerID)
		if err != nil {
			return nil, err
		}
		if p.Type != ProtocolOpenAICodex || p.AuthKind != AuthKindCodexOAuth {
			return nil, oauthError("oauth_invalid_provider", "该供应商不是 Codex 账户", false, nil)
		}
		if p.AuthStatus == "revoking" {
			return nil, oauthError("oauth_account_changed", "账户正在退出，请稍后重新登录", false, ErrOAuthRefreshRequired)
		}
		previous = p
		providerID = p.ID
	} else {
		providerID = uuid.NewString()
	}
	nextRevision := uuid.NewString()
	state, err := randomURLToken(32)
	if err != nil {
		return nil, oauthError("oauth_state_failed", "无法创建安全登录状态，请重试", true, err)
	}
	verifier, err := randomURLToken(32)
	if err != nil {
		return nil, oauthError("oauth_pkce_failed", "无法创建安全登录校验，请重试", true, err)
	}
	listener, redirectURI, err := listenCodexCallback(m.credentials.endpoints.CallbackPorts)
	if err != nil {
		if !reauth {
			_ = m.repo.Delete(context.Background(), providerID)
		}
		return nil, oauthError("oauth_callback_port_unavailable", "登录回调端口不可用，请关闭占用程序后重试", false, err)
	}
	if !reauth {
		p := &storage.Provider{ID: providerID, Type: ProtocolOpenAICodex, Name: "ChatGPT", BaseURL: m.credentials.endpoints.BackendBaseURL,
			ModelsJSON: "[]", Enabled: false, AuthKind: AuthKindCodexOAuth, AuthStatus: "pending", AuthRevision: nextRevision,
			AuthMetadataJSON: initialCodexMetadata(m.credentials.endpoints.ClientVersion)}
		if err := m.repo.Create(context.Background(), p); err != nil {
			_ = listener.Close()
			return nil, fmt.Errorf("create Codex provider: %w", err)
		}
	}
	attemptCtx, cancel := context.WithTimeout(m.ctx, codexOAuthTimeout)
	attempt := &oauthAttempt{login: CodexLogin{AttemptID: uuid.NewString(), Status: "authenticating",
		ExpiresAt: time.Now().Add(codexOAuthTimeout).UTC().Format(time.RFC3339)}, providerID: providerID,
		verifier: verifier, redirectURI: redirectURI, reauth: reauth, previous: previous, nextRevision: nextRevision, cancel: cancel, done: make(chan struct{})}
	attempt.login.AuthURL = m.authorizationURL(state, verifier, redirectURI, reauth)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.handleCallback(attempt, state, w, r)
	}), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	callbackCh := make(chan oauthCallback, 1)
	attempt.callbackCh = callbackCh
	go m.run(attemptCtx, attempt, server, listener, callbackCh)
	m.attempts[attempt.login.AttemptID] = attempt
	m.activeID = attempt.login.AttemptID
	m.logger.Info("provider.oauth.begin", zap.String("attempt_id", attempt.login.AttemptID), zap.String("provider_id", providerID))
	login := attempt.login
	return &login, nil
}

// Get 返回登录 attempt 当前状态；过期 attempt 会被动取消。
func (m *OAuthManager) Get(attemptID string) (*CodexLogin, error) {
	m.mu.Lock()
	attempt := m.attempts[attemptID]
	m.mu.Unlock()
	if attempt == nil {
		return nil, oauthError("oauth_attempt_not_found", "登录记录不存在或已结束", false, nil)
	}
	attempt.mu.Lock()
	login := attempt.login
	attempt.mu.Unlock()
	if login.Status == "authenticating" || login.Status == "exchanging_token" || login.Status == "syncing_models" {
		if expires, err := time.Parse(time.RFC3339, login.ExpiresAt); err == nil && time.Now().After(expires) {
			attempt.cancel()
		}
	}
	return &login, nil
}

// Cancel 取消登录；新登录清理 pending 行，重新登录保留旧账号。
func (m *OAuthManager) Cancel(attemptID string) error {
	m.mu.Lock()
	attempt := m.attempts[attemptID]
	m.mu.Unlock()
	if attempt == nil {
		return oauthError("oauth_attempt_not_found", "登录记录不存在或已结束", false, nil)
	}
	attempt.cancel()
	select {
	case <-attempt.done:
	case <-time.After(2 * time.Second):
	}
	return nil
}

// Close 取消全部在途登录并关闭回调监听器。
func (m *OAuthManager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	m.cancel()
	attempts := make([]*oauthAttempt, 0, len(m.attempts))
	for _, attempt := range m.attempts {
		attempts = append(attempts, attempt)
	}
	m.mu.Unlock()
	for _, attempt := range attempts {
		select {
		case <-attempt.done:
		case <-time.After(2 * time.Second):
		}
	}
}

// RefreshModels 手动同步当前账号模型目录，不发送推理请求。
func (m *OAuthManager) RefreshModels(ctx context.Context, providerID string) error {
	if _, err := m.credentials.SyncCodexModels(ctx, providerID); err != nil {
		return err
	}
	m.reloadRegistry(providerID)
	return nil
}

// Revoke 撤销官方授权并清理本地凭据；网络失败不阻塞本地退出。
func (m *OAuthManager) Revoke(ctx context.Context, providerID string) error {
	unlock := m.credentials.lockAuth(providerID)
	defer unlock()
	// 先取消同账户登录，再推进认证代次；迟到的网络响应不得重新写回凭据。
	m.mu.Lock()
	for _, attempt := range m.attempts {
		if attempt.providerID == providerID {
			attempt.cancel()
		}
	}
	m.mu.Unlock()
	p, err := m.repo.Get(ctx, providerID)
	if err != nil {
		return err
	}
	if p.Type != ProtocolOpenAICodex || p.AuthKind != AuthKindCodexOAuth {
		return oauthError("oauth_invalid_provider", "该供应商不是 Codex 账户", false, nil)
	}
	revokingRevision := uuid.NewString()
	if err := m.repo.UpdateAuth(ctx, providerID, authUpdateFromProvider(p, "revoking", revokingRevision, nil, false)); err != nil {
		return err
	}
	p.AuthRevision = revokingRevision
	m.reloadRegistry(providerID)
	revokeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := m.credentials.Revoke(revokeCtx, providerID); err != nil {
		return fmt.Errorf("清理本地登录凭据: %w", err)
	}
	newRevision := uuid.NewString()
	metadata := readCodexMetadata(p.AuthMetadataJSON)
	metadata.LastErrorCode = ""
	metadataJSON, _ := json.Marshal(metadata)
	if err := m.repo.UpdateAuth(ctx, providerID, storage.ProviderAuthUpdate{
		ExpectedAuthRevision: p.AuthRevision, AuthStatus: "revoked", AccountID: p.AccountID, AccountLabel: p.AccountLabel,
		AuthRevision: newRevision, AuthMetadataJSON: string(metadataJSON), ModelsJSON: p.ModelsJSON, Enabled: false,
	}); err != nil {
		return fmt.Errorf("完成账户退出: %w", err)
	}
	m.reloadRegistry(providerID)
	m.logger.Info("provider.oauth.revoke", zap.String("provider_id", providerID))
	return nil
}

// Recover 只恢复本地一致性，不主动刷新 token、拉取目录或调用模型。
func (m *OAuthManager) Recover(ctx context.Context) error {
	providers, err := m.repo.List(ctx)
	if err != nil {
		return err
	}
	for i := range providers {
		p := &providers[i]
		if p.Type != ProtocolOpenAICodex || p.AuthKind != AuthKindCodexOAuth {
			continue
		}
		if p.AuthStatus == "revoking" || p.AuthStatus == "revoked" {
			if err := m.credentials.Delete(ctx, p.ID); err != nil {
				return fmt.Errorf("恢复账户退出清理: %w", err)
			}
			revision := p.AuthRevision
			if p.AuthStatus == "revoking" {
				revision = uuid.NewString()
			}
			if err := m.repo.UpdateAuth(ctx, p.ID, authUpdateFromProvider(p, "revoked", revision, nil, false)); err != nil {
				return err
			}
			continue
		}
		if p.AuthStatus == "reauth_required" {
			if err := m.repo.UpdateAuth(ctx, p.ID, authUpdateFromProvider(p, "reauth_required", p.AuthRevision, p.CredentialExpiresAt, false)); err != nil {
				return err
			}
			continue
		}
		credential, loadErr := m.credentials.Load(ctx, p.ID)
		if loadErr != nil {
			status := "logged_out"
			if errors.Is(loadErr, ErrCredentialCorrupt) {
				status = "reauth_required"
			}
			if err := m.repo.UpdateAuth(ctx, p.ID, authUpdateFromProvider(p, status, p.AuthRevision, nil, false)); err != nil {
				return err
			}
			continue
		}
		status := "ready"
		enabled := p.Enabled
		if strings.TrimSpace(p.ModelsJSON) == "" || strings.TrimSpace(p.ModelsJSON) == "[]" {
			status, enabled = "catalog_required", false
		}
		revision := p.AuthRevision
		modelsJSON := p.ModelsJSON
		if credential.AuthRevision != "" && credential.AuthRevision != p.AuthRevision {
			revision = credential.AuthRevision
			status, enabled = "catalog_required", false
			modelsJSON = "[]"
		}
		if err := m.repo.UpdateAuth(ctx, p.ID, storage.ProviderAuthUpdate{
			ExpectedAuthRevision: p.AuthRevision, AuthStatus: status, AccountID: credential.AccountID, AccountLabel: credential.AccountLabel,
			AuthRevision: revision, CredentialExpiresAt: &credential.ExpiresAt, AuthMetadataJSON: m.credentials.metadataFor(p.ID, credential),
			ModelsJSON: modelsJSON, Enabled: enabled,
		}); err != nil {
			return err
		}
	}
	if m.registry != nil {
		return m.registry.Reload(ctx)
	}
	return nil
}

func (m *OAuthManager) run(ctx context.Context, attempt *oauthAttempt, server *http.Server, listener net.Listener, callbackCh <-chan oauthCallback) {
	defer close(attempt.done)
	defer func() {
		_ = server.Close()
		_ = listener.Close()
		m.mu.Lock()
		if m.activeID == attempt.login.AttemptID {
			m.activeID = ""
		}
		m.mu.Unlock()
	}()
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.Serve(listener) }()
	var callback oauthCallback
	select {
	case <-ctx.Done():
		m.finishAttempt(attempt, "cancelled", "oauth_cancelled", "登录已取消", true)
		m.cleanupFailedLogin(attempt)
		return
	case callback = <-callbackCh:
	}
	if callback.errorCode != "" {
		code := "oauth_denied"
		message := "登录未获授权，请重试"
		switch callback.errorCode {
		case "access_denied":
			code, message = "oauth_cancelled", "登录已取消"
		case "state_mismatch":
			code, message = "oauth_state_mismatch", "登录状态校验失败，请重新登录"
		}
		m.finishAttempt(attempt, "failed", code, message, false)
		m.cleanupFailedLogin(attempt)
		return
	}
	if callback.code == "" {
		m.finishAttempt(attempt, "failed", "oauth_token_exchange_failed", "登录回调缺少授权码，请重新登录", false)
		return
	}
	m.setAttemptStatus(attempt, "exchanging_token", "", "")
	credential, err := m.exchangeCode(ctx, attempt, callback.code)
	if err != nil {
		code, message := "oauth_token_exchange_failed", "登录授权交换失败，请重新登录"
		if errors.Is(err, ErrOAuthAccountUnsupported) {
			code, message = "oauth_account_unsupported", "暂不支持该 ChatGPT 账户类型"
		}
		m.finishAttempt(attempt, "failed", code, message, false)
		m.cleanupFailedLogin(attempt)
		return
	}
	if err := m.commitLogin(ctx, attempt, credential); err != nil {
		m.logCredentialSaveFailure(attempt, err)
		m.finishAttempt(attempt, "failed", "oauth_credential_save_failed", "登录状态保存失败，请重新登录", false)
		m.cleanupFailedLogin(attempt)
		return
	}
	m.reloadRegistry(attempt.providerID)
	m.setAttemptStatus(attempt, "syncing_models", "", "")
	if _, err := m.credentials.SyncCodexModels(ctx, attempt.providerID); err != nil {
		m.finishAttempt(attempt, "failed", "oauth_catalog_failed", "登录成功，但账号模型列表同步失败，请稍后重试", true)
		m.reloadRegistry(attempt.providerID)
		return
	}
	m.setAttemptStatus(attempt, "ready", "", "")
	m.reloadRegistry(attempt.providerID)
	m.logger.Info("provider.oauth.complete", zap.String("attempt_id", attempt.login.AttemptID), zap.String("provider_id", attempt.providerID))
}

func (m *OAuthManager) handleCallback(attempt *oauthAttempt, state string, w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != http.MethodGet || r.URL.Path != codexCallbackPath {
		http.NotFound(w, r)
		return
	}
	if !attempt.claimed.CompareAndSwap(false, true) {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, "登录回调已处理")
		return
	}
	query := r.URL.Query()
	callbackState := query.Get("state")
	if subtle.ConstantTimeCompare([]byte(callbackState), []byte(state)) != 1 {
		attempt.callbackCh <- oauthCallback{errorCode: "state_mismatch"}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "登录状态校验失败，请返回 walle 重新登录")
		return
	}
	if providerError := query.Get("error"); providerError != "" {
		attempt.callbackCh <- oauthCallback{errorCode: providerError, description: query.Get("error_description")}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "登录未完成，请返回 walle 重试")
		return
	}
	code := query.Get("code")
	if code == "" {
		attempt.callbackCh <- oauthCallback{errorCode: "missing_code"}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "登录回调缺少授权码，请返回 walle 重试")
		return
	}
	attempt.callbackCh <- oauthCallback{code: code}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, "<!doctype html><html><head><meta charset=\"utf-8\"><title>walle 登录</title></head><body><p>登录已完成，请返回 walle。</p></body></html>")
}

func (m *OAuthManager) exchangeCode(ctx context.Context, attempt *oauthAttempt, code string) (*OAuthCredential, error) {
	form := url.Values{"grant_type": {"authorization_code"}, "client_id": {m.credentials.endpoints.ClientID},
		"code": {code}, "redirect_uri": {attempt.redirectURI}, "code_verifier": {attempt.verifier}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(m.credentials.endpoints.Issuer, "/")+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := m.credentials.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxOAuthResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxOAuthResponseBytes {
		return nil, errors.New("token response too large")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("token endpoint status %d", resp.StatusCode)
	}
	var token struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &token); err != nil {
		return nil, err
	}
	if token.AccessToken == "" || token.RefreshToken == "" || token.IDToken == "" {
		return nil, errors.New("incomplete token response")
	}
	claims, err := parseCodexJWT(token.IDToken)
	if err != nil {
		return nil, err
	}
	if claims.FedRAMP {
		return nil, ErrOAuthAccountUnsupported
	}
	if claims.AccountID == "" {
		return nil, errors.New("missing chatgpt account id")
	}
	expiresAt, err := tokenExpiry(token.AccessToken, token.ExpiresIn)
	if err != nil {
		return nil, err
	}
	credential := &OAuthCredential{Version: codexCredentialVersion, Kind: AuthKindCodexOAuth, AccessToken: token.AccessToken,
		RefreshToken: token.RefreshToken, ExpiresAt: expiresAt, AccountID: claims.AccountID, AuthRevision: attempt.nextRevision,
		TokenRevision: 1, AccountLabel: claims.AccountLabel, PlanType: claims.PlanType, UserID: claims.UserID}
	return credential, nil
}

func (m *OAuthManager) commitLogin(ctx context.Context, attempt *oauthAttempt, credential *OAuthCredential) error {
	unlock := m.credentials.lockAuth(attempt.providerID)
	defer unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := m.repo.Get(ctx, attempt.providerID)
	if err != nil {
		return err
	}
	expectedRevision := attempt.nextRevision
	if attempt.reauth {
		expectedRevision = attempt.previous.AuthRevision
	}
	if p.AuthRevision != expectedRevision || p.AuthStatus == "revoking" {
		return storage.ErrProviderAuthRevision
	}
	// Keychain 与 SQLite 不能共用事务。写入失败时保留旧值；后续数据库失败则恢复旧凭据，
	// 避免恢复流程把未提交的新账号误当成有效授权。
	previous, loadErr := m.credentials.Load(ctx, attempt.providerID)
	if loadErr != nil && !errors.Is(loadErr, ErrCredentialNotFound) && !errors.Is(loadErr, ErrCredentialCorrupt) {
		return loadErr
	}
	if err := m.credentials.Save(ctx, attempt.providerID, credential); err != nil {
		return err
	}
	if err := m.persistCatalogRequired(ctx, attempt, credential, p); err != nil {
		var rollbackErr error
		if previous != nil {
			rollbackErr = m.credentials.Save(context.Background(), attempt.providerID, previous)
		} else {
			rollbackErr = m.credentials.Delete(context.Background(), attempt.providerID)
		}
		if rollbackErr != nil {
			m.logCredentialSaveFailure(attempt, rollbackErr)
		}
		return err
	}
	return nil
}

func (m *OAuthManager) persistCatalogRequired(ctx context.Context, attempt *oauthAttempt, credential *OAuthCredential, p *storage.Provider) error {
	metadata := readCodexMetadata(p.AuthMetadataJSON)
	metadata.PlanType = credential.PlanType
	metadata.UserID = credential.UserID
	metadata.ProtocolClientVersion = m.credentials.endpoints.ClientVersion
	metadata.LastErrorCode = ""
	metadataJSON, _ := json.Marshal(metadata)
	modelsJSON := "[]"
	if attempt.reauth && attempt.previous != nil && attempt.previous.AccountID == credential.AccountID {
		modelsJSON = attempt.previous.ModelsJSON
	}
	return m.repo.UpdateAuth(ctx, attempt.providerID, storage.ProviderAuthUpdate{
		ExpectedAuthRevision: p.AuthRevision, AuthStatus: "catalog_required", AccountID: credential.AccountID, AccountLabel: credential.AccountLabel,
		AuthRevision: credential.AuthRevision, CredentialExpiresAt: &credential.ExpiresAt, AuthMetadataJSON: string(metadataJSON),
		ModelsJSON: modelsJSON, Enabled: false,
	})
}

func (m *OAuthManager) cleanupFailedLogin(attempt *oauthAttempt) {
	if attempt.reauth {
		return
	}
	_ = m.credentials.Delete(context.Background(), attempt.providerID)
	_ = m.repo.Delete(context.Background(), attempt.providerID)
}

func (m *OAuthManager) logCredentialSaveFailure(attempt *oauthAttempt, err error) {
	fields := []zap.Field{
		zap.String("attempt_id", attempt.login.AttemptID),
		zap.String("provider_id", attempt.providerID),
		zap.String("error_type", fmt.Sprintf("%T", err)),
		zap.String("cause_kind", "keyring"),
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		fields = append(fields, zap.Int("errno", int(errno)))
	}
	m.logger.Warn("provider.oauth.credential_save_failed", fields...)
}

func (m *OAuthManager) finishAttempt(attempt *oauthAttempt, status, code, message string, retryable bool) {
	attempt.mu.Lock()
	attempt.login.Status = status
	attempt.login.ErrorCode = code
	attempt.login.Message = message
	attempt.mu.Unlock()
	if retryable {
		m.logger.Warn("provider.oauth.failed", zap.String("attempt_id", attempt.login.AttemptID), zap.String("provider_id", attempt.providerID), zap.String("error_code", code))
	}
}

func (m *OAuthManager) setAttemptStatus(attempt *oauthAttempt, status, code, message string) {
	attempt.mu.Lock()
	attempt.login.Status = status
	attempt.login.ErrorCode = code
	attempt.login.Message = message
	attempt.mu.Unlock()
}

func (m *OAuthManager) authorizationURL(state, verifier, redirectURI string, reauth bool) string {
	hash := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(hash[:])
	values := url.Values{
		"client_id":                  {m.credentials.endpoints.ClientID},
		"response_type":              {"code"},
		"redirect_uri":               {redirectURI},
		"scope":                      {"openid profile email offline_access api.connectors.read api.connectors.invoke"},
		"state":                      {state},
		"code_challenge":             {challenge},
		"code_challenge_method":      {"S256"},
		"id_token_add_organizations": {"true"},
		"codex_cli_simplified_flow":  {"true"},
		"originator":                 {"codex_cli_rs"},
	}
	if reauth {
		values.Set("prompt", "select_account")
	}
	return strings.TrimRight(m.credentials.endpoints.Issuer, "/") + "/oauth/authorize?" + values.Encode()
}

func listenCodexCallback(ports []int) (net.Listener, string, error) {
	var lastErr error
	for _, port := range ports {
		listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			actual := listener.Addr().(*net.TCPAddr).Port
			return listener, fmt.Sprintf("http://127.0.0.1:%d%s", actual, codexCallbackPath), nil
		}
		lastErr = err
	}
	return nil, "", lastErr
}

func randomURLToken(bytesCount int) (string, error) {
	if bytesCount < 32 {
		bytesCount = 32
	}
	raw := make([]byte, bytesCount)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func initialCodexMetadata(clientVersion string) string {
	raw, _ := json.Marshal(CodexAccountMetadata{ProtocolClientVersion: clientVersion})
	return string(raw)
}

func authUpdateFromProvider(p *storage.Provider, status, revision string, expiresAt *time.Time, enabled bool) storage.ProviderAuthUpdate {
	return storage.ProviderAuthUpdate{ExpectedAuthRevision: p.AuthRevision, AuthStatus: status, AccountID: p.AccountID,
		AccountLabel: p.AccountLabel, AuthRevision: revision, CredentialExpiresAt: expiresAt, AuthMetadataJSON: p.AuthMetadataJSON,
		ModelsJSON: p.ModelsJSON, Enabled: enabled}
}

func (m *OAuthManager) reloadRegistry(providerID string) {
	if m.registry != nil {
		m.registry.Invalidate(providerID)
		if err := m.registry.Reload(context.Background()); err != nil {
			m.logger.Warn("provider.oauth.registry_reload_failed", zap.String("provider_id", providerID), zap.String("error_type", fmt.Sprintf("%T", err)))
		}
	}
	if m.onChanged != nil {
		m.onChanged()
	}
}
