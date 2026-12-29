package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"walle-agent/internal/secret"
	"walle-agent/internal/storage"

	openaicomponent "github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/components/model"
)

// ErrFullAccessEndpointChanged 表示已确认的模型端点、配置或凭据修订发生变化。
var ErrFullAccessEndpointChanged = errors.New("完全访问的模型端点或配置状态已变化")

// FullAccessModelSnapshot pins the configured endpoint, reasoning settings and credential revision.
// Credentials and the full endpoint stay in memory.
type FullAccessModelSnapshot struct {
	Endpoint, Revision, Effort        string
	AccountID, AuthRevision, Protocol string
	provider                          storage.Provider
	modelID                           string
	origin                            string
	registryRevision                  uint64
	keyDigest                         [sha256.Size]byte
}

// SnapshotFullAccessModel reads the exact configured model without making a request.
func (r *Registry) SnapshotFullAccessModel(ctx context.Context, providerID, modelID, requestedEffort string) (*FullAccessModelSnapshot, error) {
	r.mu.RLock()
	revision := r.revision
	cached := r.models[providerID]
	r.mu.RUnlock()
	p, err := r.repo.Get(ctx, providerID)
	if err != nil {
		return nil, fmt.Errorf("读取完全访问模型配置失败: %w", err)
	}
	if cached == nil || !p.Enabled || !sameFullAccessProvider(p, cached) {
		return nil, ErrFullAccessEndpointChanged
	}
	u, err := url.Parse(p.BaseURL)
	if err != nil || u == nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("完全访问需要可核验的 HTTP(S) 模型端点")
	}
	effort, err := r.ResolveReasoningEffort(providerID, modelID, requestedEffort)
	if err != nil {
		return nil, err
	}
	protocol := p.Type
	if protocol == "" {
		protocol = ProtocolOpenAICompatible
	}
	var keyDigest [sha256.Size]byte
	if protocol == ProtocolOpenAICodex {
		credential, err := r.credentials.Load(ctx, providerID)
		if err != nil || credential.AccountID != p.AccountID || credential.AuthRevision != p.AuthRevision {
			return nil, errors.New("无法读取完全访问所选模型的登录凭据")
		}
	} else {
		key, err := secret.GetProviderKey(providerID)
		if err != nil || (key == "" && p.BaseURL != "http://localhost:11434/v1") {
			return nil, errors.New("无法读取完全访问所选模型的凭据")
		}
		keyDigest = sha256.Sum256([]byte(key))
	}
	encoded, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(encoded)
	origin := u.Scheme + "://" + u.Host
	snapshot := &FullAccessModelSnapshot{
		Endpoint: displayFullAccessEndpoint(origin, u.EscapedPath(), digest), Revision: hex.EncodeToString(digest[:]), Effort: effort,
		AccountID: p.AccountID, AuthRevision: p.AuthRevision, Protocol: protocol,
		provider: *p, modelID: modelID, origin: origin, registryRevision: revision, keyDigest: keyDigest,
	}
	if err := r.ValidateFullAccessModel(ctx, snapshot); err != nil {
		return nil, err
	}
	return snapshot, nil
}

// ValidateFullAccessModel checks both durable provider configuration and the active credential.
func (r *Registry) ValidateFullAccessModel(ctx context.Context, snapshot *FullAccessModelSnapshot) error {
	if snapshot == nil {
		return ErrFullAccessEndpointChanged
	}
	r.mu.RLock()
	stable := r.revision == snapshot.registryRevision
	r.mu.RUnlock()
	if !stable {
		return ErrFullAccessEndpointChanged
	}
	p, err := r.repo.Get(ctx, snapshot.provider.ID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return ErrFullAccessEndpointChanged
		}
		return fmt.Errorf("读取完全访问模型配置失败: %w", err)
	}
	if !sameFullAccessProvider(p, &snapshot.provider) {
		return ErrFullAccessEndpointChanged
	}
	if snapshot.Protocol == ProtocolOpenAICodex {
		credential, err := r.credentials.Load(ctx, snapshot.provider.ID)
		if err != nil {
			return fmt.Errorf("读取完全访问模型凭据失败: %w", err)
		}
		if credential.AccountID != snapshot.AccountID || credential.AuthRevision != snapshot.AuthRevision {
			return ErrFullAccessEndpointChanged
		}
		return nil
	}
	key, err := secret.GetProviderKey(snapshot.provider.ID)
	if err != nil {
		return fmt.Errorf("读取完全访问模型凭据失败: %w", err)
	}
	if sha256.Sum256([]byte(key)) != snapshot.keyDigest {
		return ErrFullAccessEndpointChanged
	}
	return nil
}

func sameFullAccessProvider(a, b *storage.Provider) bool {
	return a.ID == b.ID && a.Type == b.Type && a.Name == b.Name && a.BaseURL == b.BaseURL &&
		a.ModelsJSON == b.ModelsJSON && a.Enabled == b.Enabled && a.CreatedAt.Equal(b.CreatedAt) &&
		a.AuthKind == b.AuthKind && a.AccountID == b.AccountID && a.AuthStatus == b.AuthStatus && a.AuthRevision == b.AuthRevision
}

func displayFullAccessEndpoint(origin, route string, revision [sha256.Size]byte) string {
	// Only conventional public route prefixes are safe to display verbatim. A configured
	// custom route may carry a credential in its path despite having no URL parameters.
	switch strings.TrimSuffix(route, "/") {
	case "", "/v1", "/api/v1", "/openai/v1", "/compatible-mode/v1":
		return origin + route
	default:
		return origin + "/… [" + hex.EncodeToString(revision[:6]) + "]"
	}
}

// OpenFullAccessModel builds a dedicated client, with no shared-cache or redirect fallback.
func (r *Registry) OpenFullAccessModel(ctx context.Context, snapshot *FullAccessModelSnapshot, validate func(context.Context) error) (model.ToolCallingChatModel, error) {
	if err := r.ValidateFullAccessModel(ctx, snapshot); err != nil {
		return nil, err
	}
	meta, err := modelMetadata(&snapshot.provider, snapshot.modelID)
	if err != nil {
		return nil, err
	}
	strict := fullAccessTransport{origin: snapshot.origin, validate: validate}
	client := &http.Client{
		Timeout: 5 * time.Minute,
		Transport: usageTransport{next: strict, providerID: snapshot.provider.ID, modelID: snapshot.modelID,
			baseURL: snapshot.provider.BaseURL, routeIdentity: ProviderRouteIdentity(&snapshot.provider), protocol: snapshot.Protocol, billingKind: usageBillingKind(&snapshot.provider), meta: meta,
			validate: func(ctx context.Context, request *http.Request) error {
				if err := r.ValidateFullAccessModel(ctx, snapshot); err != nil {
					return err
				}
				return strict.check(request)
			}},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("完全访问模型端点不允许重定向")
		},
	}
	if snapshot.Protocol == ProtocolOpenAICodex {
		return newCodexResponsesModel(&snapshot.provider, meta, snapshot.Effort, r.credentials, client), nil
	}
	key, err := secret.GetProviderKey(snapshot.provider.ID)
	if err != nil {
		return nil, fmt.Errorf("读取完全访问模型凭据失败: %w", err)
	}
	if sha256.Sum256([]byte(key)) != snapshot.keyDigest {
		return nil, ErrFullAccessEndpointChanged
	}
	cm, err := openaicomponent.NewChatModel(ctx, &openaicomponent.ChatModelConfig{
		BaseURL: snapshot.provider.BaseURL, APIKey: key, Model: snapshot.modelID, HTTPClient: client,
		ReasoningEffort: openaicomponent.ReasoningEffortLevel(snapshot.Effort),
	})
	if err != nil {
		return nil, errors.New("无法初始化完全访问所选模型")
	}
	return cm, nil
}

type fullAccessTransport struct {
	origin   string
	validate func(context.Context) error
}

func (t fullAccessTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.check(req); err != nil {
		return nil, err
	}
	return http.DefaultTransport.RoundTrip(req)
}

func (t fullAccessTransport) check(req *http.Request) error {
	if t.validate != nil {
		if err := t.validate(req.Context()); err != nil {
			return err
		}
	}
	if req.URL.Scheme+"://"+req.URL.Host != t.origin || req.URL.User != nil || req.URL.RawQuery != "" {
		return ErrFullAccessEndpointChanged
	}
	return nil
}
