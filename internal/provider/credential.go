package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/secret"
	"walle-agent/internal/storage"
)

const (
	// AuthKindAPIKey 表示传统 API Key 认证。
	AuthKindAPIKey = "api_key"
	// AuthKindCodexOAuth 表示 ChatGPT 订阅账户 OAuth 认证。
	AuthKindCodexOAuth = "openai-codex-oauth"

	// ProtocolOpenAICompatible 表示 OpenAI Chat Completions 兼容协议。
	ProtocolOpenAICompatible = "openai-compatible"
	// ProtocolOpenAICodex 表示 Codex 账户专用 Responses 协议。
	ProtocolOpenAICodex = "openai-codex"

	codexCredentialVersion = 1
	codexRefreshWindow     = 5 * time.Minute
	maxOAuthResponseBytes  = 1 << 20
)

var (
	// ErrCredentialNotFound 表示 Keychain 中没有凭据。
	ErrCredentialNotFound = errors.New("未找到模型账户凭据")
	// ErrCredentialCorrupt 表示凭据格式损坏或版本不受支持。
	ErrCredentialCorrupt = errors.New("模型账户凭据格式损坏或版本不受支持")
	// ErrOAuthRefreshRequired 表示 refresh token 已永久失效，需要重新登录。
	ErrOAuthRefreshRequired = errors.New("登录已失效，请重新授权")
	// ErrOAuthAccountMismatch 表示刷新或登录返回了不同账号。
	ErrOAuthAccountMismatch = errors.New("登录账号已变化，请重新授权")
	// ErrOAuthAccountUnsupported 表示账号类型不在当前支持范围内。
	ErrOAuthAccountUnsupported = errors.New("暂不支持该 ChatGPT 账户类型")
)

// OAuthError 是设置页可见的安全错误，不携带 token 或原始上游正文。
type OAuthError struct {
	Code      string
	Message   string
	Retryable bool
	Err       error
}

func (e *OAuthError) Error() string { return e.Message }
func (e *OAuthError) Unwrap() error { return e.Err }

func oauthError(code, message string, retryable bool, cause error) error {
	return &OAuthError{Code: code, Message: message, Retryable: retryable, Err: cause}
}

// OAuthCredential 是 Keychain 中的版本化凭据；JSON 字段绝不进入 DTO、日志或事件。
type OAuthCredential struct {
	Version       int       `json:"version"`
	Kind          string    `json:"kind"`
	AccessToken   string    `json:"accessToken"`
	RefreshToken  string    `json:"refreshToken"`
	ExpiresAt     time.Time `json:"expiresAt"`
	AccountID     string    `json:"accountId"`
	AuthRevision  string    `json:"authRevision"`
	TokenRevision int       `json:"tokenRevision"`
	AccountLabel  string    `json:"accountLabel,omitempty"`
	PlanType      string    `json:"planType,omitempty"`
	UserID        string    `json:"userId,omitempty"`
}

// CodexAccountMetadata 仅保存可公开展示的非秘密账号与目录状态。
type CodexAccountMetadata struct {
	PlanType              string `json:"planType,omitempty"`
	UserID                string `json:"userId,omitempty"`
	CatalogETag           string `json:"catalogEtag,omitempty"`
	CatalogSyncedAt       string `json:"catalogSyncedAt,omitempty"`
	ProtocolClientVersion string `json:"protocolClientVersion,omitempty"`
	LastErrorCode         string `json:"lastErrorCode,omitempty"`
}

// CodexEndpoints 固定官方协议基线；测试可注入 loopback mock，生产 UI 不能修改。
type CodexEndpoints struct {
	Issuer         string
	BackendBaseURL string
	ClientID       string
	ClientVersion  string
	HTTPClient     *http.Client
	CallbackPorts  []int
}

// DefaultCodexEndpoints 返回 Codex CLI 0.180.0 的官方协议基线。
func DefaultCodexEndpoints() CodexEndpoints {
	return CodexEndpoints{
		Issuer:         "https://auth.openai.com",
		BackendBaseURL: "https://chatgpt.com/backend-api/codex",
		ClientID:       "app_EMoamEEZ73f0CkXaXp7hrann",
		ClientVersion:  "0.180.0",
		CallbackPorts:  []int{1455, 1457},
	}
}

// CodexOption 允许应用装配和测试注入协议依赖。
type CodexOption func(*CodexEndpoints)

// WithCodexEndpoints 替换完整协议基线，仅用于应用装配或测试。
func WithCodexEndpoints(endpoints CodexEndpoints) CodexOption {
	return func(target *CodexEndpoints) { *target = endpoints }
}

// CredentialManager 管理版本化 OAuth 凭据、单飞刷新与官方 token 端点。
type CredentialManager struct {
	repo          *storage.ProviderRepo
	endpoints     CodexEndpoints
	http          *http.Client
	refreshMu     sync.Map // providerID -> *sync.Mutex，串行化网络刷新
	authMu        sync.Map // providerID -> *sync.Mutex，串行化凭据提交与账户撤销
	onAuthChanged func(string)
}

// NewCredentialManager 创建凭据管理器；旧 API Key 字符串不会被解释为 OAuth。
func NewCredentialManager(repo *storage.ProviderRepo, opts ...CodexOption) *CredentialManager {
	endpoints := DefaultCodexEndpoints()
	for _, opt := range opts {
		if opt != nil {
			opt(&endpoints)
		}
	}
	if endpoints.Issuer == "" {
		endpoints.Issuer = "https://auth.openai.com"
	}
	if endpoints.BackendBaseURL == "" {
		endpoints.BackendBaseURL = "https://chatgpt.com/backend-api/codex"
	}
	if endpoints.ClientID == "" {
		endpoints.ClientID = "app_EMoamEEZ73f0CkXaXp7hrann"
	}
	if endpoints.ClientVersion == "" {
		endpoints.ClientVersion = "0.180.0"
	}
	if len(endpoints.CallbackPorts) == 0 {
		endpoints.CallbackPorts = []int{1455, 1457}
	}
	client := endpoints.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	if client.CheckRedirect == nil {
		clientCopy := *client
		clientCopy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &clientCopy
	}
	return &CredentialManager{repo: repo, endpoints: endpoints, http: client}
}

// Endpoints 返回当前协议基线副本，供 OAuth 与 Responses 共享。
func (m *CredentialManager) Endpoints() CodexEndpoints {
	endpoints := m.endpoints
	endpoints.CallbackPorts = append([]int(nil), m.endpoints.CallbackPorts...)
	return endpoints
}

// Load 读取并校验 OAuth 凭据；原始 API Key 会返回 ErrCredentialCorrupt。
func (m *CredentialManager) Load(_ context.Context, providerID string) (*OAuthCredential, error) {
	raw, err := secret.GetProviderKey(providerID)
	if err != nil {
		return nil, fmt.Errorf("读取账户凭据: %w", err)
	}
	if strings.TrimSpace(raw) == "" {
		return nil, ErrCredentialNotFound
	}
	if !strings.HasPrefix(strings.TrimSpace(raw), "{") {
		return nil, ErrCredentialCorrupt
	}
	var credential OAuthCredential
	if err := json.Unmarshal([]byte(raw), &credential); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCredentialCorrupt, err)
	}
	if credential.Version != codexCredentialVersion || credential.Kind != AuthKindCodexOAuth ||
		credential.AccessToken == "" || credential.RefreshToken == "" || credential.AccountID == "" ||
		credential.AuthRevision == "" || credential.ExpiresAt.IsZero() {
		return nil, ErrCredentialCorrupt
	}
	return &credential, nil
}

// Save 校验并写入版本化 OAuth JSON。
func (m *CredentialManager) Save(_ context.Context, providerID string, credential *OAuthCredential) error {
	if credential == nil || providerID == "" {
		return ErrCredentialCorrupt
	}
	credential.Version = codexCredentialVersion
	credential.Kind = AuthKindCodexOAuth
	if credential.AccessToken == "" || credential.RefreshToken == "" || credential.AccountID == "" || credential.AuthRevision == "" || credential.ExpiresAt.IsZero() {
		return ErrCredentialCorrupt
	}
	raw, err := json.Marshal(credential)
	if err != nil {
		return fmt.Errorf("序列化账户凭据: %w", err)
	}
	if err := secret.SetProviderKey(providerID, string(raw)); err != nil {
		return fmt.Errorf("保存账户凭据: %w", err)
	}
	return nil
}

// Delete 删除 Keychain 凭据，不存在时视为已清理。
func (m *CredentialManager) Delete(_ context.Context, providerID string) error {
	if err := secret.DeleteProviderKey(providerID); err != nil {
		return fmt.Errorf("删除账户凭据: %w", err)
	}
	return nil
}

// lockAuth 只保护本地认证状态提交；网络刷新在锁外执行，退出无需等待迟到的刷新响应。
func (m *CredentialManager) lockAuth(providerID string) func() {
	value, _ := m.authMu.LoadOrStore(providerID, &sync.Mutex{})
	lock := value.(*sync.Mutex)
	lock.Lock()
	return lock.Unlock
}

func (m *CredentialManager) validateAuth(ctx context.Context, providerID, revision string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.repo == nil {
		return nil
	}
	p, err := m.repo.Get(ctx, providerID)
	if err != nil {
		return err
	}
	if p.AuthRevision != revision || p.AuthKind != AuthKindCodexOAuth ||
		(p.AuthStatus != "ready" && p.AuthStatus != "catalog_required") {
		return ErrOAuthRefreshRequired
	}
	return nil
}

func (m *CredentialManager) loadCurrent(ctx context.Context, providerID string) (*OAuthCredential, error) {
	unlock := m.lockAuth(providerID)
	defer unlock()
	credential, err := m.Load(ctx, providerID)
	if err != nil {
		return nil, err
	}
	if err := m.validateAuth(ctx, providerID, credential.AuthRevision); err != nil {
		return nil, err
	}
	return credential, nil
}

// EnsureFresh 在到期前五分钟刷新；force 用于 401 恢复，同一 Provider 的刷新是单飞的。
func (m *CredentialManager) EnsureFresh(ctx context.Context, providerID string, force bool) (*OAuthCredential, error) {
	credential, err := m.loadCurrent(ctx, providerID)
	if err != nil {
		return nil, err
	}
	if !force && time.Until(credential.ExpiresAt) > codexRefreshWindow {
		return credential, nil
	}
	initialRevision := credential.TokenRevision
	initialAuthRevision := credential.AuthRevision
	lockValue, _ := m.refreshMu.LoadOrStore(providerID, &sync.Mutex{})
	lock := lockValue.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()
	credential, err = m.loadCurrent(ctx, providerID)
	if err != nil {
		return nil, err
	}
	if credential.AuthRevision != initialAuthRevision {
		return nil, ErrOAuthAccountMismatch
	}
	if !force && time.Until(credential.ExpiresAt) > codexRefreshWindow {
		return credential, nil
	}
	if force && credential.TokenRevision != initialRevision {
		return credential, nil
	}
	refreshed, err := m.refresh(ctx, credential)
	if err != nil {
		if errors.Is(err, ErrOAuthRefreshRequired) || errors.Is(err, ErrOAuthAccountMismatch) {
			if m.markReauthRequired(providerID, credential) && m.onAuthChanged != nil {
				m.onAuthChanged(providerID)
			}
		}
		return nil, err
	}
	unlock := m.lockAuth(providerID)
	defer unlock()
	if err := m.validateAuth(ctx, providerID, refreshed.AuthRevision); err != nil {
		return nil, err
	}
	if err := m.Save(ctx, providerID, refreshed); err != nil {
		return nil, err
	}
	if m.repo != nil {
		metadata := m.metadataFor(providerID, refreshed)
		if err := m.repo.UpdateCredentialMetadata(ctx, providerID, refreshed.AuthRevision, "ready", &refreshed.ExpiresAt, metadata); err != nil {
			return nil, fmt.Errorf("更新账户过期状态: %w", err)
		}
	}
	return refreshed, nil
}

func (m *CredentialManager) refresh(ctx context.Context, credential *OAuthCredential) (*OAuthCredential, error) {
	body, err := json.Marshal(map[string]string{
		"grant_type":    "refresh_token",
		"client_id":     m.endpoints.ClientID,
		"refresh_token": credential.RefreshToken,
	})
	if err != nil {
		return nil, fmt.Errorf("构造刷新请求: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(m.endpoints.Issuer, "/")+"/oauth/token", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("构造刷新请求: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := m.http.Do(req)
	if err != nil {
		return nil, oauthError("oauth_refresh_failed", "登录状态刷新失败，请稍后重试", true, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxOAuthResponseBytes+1))
	if err != nil {
		return nil, oauthError("oauth_refresh_failed", "登录状态刷新失败，请稍后重试", true, err)
	}
	if len(raw) > maxOAuthResponseBytes {
		return nil, oauthError("oauth_refresh_failed", "登录状态刷新失败，请重新授权", false, errors.New("token response too large"))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		code := tokenErrorCode(raw)
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusBadRequest && permanentRefreshCode(code) {
			return nil, oauthError("oauth_refresh_required", "登录已失效，请重新授权", false, ErrOAuthRefreshRequired)
		}
		return nil, oauthError("oauth_refresh_failed", "登录状态刷新失败，请稍后重试", true, fmt.Errorf("token endpoint status %d", resp.StatusCode))
	}
	var token struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &token); err != nil || token.AccessToken == "" {
		return nil, oauthError("oauth_refresh_failed", "登录状态刷新失败，请重新授权", false, errors.New("invalid token response"))
	}
	expiresAt, err := tokenExpiry(token.AccessToken, token.ExpiresIn)
	if err != nil {
		return nil, oauthError("oauth_refresh_failed", "无法确认登录有效期，请重新授权", false, err)
	}
	next := *credential
	next.AccessToken = token.AccessToken
	next.ExpiresAt = expiresAt
	next.TokenRevision++
	if token.RefreshToken != "" {
		next.RefreshToken = token.RefreshToken
	}
	if token.IDToken != "" {
		claims, err := parseCodexJWT(token.IDToken)
		if err != nil {
			return nil, oauthError("oauth_refresh_failed", "无法验证刷新后的账号，请重新授权", false, err)
		}
		if claims.AccountID != "" && claims.AccountID != credential.AccountID {
			return nil, oauthError("oauth_account_mismatch", "登录账号已变化，请重新授权", false, ErrOAuthAccountMismatch)
		}
		applyClaims(&next, claims)
	}
	return &next, nil
}

// Revoke best-effort 撤销 refresh token，然后始终删除本地凭据。
func (m *CredentialManager) Revoke(ctx context.Context, providerID string) error {
	credential, loadErr := m.Load(ctx, providerID)
	if loadErr == nil {
		body, _ := json.Marshal(map[string]string{
			"token":           credential.RefreshToken,
			"token_type_hint": "refresh_token",
			"client_id":       m.endpoints.ClientID,
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(m.endpoints.Issuer, "/")+"/oauth/revoke", bytes.NewReader(body))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			client := *m.http
			client.Timeout = 10 * time.Second
			if resp, err := client.Do(req); err == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxOAuthResponseBytes))
				_ = resp.Body.Close()
			}
		}
	}
	return m.Delete(ctx, providerID)
}

func (m *CredentialManager) markReauthRequired(providerID string, credential *OAuthCredential) bool {
	unlock := m.lockAuth(providerID)
	defer unlock()
	if m.repo == nil || m.validateAuth(context.Background(), providerID, credential.AuthRevision) != nil {
		return false
	}
	p, err := m.repo.Get(context.Background(), providerID)
	if err != nil {
		return false
	}
	metadata := readCodexMetadata(m.metadataFor(providerID, credential))
	metadata.LastErrorCode = "oauth_refresh_required"
	raw, _ := json.Marshal(metadata)
	update := authUpdateFromProvider(p, "reauth_required", credential.AuthRevision, &credential.ExpiresAt, false)
	update.AuthMetadataJSON = string(raw)
	return m.repo.UpdateAuth(context.Background(), providerID, update) == nil
}

func (m *CredentialManager) metadataFor(providerID string, credential *OAuthCredential) string {
	metadata := CodexAccountMetadata{ProtocolClientVersion: m.endpoints.ClientVersion}
	if m.repo != nil {
		if p, err := m.repo.Get(context.Background(), providerID); err == nil && p.AuthMetadataJSON != "" {
			_ = json.Unmarshal([]byte(p.AuthMetadataJSON), &metadata)
		}
	}
	if credential.PlanType != "" {
		metadata.PlanType = credential.PlanType
	}
	if credential.UserID != "" {
		metadata.UserID = credential.UserID
	}
	metadata.ProtocolClientVersion = m.endpoints.ClientVersion
	metadata.LastErrorCode = ""
	raw, _ := json.Marshal(metadata)
	return string(raw)
}

// HasOAuthCredential 只检查凭据存在与可解析，不返回秘密内容。
func HasOAuthCredential(providerID string) bool {
	manager := NewCredentialManager(nil)
	_, err := manager.Load(context.Background(), providerID)
	return err == nil
}

func tokenErrorCode(raw []byte) string {
	var value struct {
		Error json.RawMessage `json:"error"`
		Code  string          `json:"code"`
	}
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	if value.Code != "" {
		return value.Code
	}
	var code string
	if json.Unmarshal(value.Error, &code) == nil {
		return code
	}
	var object struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(value.Error, &object) == nil {
		return object.Code
	}
	return ""
}

func permanentRefreshCode(code string) bool {
	switch strings.ToLower(code) {
	case "invalid_grant", "refresh_token_expired", "refresh_token_reused", "refresh_token_invalidated", "refresh_token_invalid":
		return true
	default:
		return false
	}
}

func tokenExpiry(accessToken string, expiresIn int64) (time.Time, error) {
	if expiresAt, err := parseJWTExpiry(accessToken); err == nil {
		return expiresAt, nil
	}
	if expiresIn > 0 {
		return time.Now().UTC().Add(time.Duration(expiresIn) * time.Second), nil
	}
	return time.Time{}, errors.New("token expiry missing")
}

type codexJWTClaims struct {
	ExpiresAt    time.Time
	AccountID    string
	UserID       string
	AccountLabel string
	PlanType     string
	FedRAMP      bool
}

func parseJWTExpiry(token string) (time.Time, error) {
	claims, err := decodeCodexJWT(token)
	if err != nil {
		return time.Time{}, err
	}
	if claims.ExpiresAt.IsZero() {
		return time.Time{}, errors.New("jwt exp missing")
	}
	return claims.ExpiresAt, nil
}

func parseCodexJWT(token string) (codexJWTClaims, error) {
	claims, err := decodeCodexJWT(token)
	if err != nil {
		return codexJWTClaims{}, err
	}
	return claims, nil
}

func decodeCodexJWT(token string) (codexJWTClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[1] == "" {
		return codexJWTClaims{}, errors.New("invalid jwt")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return codexJWTClaims{}, fmt.Errorf("decode jwt: %w", err)
	}
	var value struct {
		Exp              int64  `json:"exp"`
		Email            string `json:"email"`
		ChatGPTAccountID string `json:"chatgpt_account_id"`
		ChatGPTUserID    string `json:"chatgpt_user_id"`
		ChatGPTPlanType  string `json:"chatgpt_plan_type"`
		FedRAMP          bool   `json:"chatgpt_account_is_fedramp"`
		Profile          struct {
			Email string `json:"email"`
		} `json:"https://api.openai.com/profile"`
		Auth *struct {
			ChatGPTAccountID string `json:"chatgpt_account_id"`
			ChatGPTUserID    string `json:"chatgpt_user_id"`
			UserID           string `json:"user_id"`
			ChatGPTPlanType  string `json:"chatgpt_plan_type"`
			FedRAMP          bool   `json:"chatgpt_account_is_fedramp"`
		} `json:"https://api.openai.com/auth"`
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return codexJWTClaims{}, fmt.Errorf("parse jwt: %w", err)
	}
	claims := codexJWTClaims{AccountID: value.ChatGPTAccountID, UserID: value.ChatGPTUserID,
		AccountLabel: value.Email, PlanType: value.ChatGPTPlanType, FedRAMP: value.FedRAMP}
	if value.Exp > 0 {
		claims.ExpiresAt = time.Unix(value.Exp, 0).UTC()
	}
	if value.Profile.Email != "" {
		claims.AccountLabel = value.Profile.Email
	}
	if value.Auth != nil {
		if value.Auth.ChatGPTAccountID != "" {
			claims.AccountID = value.Auth.ChatGPTAccountID
		}
		if value.Auth.ChatGPTUserID != "" {
			claims.UserID = value.Auth.ChatGPTUserID
		} else if value.Auth.UserID != "" {
			claims.UserID = value.Auth.UserID
		}
		if value.Auth.ChatGPTPlanType != "" {
			claims.PlanType = value.Auth.ChatGPTPlanType
		}
		claims.FedRAMP = claims.FedRAMP || value.Auth.FedRAMP
	}
	return claims, nil
}

func applyClaims(credential *OAuthCredential, claims codexJWTClaims) {
	if claims.AccountLabel != "" {
		credential.AccountLabel = claims.AccountLabel
	}
	if claims.PlanType != "" {
		credential.PlanType = claims.PlanType
	}
	if claims.UserID != "" {
		credential.UserID = claims.UserID
	}
}
