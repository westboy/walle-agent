package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/secret"
	"walle-agent/internal/storage"

	openaicomponent "github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// Registry 管理 Provider 与 ChatModel 实例。
type Registry struct {
	repo *storage.ProviderRepo

	mu               sync.RWMutex
	cache            map[string]model.ToolCallingChatModel // providerID + protocol/account revision + modelID + reasoningEffort
	models           map[string]*storage.Provider          // providerID → 配置缓存
	revision         uint64
	credentials      *CredentialManager
	codexCatalogSync func(context.Context, string) error
}

// RegistryOption 允许应用装配注入共享凭据管理器。
type RegistryOption func(*Registry)

// WithCredentialManager 注入 OAuth 凭据管理器；默认使用系统 Keychain。
func WithCredentialManager(manager *CredentialManager) RegistryOption {
	return func(registry *Registry) {
		if manager != nil {
			registry.credentials = manager
		}
	}
}

// NewRegistry 创建注册表并加载已有 Provider。
func NewRegistry(repo *storage.ProviderRepo, opts ...RegistryOption) (*Registry, error) {
	r := &Registry{
		repo:        repo,
		cache:       make(map[string]model.ToolCallingChatModel),
		models:      make(map[string]*storage.Provider),
		credentials: NewCredentialManager(repo),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	if err := r.Reload(context.Background()); err != nil {
		return nil, err
	}
	return r, nil
}

// ConfigureCodexCatalogSync 注入账号目录同步入口，供无推理连通性检查使用。
func (r *Registry) ConfigureCodexCatalogSync(sync func(context.Context, string) error) {
	r.codexCatalogSync = sync
}

// Reload 从数据库刷新 Provider 缓存。
func (r *Registry) Reload(ctx context.Context) error {
	providers, err := r.repo.List(ctx)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cache = make(map[string]model.ToolCallingChatModel)
	r.revision++
	r.models = make(map[string]*storage.Provider, len(providers))
	for i := range providers {
		p := providers[i]
		r.models[p.ID] = &p
	}
	return nil
}

// Models 返回指定 Provider 的模型列表。
func (r *Registry) Models(providerID string) ([]ModelMeta, error) {
	r.mu.RLock()
	p, ok := r.models[providerID]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("provider %s not found", providerID)
	}
	var models []ModelMeta
	if err := json.Unmarshal([]byte(p.ModelsJSON), &models); err != nil {
		return nil, fmt.Errorf("parse models_json: %w", err)
	}
	models, err := NormalizeModels(models)
	if err != nil {
		return nil, err
	}
	return models, nil
}

// ProviderRouteIdentity 返回当前账号和协议的路由身份；OAuth 常规 token 刷新不改变它。
func ProviderRouteIdentity(p *storage.Provider) string {
	if p == nil {
		return ""
	}
	if p.Type == ProtocolOpenAICodex || p.AuthKind == AuthKindCodexOAuth {
		return p.ID + "|" + p.AccountID + "|" + p.AuthRevision + "|" + p.Type
	}
	return p.ID + "|" + p.BaseURL
}

// AttachmentTarget 按当前账号核对模型，返回仅用于本轮比对的端点身份。
func (r *Registry) AttachmentTarget(providerID, modelID string, images bool) (string, error) {
	endpoint, support, err := r.attachmentTarget(providerID, modelID)
	if err != nil {
		return "", err
	}
	if images {
		switch support {
		case "unsupported":
			return "", fmt.Errorf("当前模型不支持图片输入，请切换模型")
		case "unknown":
			return "", fmt.Errorf("当前模型的图片能力未知，请检查模型设置")
		}
	}
	return endpoint, nil
}

// AttachmentImageSupport 返回当前账号和模型的图片能力，供自动继承决定是否跳过。
func (r *Registry) AttachmentImageSupport(providerID, modelID string) (string, error) {
	_, support, err := r.attachmentTarget(providerID, modelID)
	return support, err
}

func (r *Registry) attachmentTarget(providerID, modelID string) (string, string, error) {
	r.mu.RLock()
	p := r.models[providerID]
	r.mu.RUnlock()
	if p == nil || !p.Enabled {
		return "", "", fmt.Errorf("当前供应商已停用或移除，请重新选择模型")
	}
	meta, err := modelMetadata(p, modelID)
	if err != nil {
		return "", "", err
	}
	if !meta.SupportsChat() {
		return "", "", ErrModelNotChat
	}
	return ProviderRouteIdentity(p), meta.ImageSupport(), nil
}

// ChatModel 返回（并缓存）指定 Provider+模型的 ToolCallingChatModel 实例，使用模型默认推理强度。
func (r *Registry) ChatModel(ctx context.Context, providerID, modelID string) (model.ToolCallingChatModel, error) {
	return r.ChatModelWithEffort(ctx, providerID, modelID, "")
}

// ResolveReasoningEffort 解析本次发送使用的推理强度；空值回落到模型默认值。
func (r *Registry) ResolveReasoningEffort(providerID, modelID, requested string) (string, error) {
	models, err := r.Models(providerID)
	if err != nil {
		return "", err
	}
	var meta *ModelMeta
	for i := range models {
		if models[i].ID == modelID {
			meta = &models[i]
			break
		}
	}
	if meta == nil {
		return "", fmt.Errorf("model %s not found", modelID)
	}
	if !meta.SupportsChat() {
		return "", ErrModelNotChat
	}
	effort := strings.TrimSpace(requested)
	if effort == "" {
		effort = meta.ReasoningEffort
	}
	if effort == "" {
		return "", nil
	}
	if !containsString(meta.ReasoningEfforts, effort) {
		return "", fmt.Errorf("模型 %q 不支持推理强度 %q", modelID, effort)
	}
	return effort, nil
}

// ChatModelWithEffort 返回（并缓存）指定 Provider+模型+推理强度的 ToolCallingChatModel 实例。
func (r *Registry) ChatModelWithEffort(ctx context.Context, providerID, modelID, reasoningEffort string) (model.ToolCallingChatModel, error) {
	effort, err := r.ResolveReasoningEffort(providerID, modelID, reasoningEffort)
	if err != nil {
		return nil, err
	}
	r.mu.RLock()
	p := r.models[providerID]
	r.mu.RUnlock()
	if p == nil {
		return nil, fmt.Errorf("provider %s not found", providerID)
	}
	if !p.Enabled {
		return nil, fmt.Errorf("当前供应商已停用，请重新选择模型")
	}
	meta, err := modelMetadata(p, modelID)
	if err != nil {
		return nil, err
	}
	cacheKey := providerID + "|" + modelID + "|" + effort
	protocol := p.Type
	if protocol == "" {
		protocol = ProtocolOpenAICompatible
	}
	var credential *OAuthCredential
	if protocol == ProtocolOpenAICodex {
		if p.AuthKind != AuthKindCodexOAuth || p.AuthStatus != "ready" {
			return nil, fmt.Errorf("Codex 账户尚未登录或需要重新授权")
		}
		credential, err = r.credentials.Load(ctx, providerID)
		if err != nil {
			return nil, err
		}
		if credential.AccountID != p.AccountID || credential.AuthRevision != p.AuthRevision {
			return nil, fmt.Errorf("Codex 账户状态已变化，请重新登录")
		}
		cacheKey = providerID + "|" + credential.AccountID + "|" + credential.AuthRevision + "|" + protocol + "|" + modelID + "|" + effort
	}
	r.mu.RLock()
	if cm, ok := r.cache[cacheKey]; ok {
		r.mu.RUnlock()
		return cm, nil
	}
	r.mu.RUnlock()

	client := &http.Client{
		Timeout: 5 * time.Minute,
		Transport: usageTransport{next: http.DefaultTransport, providerID: p.ID, modelID: modelID, baseURL: p.BaseURL,
			routeIdentity: ProviderRouteIdentity(p), protocol: protocol, billingKind: usageBillingKind(p), meta: meta,
			validate: func(dispatchCtx context.Context, _ *http.Request) error {
				current, err := r.repo.Get(dispatchCtx, p.ID)
				if err != nil || !current.Enabled || !sameFullAccessProvider(current, p) {
					return ErrUsageRoute
				}
				return nil
			}},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if protocol == ProtocolOpenAICodex {
				return ErrUsageRoute
			}
			observation, _ := req.Context().Value(modelUsageContextKey{}).(modelUsageContext)
			if observation.config != nil {
				return ErrUsageRoute
			}
			if len(via) >= 10 {
				return fmt.Errorf("stopped after 10 redirects")
			}
			return nil
		},
	}
	var cm model.ToolCallingChatModel
	switch protocol {
	case ProtocolOpenAICompatible:
		apiKey, err := secret.GetProviderKey(providerID)
		if err != nil {
			return nil, fmt.Errorf("read api key: %w", err)
		}
		if apiKey == "" && p.BaseURL != "http://localhost:11434/v1" {
			return nil, fmt.Errorf("provider %s has no api key configured", p.Name)
		}
		cm, err = openaicomponent.NewChatModel(ctx, &openaicomponent.ChatModelConfig{
			BaseURL: p.BaseURL, APIKey: apiKey, Model: modelID, HTTPClient: client,
			ReasoningEffort: openaicomponent.ReasoningEffortLevel(effort),
		})
		if err != nil {
			return nil, fmt.Errorf("create chat model: %w", err)
		}
	case ProtocolOpenAICodex:
		if strings.TrimRight(p.BaseURL, "/") != strings.TrimRight(r.credentials.Endpoints().BackendBaseURL, "/") {
			return nil, fmt.Errorf("Codex 账户使用固定官方端点，不能自定义 BaseURL")
		}
		cm = newCodexResponsesModel(p, meta, effort, r.credentials, client)
	default:
		return nil, &ClassifiedError{Code: ErrorInvalidRequest, Message: "不支持的模型协议，请检查供应商配置。", Err: fmt.Errorf("unsupported provider type %s", p.Type)}
	}
	r.mu.Lock()
	r.cache[cacheKey] = cm
	r.mu.Unlock()
	return cm, nil
}

func usageBillingKind(p *storage.Provider) string {
	if p.Type == ProtocolOpenAICodex || p.AuthKind == AuthKindCodexOAuth {
		return storage.UsageBillingSubscription
	}
	return storage.UsageBillingAPI
}

func modelMetadata(p *storage.Provider, modelID string) (ModelMeta, error) {
	var models []ModelMeta
	if err := json.Unmarshal([]byte(p.ModelsJSON), &models); err != nil {
		return ModelMeta{}, fmt.Errorf("解析模型配置: %w", err)
	}
	for _, meta := range models {
		if meta.ID == modelID {
			return meta, nil
		}
	}
	return ModelMeta{}, fmt.Errorf("找不到已选模型 %q", modelID)
}

// FirstChatModel 返回第一个可用 API Key Provider 的第一个模型，避免自动任务消耗订阅额度。
func (r *Registry) FirstChatModel(ctx context.Context) (model.ToolCallingChatModel, error) {
	r.mu.RLock()
	providers := make([]*storage.Provider, 0, len(r.models))
	for _, p := range r.models {
		if p.Enabled && p.Type != ProtocolOpenAICodex && p.AuthKind != AuthKindCodexOAuth {
			providers = append(providers, p)
		}
	}
	r.mu.RUnlock()
	for _, p := range providers {
		models, err := r.Models(p.ID)
		if err != nil {
			continue
		}
		for _, meta := range models {
			if !meta.SupportsChat() {
				continue
			}
			cm, err := r.ChatModel(ctx, p.ID, meta.ID)
			if err != nil {
				continue
			}
			return cm, nil
		}
	}
	return nil, fmt.Errorf("no available provider/model for judge")
}

// TestConnection 对 API Key 发送最小请求；Codex 只校验凭据和账号目录，不消耗订阅额度。
func (r *Registry) TestConnection(ctx context.Context, providerID string) error {
	r.mu.RLock()
	p := r.models[providerID]
	r.mu.RUnlock()
	if p == nil {
		return fmt.Errorf("provider %s not found", providerID)
	}
	if p.Type == ProtocolOpenAICodex {
		if p.AuthKind != AuthKindCodexOAuth || p.AuthStatus != "ready" {
			return fmt.Errorf("Codex 账户尚未登录或需要重新授权")
		}
		if _, err := r.credentials.EnsureFresh(ctx, providerID, false); err != nil {
			return err
		}
		models, err := r.Models(providerID)
		if err != nil {
			return err
		}
		if len(models) == 0 {
			return fmt.Errorf("provider has no models configured")
		}
		if r.codexCatalogSync != nil {
			return r.codexCatalogSync(ctx, providerID)
		}
		return nil
	}
	models, err := r.Models(providerID)
	if err != nil {
		return err
	}
	if len(models) == 0 {
		return fmt.Errorf("provider has no models configured")
	}
	var chatModelID string
	for _, meta := range models {
		if meta.SupportsChat() {
			chatModelID = meta.ID
			break
		}
	}
	if chatModelID == "" {
		return fmt.Errorf("provider has no chat models configured")
	}
	cm, err := r.ChatModel(ctx, providerID, chatModelID)
	if err != nil {
		return err
	}
	ctx2, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, err = cm.Generate(ctx2, []*schema.Message{schema.UserMessage("ping")})
	if err != nil {
		return ClassifyError(err)
	}
	return nil
}

// Invalidate 配置变更时失效缓存。
func (r *Registry) Invalidate(providerID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.revision++
	for key := range r.cache {
		if strings.HasPrefix(key, providerID+"|") {
			delete(r.cache, key)
		}
	}
	delete(r.models, providerID)
}
