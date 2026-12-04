package services

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"walle-agent/internal/provider"
	"walle-agent/internal/secret"
	"walle-agent/internal/storage"
)

type (
	// ProviderDTO 返回给前端；apiKey 永不出现，只有 hasKey 标记。
	ProviderDTO struct {
		ID      string               `json:"id"`
		Type    string               `json:"type"`
		Name    string               `json:"name"`
		BaseURL string               `json:"baseUrl"`
		Models  []provider.ModelMeta `json:"models"`
		Enabled bool                 `json:"enabled"`
		HasKey  bool                 `json:"hasKey"`
		IsLocal bool                 `json:"isLocal"`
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

	TestResult struct {
		OK        bool   `json:"ok"`
		LatencyMs int64  `json:"latencyMs"`
		Error     string `json:"error,omitempty"`
	}
)

// ConfigService Provider 与设置管理 API。
type ConfigService struct {
	repo       *storage.ProviderRepo
	settings   *storage.SettingsRepo
	presetRepo *storage.PresetRepo
	registry   *provider.Registry
}

// NewConfigService 创建 ConfigService。
func NewConfigService(repo *storage.ProviderRepo, settings *storage.SettingsRepo, presetRepo *storage.PresetRepo, registry *provider.Registry) *ConfigService {
	return &ConfigService{repo: repo, settings: settings, presetRepo: presetRepo, registry: registry}
}

// toProviderDTO 转换存储形态为 DTO；API Key 只以 hasKey 布尔透出，绝不下发明文。
func toProviderDTO(p *storage.Provider) (*ProviderDTO, error) {
	var models []provider.ModelMeta
	if err := json.Unmarshal([]byte(p.ModelsJSON), &models); err != nil {
		return nil, err
	}
	hasKey, err := secret.GetProviderKey(p.ID)
	if err != nil {
		return nil, err
	}
	return &ProviderDTO{
		ID: p.ID, Type: p.Type, Name: p.Name, BaseURL: p.BaseURL,
		Models: models, Enabled: p.Enabled,
		HasKey:  hasKey != "",
		IsLocal: p.BaseURL == "http://localhost:11434/v1",
	}, nil
}

// ListProviders 返回全部 Provider。
// ListProviders 返回全部 Provider（不含 Key，含 hasKey 标记）。
func (s *ConfigService) ListProviders() ([]ProviderDTO, error) {
	providers, err := s.repo.List(context.Background())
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
	ctx := context.Background()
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
		if err := secret.SetProviderKey(p.ID, in.APIKey); err != nil {
			return nil, err
		}
	}
	s.registry.Reload(ctx)
	return toProviderDTO(p)
}

// DeleteProvider 删除 Provider 及其 Keychain 条目。
// DeleteProvider 删除 Provider 并同步清除 Keychain 条目。
func (s *ConfigService) DeleteProvider(id string) error {
	if err := s.repo.Delete(context.Background(), id); err != nil {
		return err
	}
	secret.DeleteProviderKey(id)
	s.registry.Reload(context.Background())
	return nil
}

// TestProvider 测试连通性。
// TestProvider 用最小请求测试连通性，返回耗时与分类错误。
func (s *ConfigService) TestProvider(id string) (*TestResult, error) {
	start := time.Now()
	err := s.registry.TestConnection(context.Background(), id)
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
	return provider.Templates(), nil
}

// GetSetting / SetSetting 读写全局设置。
// GetSetting 读全局设置；键不存在返回空串。
func (s *ConfigService) GetSetting(key string) (string, error) {
	return s.settings.Get(context.Background(), key)
}

// SetSetting 写全局设置。
func (s *ConfigService) SetSetting(key, value string) error {
	return s.settings.Set(context.Background(), key, value)
}

// PresetDTO 返回给前端的预设信息。
type PresetDTO struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Icon           string   `json:"icon"`
	SystemPrompt   string   `json:"systemPrompt"`
	ModelRef       string   `json:"modelRef"`
	Tools          []string `json:"tools"`
	PermissionMode string   `json:"permissionMode"`
	Skills         []string `json:"skills"`
	MaxIterations  int      `json:"maxIterations"`
	Builtin        bool     `json:"builtin"`
}

// ListPresets 返回全部预设（内置优先）。
func (s *ConfigService) ListPresets() ([]PresetDTO, error) {
	presets, err := s.presetRepo.List(context.Background())
	if err != nil {
		return nil, err
	}
	out := make([]PresetDTO, 0, len(presets))
	for i := range presets {
		out = append(out, toPresetDTO(&presets[i]))
	}
	return out, nil
}

// ExportPreset 导出预设为 JSON 字符串（分享用）。
func (s *ConfigService) ExportPreset(id string) (string, error) {
	p, err := s.presetRepo.Get(context.Background(), id)
	if err != nil {
		return "", err
	}
	dto := toPresetDTO(p)
	b, err := json.MarshalIndent(dto, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ImportPreset 导入预设 JSON：生成新 ID（不覆盖已有），名称冲突加后缀。
func (s *ConfigService) ImportPreset(presetJSON string) (*PresetDTO, error) {
	var dto PresetDTO
	if err := json.Unmarshal([]byte(presetJSON), &dto); err != nil {
		return nil, fmt.Errorf("JSON 解析失败: %w", err)
	}
	if dto.Name == "" {
		return nil, fmt.Errorf("预设缺少 name")
	}
	if dto.Tools == nil {
		dto.Tools = []string{"*"}
	}
	if dto.PermissionMode == "" {
		dto.PermissionMode = "balanced"
	}
	switch dto.PermissionMode {
	case "strict", "balanced", "auto":
	default:
		return nil, fmt.Errorf("预设的审批模式无效")
	}
	if dto.MaxIterations <= 0 {
		dto.MaxIterations = 25
	}

	// 名称冲突处理
	existing, err := s.presetRepo.List(context.Background())
	if err != nil {
		return nil, err
	}
	nameTaken := func(name string) bool {
		for _, p := range existing {
			if p.Name == name {
				return true
			}
		}
		return false
	}
	if nameTaken(dto.Name) {
		dto.Name = dto.Name + " (导入)"
		for i := 2; nameTaken(dto.Name); i++ {
			dto.Name = fmt.Sprintf("%s (导入 %d)", strings.TrimSuffix(dto.Name, " (导入)"), i)
		}
	}

	p := &storage.Preset{
		Name:           dto.Name,
		Icon:           dto.Icon,
		SystemPrompt:   dto.SystemPrompt,
		ModelID:        dto.ModelRef,
		ToolsJSON:      storage.MarshalTools(dto.Tools),
		PermissionMode: dto.PermissionMode,
		SkillsJSON:     storage.MarshalTools(dto.Skills),
		MaxIterations:  dto.MaxIterations,
		Builtin:        false, // 导入的一律非内置
	}
	if err := s.presetRepo.Upsert(context.Background(), p); err != nil {
		return nil, err
	}
	result := toPresetDTO(p)
	return &result, nil
}

// toPresetDTO 转换存储形态为 DTO。
func toPresetDTO(p *storage.Preset) PresetDTO {
	return PresetDTO{
		ID:             p.ID,
		Name:           p.Name,
		Icon:           p.Icon,
		SystemPrompt:   p.SystemPrompt,
		ModelRef:       p.ModelID,
		Tools:          storage.UnmarshalTools(p.ToolsJSON),
		PermissionMode: p.PermissionMode,
		Skills:         storage.UnmarshalTools(p.SkillsJSON),
		MaxIterations:  p.MaxIterations,
		Builtin:        p.Builtin,
	}
}
