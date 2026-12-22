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

	mu       sync.RWMutex
	cache    map[string]model.ToolCallingChatModel // key: providerID + "|" + modelID + "|" + reasoningEffort
	models   map[string]*storage.Provider          // providerID → 配置缓存
	revision uint64
}

// NewRegistry 创建注册表并加载已有 Provider。
func NewRegistry(repo *storage.ProviderRepo) (*Registry, error) {
	r := &Registry{
		repo:   repo,
		cache:  make(map[string]model.ToolCallingChatModel),
		models: make(map[string]*storage.Provider),
	}
	if err := r.Reload(context.Background()); err != nil {
		return nil, err
	}
	return r, nil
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
	return p.ID + "|" + p.BaseURL, meta.ImageSupport(), nil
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
	cacheKey := providerID + "|" + modelID + "|" + effort

	r.mu.RLock()
	if cm, ok := r.cache[cacheKey]; ok {
		r.mu.RUnlock()
		return cm, nil
	}
	p := r.models[providerID]
	r.mu.RUnlock()
	if p == nil {
		return nil, fmt.Errorf("provider %s not found", providerID)
	}

	apiKey, err := secret.GetProviderKey(providerID)
	if err != nil {
		return nil, fmt.Errorf("read api key: %w", err)
	}
	if apiKey == "" && p.BaseURL != "http://localhost:11434/v1" {
		return nil, fmt.Errorf("provider %s has no api key configured", p.Name)
	}
	meta, err := modelMetadata(p, modelID)
	if err != nil {
		return nil, err
	}
	client := &http.Client{
		Timeout: 5 * time.Minute,
		Transport: usageTransport{next: http.DefaultTransport, providerID: p.ID, modelID: modelID, baseURL: p.BaseURL, meta: meta,
			validate: func(dispatchCtx context.Context, _ *http.Request) error {
				current, err := r.repo.Get(dispatchCtx, p.ID)
				if err != nil || !current.Enabled || !sameFullAccessProvider(current, p) {
					return ErrUsageRoute
				}
				return nil
			}},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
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

	cm, err := openaicomponent.NewChatModel(ctx, &openaicomponent.ChatModelConfig{
		BaseURL:         p.BaseURL,
		APIKey:          apiKey,
		Model:           modelID,
		HTTPClient:      client,
		ReasoningEffort: openaicomponent.ReasoningEffortLevel(effort),
	})
	if err != nil {
		return nil, fmt.Errorf("create chat model: %w", err)
	}

	r.mu.Lock()
	r.cache[cacheKey] = cm
	r.mu.Unlock()
	return cm, nil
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

// FirstChatModel 返回第一个可用 Provider 的第一个模型的 ChatModel（judge 等场景用）。
func (r *Registry) FirstChatModel(ctx context.Context) (model.ToolCallingChatModel, error) {
	r.mu.RLock()
	providers := make([]*storage.Provider, 0, len(r.models))
	for _, p := range r.models {
		if p.Enabled {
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

// TestConnection 用一条最小请求测试 Provider 连通性。
func (r *Registry) TestConnection(ctx context.Context, providerID string) error {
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
	_, err = cm.Generate(ctx2, []*schema.Message{
		schema.UserMessage("ping"),
	})
	if err != nil {
		return classifyError(err)
	}
	return nil
}

// classifyError 把上游错误转成用户友好的提示（401 等）。
func classifyError(err error) error {
	return ClassifyError(err)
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
