package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/hostprobe"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/provider"
	"walle-agent/internal/secret"
	"walle-agent/internal/storage"
)

type (
	// ProviderDTO 返回给前端；apiKey 永不出现，只有 hasKey 标记。
	ProviderDTO struct {
		ImageSupport    map[string]string    `json:"imageSupport,omitempty"`
		ID              string               `json:"id"`
		Type            string               `json:"type"`
		Name            string               `json:"name"`
		BaseURL         string               `json:"baseUrl"`
		Models          []provider.ModelMeta `json:"models"`
		Enabled         bool                 `json:"enabled"`
		HasKey          bool                 `json:"hasKey"`
		HasCredential   bool                 `json:"hasCredential,omitempty"`
		AuthKind        string               `json:"authKind,omitempty"`
		AccountID       string               `json:"accountId,omitempty"`
		AccountLabel    string               `json:"accountLabel,omitempty"`
		AuthStatus      string               `json:"authStatus,omitempty"`
		AuthExpiresAt   string               `json:"authExpiresAt,omitempty"`
		BillingKind     string               `json:"billingKind,omitempty"`
		ProtocolVersion string               `json:"protocolVersion,omitempty"`
		PlanType        string               `json:"planType,omitempty"`
		IsLocal         bool                 `json:"isLocal"`
	}

	// ProviderInput 保存 Provider 的入参；ApiKey 为空表示不修改。
	ProviderInput struct {
		ID      string               `json:"id"`
		Type    string               `json:"type"`
		Name    string               `json:"name"`
		BaseURL string               `json:"baseUrl"`
		Models  []provider.ModelMeta `json:"models"`
		Enabled bool                 `json:"enabled"`
		APIKey  string               `json:"apiKey"`
	}

	// AttachmentStorageInput 保存附件存储配置；当前版本仅接受 local。
	AttachmentStorageInput struct {
		Provider  string `json:"provider"`
		LocalRoot string `json:"localRoot"`
	}

	// AttachmentStorageDTO 返回可视化设置页所需的非秘密配置。
	AttachmentStorageDTO struct {
		Provider   string `json:"provider"`
		LocalRoot  string `json:"localRoot"`
		SupportsS3 bool   `json:"supportsS3"`
	}

	// HostCapabilityDTO 返回单个 CLI 的安全能力事实，不包含宿主路径或原始输出。
	HostCapabilityDTO struct {
		Name        string    `json:"name"`
		DisplayName string    `json:"displayName"`
		Category    string    `json:"category"`
		Status      string    `json:"status"`
		Version     string    `json:"version,omitempty"`
		CheckedAt   time.Time `json:"checkedAt"`
		Stale       bool      `json:"stale"`
	}

	// HostCapabilitiesDTO 返回当前平台 CLI 能力快照。
	HostCapabilitiesDTO struct {
		GeneratedAt time.Time           `json:"generatedAt"`
		Tools       []HostCapabilityDTO `json:"tools"`
	}

	TestResult struct {
		OK        bool   `json:"ok"`
		LatencyMs int64  `json:"latencyMs"`
		Error     string `json:"error,omitempty"`
	}
)

type configProviderRegistry interface {
	Reload(context.Context) error
	Invalidate(string)
	TestConnection(context.Context, string) error
}

// ConfigService Provider 与设置管理 API。
type ConfigService struct {
	repo                       *storage.ProviderRepo
	settings                   *storage.SettingsRepo
	presetRepo                 *storage.PresetRepo
	registry                   configProviderRegistry
	fetchCatalog               func(context.Context) (*provider.ModelCatalog, error)
	lifecycle                  *lifecycle.Manager
	setProviderKey             func(string, string) error
	deleteProviderKey          func(string) error
	revokeOAuth                func(context.Context, string) error
	attachmentStore            storage.AttachmentStore
	hostProbe                  *hostprobe.Probe
	OnAttachmentStorageChanged func(storage.AttachmentStorageConfig) error
	OnChanged                  func()
}

// NewConfigService 创建 ConfigService。
func NewConfigService(repo *storage.ProviderRepo, settings *storage.SettingsRepo, presetRepo *storage.PresetRepo, registry configProviderRegistry, managers ...*lifecycle.Manager) *ConfigService {
	var manager *lifecycle.Manager
	if len(managers) > 0 {
		manager = managers[0]
	}
	return &ConfigService{
		fetchCatalog: provider.FetchModelCatalog,
		repo:         repo, settings: settings, presetRepo: presetRepo, registry: registry, lifecycle: manager,
		setProviderKey: secret.SetProviderKey, deleteProviderKey: secret.DeleteProviderKey,
		attachmentStore: storage.NewLocalAttachmentStore(),
	}
}

// ConfigureHostCapabilities 注入宿主机 CLI 探针，供设置页查询与手动刷新。
//
//wails:ignore
func (s *ConfigService) ConfigureHostCapabilities(probe *hostprobe.Probe) {
	s.hostProbe = probe
}

// ConfigureProviderAuth 注入 OAuth 撤销入口，供删除账户时先清理官方授权与本地凭据。
//
//wails:ignore
func (s *ConfigService) ConfigureProviderAuth(revoke func(context.Context, string) error) {
	s.revokeOAuth = revoke
}

// toProviderDTO 转换存储形态为 DTO；API Key 只以 hasKey 布尔透出，绝不下发明文。
func toProviderDTO(p *storage.Provider) (*ProviderDTO, error) {
	var models []provider.ModelMeta
	if err := json.Unmarshal([]byte(p.ModelsJSON), &models); err != nil {
		return nil, err
	}
	authKind := p.AuthKind
	if authKind == "" {
		authKind = provider.AuthKindAPIKey
	}
	hasKey := false
	hasCredential := false
	if authKind == provider.AuthKindCodexOAuth {
		hasCredential = provider.HasOAuthCredential(p.ID)
	} else {
		key, err := secret.GetProviderKey(p.ID)
		if err != nil {
			return nil, err
		}
		hasKey = key != ""
		hasCredential = hasKey
	}
	metadata := provider.CodexAccountMetadata{}
	if p.AuthMetadataJSON != "" {
		_ = json.Unmarshal([]byte(p.AuthMetadataJSON), &metadata)
	}
	authExpiresAt := ""
	if p.CredentialExpiresAt != nil {
		authExpiresAt = p.CredentialExpiresAt.UTC().Format(time.RFC3339)
	}
	billingKind := "api"
	if authKind == provider.AuthKindCodexOAuth || p.Type == provider.ProtocolOpenAICodex {
		billingKind = "subscription"
	}
	support := make(map[string]string, len(models))
	for _, m := range models {
		support[m.ID] = m.ImageSupport()
	}
	return &ProviderDTO{
		ImageSupport: support,
		ID:           p.ID, Type: p.Type, Name: p.Name, BaseURL: p.BaseURL,
		Models: models, Enabled: p.Enabled,
		HasKey: hasKey, HasCredential: hasCredential, AuthKind: authKind,
		AccountID: p.AccountID, AccountLabel: p.AccountLabel, AuthStatus: p.AuthStatus,
		AuthExpiresAt: authExpiresAt, BillingKind: billingKind, ProtocolVersion: metadata.ProtocolClientVersion,
		PlanType: metadata.PlanType, IsLocal: p.BaseURL == "http://localhost:11434/v1",
	}, nil
}

// ListProviders 返回全部 Provider。
// ListProviders 返回全部 Provider（不含 Key，含 hasKey 标记）。
func (s *ConfigService) ListProviders() ([]ProviderDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	providers, err := s.repo.List(op.Context)
	if err != nil {
		return nil, err
	}
	out := make([]ProviderDTO, 0, len(providers))
	for i := range providers {
		dto, err := toProviderDTO(&providers[i])
		if err != nil {
			return nil, err
		}
		out = append(out, *dto)
	}
	return out, nil
}

// SaveProvider 新建或更新 Provider；ApiKey 非空时写入 Keychain。
// SaveProvider 新建或更新 Provider；ApiKey 非空时写入 Keychain（工程契约 §10.1）。
func (s *ConfigService) SaveProvider(in ProviderInput) (*ProviderDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	ctx := op.Context
	if in.Name == "" || in.BaseURL == "" {
		return nil, errInvalidProvider
	}

	models, err := provider.NormalizeModels(in.Models)
	if err != nil {
		return nil, err
	}
	modelsJSON := "[]"
	if len(models) > 0 {
		b, err := json.Marshal(models)
		if err != nil {
			return nil, err
		}
		modelsJSON = string(b)
	}

	p := &storage.Provider{
		ID: in.ID, Type: in.Type, Name: in.Name, BaseURL: in.BaseURL,
		ModelsJSON: modelsJSON, Enabled: in.Enabled,
	}
	var previous *storage.Provider
	if p.ID != "" {
		previous, err = s.repo.Get(ctx, p.ID)
		if err != nil {
			return nil, err
		}
	}
	if in.Type == provider.ProtocolOpenAICodex || previous != nil && (previous.Type == provider.ProtocolOpenAICodex || previous.AuthKind == provider.AuthKindCodexOAuth) {
		return nil, errors.New("Codex 账户请通过登录入口管理，不能修改端点、模型目录或密钥")
	}
	if p.ID == "" {
		if err := s.repo.Create(ctx, p); err != nil {
			return nil, err
		}
	} else {
		if err := s.repo.Update(ctx, p); err != nil {
			return nil, err
		}
	}
	if in.APIKey != "" {
		if err := s.setProviderKey(p.ID, in.APIKey); err != nil {
			restoreErr := s.restoreProvider(ctx, previous, p.ID)
			if restoreErr != nil {
				s.registry.Invalidate(p.ID)
			}
			return nil, errors.Join(fmt.Errorf("保存 Provider 密钥: %w", err), restoreErr)
		}
	}
	if err := s.registry.Reload(ctx); err != nil {
		s.registry.Invalidate(p.ID)
		return nil, fmt.Errorf("刷新 Provider 缓存: %w", err)
	}
	s.notifyChanged()
	return toProviderDTO(p)
}

// DeleteProvider 删除 Provider 并同步清除 Keychain；失败时恢复记录或使旧缓存失效。
func (s *ConfigService) DeleteProvider(id string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	ctx := op.Context
	previous, err := s.repo.Get(ctx, id)
	if err != nil {
		return err
	}
	if previous.AuthKind == provider.AuthKindCodexOAuth && s.revokeOAuth != nil {
		if err := s.revokeOAuth(ctx, id); err != nil {
			return fmt.Errorf("撤销 Codex 登录失败: %w", err)
		}
		// 删除后若需要回滚记录，只能恢复已撤销状态，不能用撤销前的 ready 快照复活账户。
		previous, err = s.repo.Get(ctx, id)
		if err != nil {
			return err
		}
	}
	if err := s.repo.Delete(ctx, id); err != nil {
		return err
	}
	if err := s.deleteProviderKey(id); err != nil {
		restoreErr := s.repo.Create(ctx, previous)
		if restoreErr != nil {
			s.registry.Invalidate(id)
		}
		return errors.Join(fmt.Errorf("删除 Provider 密钥: %w", err), restoreErr)
	}
	if err := s.registry.Reload(ctx); err != nil {
		s.registry.Invalidate(id)
		return fmt.Errorf("刷新 Provider 缓存: %w", err)
	}
	s.notifyChanged()
	return nil
}

func (s *ConfigService) restoreProvider(ctx context.Context, previous *storage.Provider, id string) error {
	if previous == nil {
		return s.repo.Delete(ctx, id)
	}
	return s.repo.Update(ctx, previous)
}

// TestProvider 测试连通性。
// TestProvider 用最小请求测试连通性，返回耗时与分类错误。
func (s *ConfigService) TestProvider(id string) (*TestResult, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	start := time.Now()
	err = s.registry.TestConnection(op.Context, id)
	result := &TestResult{LatencyMs: time.Since(start).Milliseconds()}
	if err != nil {
		result.OK = false
		result.Error = err.Error()
		return result, nil
	}
	result.OK = true
	return result, nil
}

// ListProviderTemplates 返回内置端点模板。
// ListProviderTemplates 返回内置端点模板。
func (s *ConfigService) ListProviderTemplates() ([]provider.ProviderTemplate, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	return provider.Templates(), nil
}

// GetSetting / SetSetting 读写全局设置。
// GetSetting 读全局设置；键不存在返回空串。
func (s *ConfigService) GetSetting(key string) (string, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return "", err
	}
	defer op.Done()
	return s.settings.Get(op.Context, key)
}

// SetSetting 写全局设置。
func (s *ConfigService) SetSetting(key, value string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	if err := s.settings.Set(op.Context, key, value); err != nil {
		return err
	}
	s.notifyChanged()
	return nil
}

// GetHostCapabilities 返回当前宿主机 CLI 能力快照，不触发新的版本探测。
func (s *ConfigService) GetHostCapabilities() (*HostCapabilitiesDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if s.hostProbe == nil {
		return nil, errors.New("宿主机能力探测未初始化")
	}
	return toHostCapabilitiesDTO(s.hostProbe.Snapshot()), nil
}

// RefreshHostCapabilities 绕过缓存重探当前平台 CLI，并返回脱敏后的能力快照。
func (s *ConfigService) RefreshHostCapabilities() (*HostCapabilitiesDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if s.hostProbe == nil {
		return nil, errors.New("宿主机能力探测未初始化")
	}
	ctx, cancel := context.WithTimeout(op.Context, 8*time.Second)
	defer cancel()
	return toHostCapabilitiesDTO(s.hostProbe.Refresh(ctx)), nil
}

func toHostCapabilitiesDTO(snapshot hostprobe.Snapshot) *HostCapabilitiesDTO {
	result := &HostCapabilitiesDTO{GeneratedAt: snapshot.GeneratedAt, Tools: make([]HostCapabilityDTO, 0, len(snapshot.Entries))}
	for _, entry := range snapshot.Entries {
		result.Tools = append(result.Tools, HostCapabilityDTO{
			Name: entry.Name, DisplayName: entry.DisplayName, Category: entry.Category,
			Status: string(entry.Status), Version: entry.Version, CheckedAt: entry.CheckedAt, Stale: entry.Stale,
		})
	}
	return result
}

// GetAttachmentStorage 读取当前附件存储配置。
func (s *ConfigService) GetAttachmentStorage() (*AttachmentStorageDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if s.settings == nil {
		return nil, errors.New("设置存储未初始化")
	}
	config, err := storage.LoadAttachmentStorageConfig(op.Context, s.settings, s.settings.DataDir())
	if err != nil {
		return nil, err
	}
	return &AttachmentStorageDTO{Provider: config.Provider, LocalRoot: config.LocalRoot, SupportsS3: false}, nil
}

// SaveAttachmentStorage 保存本地目录并立即切换新附件的写入位置。
func (s *ConfigService) SaveAttachmentStorage(in AttachmentStorageInput) (*AttachmentStorageDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if s.settings == nil {
		return nil, errors.New("设置存储未初始化")
	}
	previous, err := s.settings.Get(op.Context, storage.AttachmentStorageSettingKey)
	if err != nil {
		return nil, err
	}
	config := storage.AttachmentStorageConfig{Provider: in.Provider, LocalRoot: in.LocalRoot}
	if err := config.Normalize(s.settings.DataDir()); err != nil {
		return nil, err
	}
	store := s.attachmentStore
	if store == nil {
		store = storage.NewLocalAttachmentStore()
	}
	if err := store.Check(op.Context, config.Provider, config.LocalRoot); err != nil {
		return nil, err
	}
	raw, err := config.Marshal()
	if err != nil {
		return nil, err
	}
	if err := s.settings.Set(op.Context, storage.AttachmentStorageSettingKey, raw); err != nil {
		return nil, err
	}
	if s.OnAttachmentStorageChanged != nil {
		if err := s.OnAttachmentStorageChanged(config); err != nil {
			restoreErr := s.settings.Set(op.Context, storage.AttachmentStorageSettingKey, previous)
			return nil, errors.Join(fmt.Errorf("应用附件存储配置: %w", err), restoreErr)
		}
	}
	s.notifyChanged()
	return &AttachmentStorageDTO{Provider: config.Provider, LocalRoot: config.LocalRoot, SupportsS3: false}, nil
}

// TestAttachmentStorage 验证目录可写，不修改已保存配置。
func (s *ConfigService) TestAttachmentStorage(root string) (*TestResult, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if s.settings == nil {
		return nil, errors.New("设置存储未初始化")
	}
	start := time.Now()
	config := storage.AttachmentStorageConfig{Provider: storage.AttachmentProviderLocal, LocalRoot: root}
	if err := config.Normalize(s.settings.DataDir()); err != nil {
		return &TestResult{LatencyMs: time.Since(start).Milliseconds(), Error: err.Error()}, nil
	}
	return &TestResult{OK: true, LatencyMs: time.Since(start).Milliseconds()}, nil
}

func (s *ConfigService) notifyChanged() {
	if s.OnChanged != nil {
		s.OnChanged()
	}
}

// PresetDTO 返回给前端的能力预设摘要，不暴露工具标识、提示词或执行限制。
type PresetDTO struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Icon           string   `json:"icon"`
	Capabilities   []string `json:"capabilities"`
	PermissionMode string   `json:"permissionMode"`
	Entries        []string `json:"entries"`
	Builtin        bool     `json:"builtin"`
	Selectable     bool     `json:"selectable"`
	Order          int      `json:"order"`
}

// ListPresets 返回内嵌能力预设；旧版自定义预设仅作为不可选的兼容项返回。
func (s *ConfigService) ListPresets() ([]PresetDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	presets, err := agent.LoadBuiltinPresets()
	if err != nil {
		return nil, err
	}
	out := make([]PresetDTO, 0, len(presets))
	for i := range presets {
		out = append(out, toPresetDTO(&presets[i]))
	}
	if s.presetRepo == nil {
		return out, nil
	}

	legacy, err := s.presetRepo.List(op.Context)
	if err != nil {
		return nil, err
	}
	for i := range legacy {
		if _, embedded := agent.FindBuiltinPreset(legacy[i].ID); embedded {
			continue
		}
		out = append(out, PresetDTO{
			ID:             legacy[i].ID,
			Name:           legacy[i].Name,
			Description:    "旧版预设，仅用于已有会话兼容",
			Capabilities:   []string{"旧版"},
			PermissionMode: legacy[i].PermissionMode,
			Entries:        nil,
			Selectable:     false,
			Order:          1000,
		})
	}
	return out, nil
}

func toPresetDTO(preset *agent.Preset) PresetDTO {
	return PresetDTO{
		ID:             preset.ID,
		Name:           preset.Name,
		Description:    preset.Description,
		Icon:           preset.Icon,
		Capabilities:   append([]string(nil), preset.Capabilities...),
		PermissionMode: string(preset.PermissionMode),
		Entries:        append([]string(nil), preset.Entries...),
		Builtin:        preset.Builtin,
		Selectable:     preset.Selectable,
		Order:          preset.Order,
	}
}
