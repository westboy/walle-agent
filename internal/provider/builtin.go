package provider

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"walle-agent/internal/secret"
	"walle-agent/internal/storage"
)

const (
	// BuiltinProviderID 是随二进制分发的真实内置供应商稳定 ID。
	BuiltinProviderID = "walle"
	// BuiltinModelID 是内置真实模型稳定 ID。
	BuiltinModelID = "step-5"

	builtinModelsSeedSettingKey = "provider.builtin_models_seeded_v1"
)

//go:embed builtin/models.json
var builtinModelsJSON []byte

// builtinAPIKey 由 scripts/build.sh 通过 -ldflags 注入；开发构建可回退到同名环境变量。
// 该值只存在于二进制或进程环境中，禁止写入 models.json、日志、数据库或前端 DTO。
var builtinAPIKey string

type builtinModelsFile struct {
	SchemaVersion int               `json:"schemaVersion"`
	Providers     []builtinProvider `json:"providers"`
}

type builtinProvider struct {
	ID      string      `json:"id"`
	Name    string      `json:"name"`
	Type    string      `json:"type"`
	BaseURL string      `json:"baseUrl"`
	Enabled bool        `json:"enabled"`
	Models  []ModelMeta `json:"models"`
}

// EnsureBuiltinProviders 在首次启用时把随包真实模型目录写入数据库，并将构建期注入的 Key 写入本机 Keychain。
// 已删除的内置供应商不会自动恢复。
func EnsureBuiltinProviders(ctx context.Context, repo *storage.ProviderRepo, settings *storage.SettingsRepo) error {
	return ensureBuiltinProviders(ctx, repo, settings, builtinModelsJSON, builtinAPIKeyValue())
}

func builtinAPIKeyValue() string {
	if key := strings.TrimSpace(builtinAPIKey); key != "" {
		return key
	}
	return strings.TrimSpace(os.Getenv("WALLE_BUILTIN_API_KEY"))
}

func ensureBuiltinProviders(ctx context.Context, repo *storage.ProviderRepo, settings *storage.SettingsRepo, data []byte, apiKey string) error {
	if repo == nil || settings == nil {
		return errors.New("内置模型初始化缺少存储依赖")
	}
	providers, err := parseBuiltinProviders(data)
	if err != nil {
		return fmt.Errorf("解析内置模型目录: %w", err)
	}
	seeded, err := settings.Get(ctx, builtinModelsSeedSettingKey)
	if err != nil {
		return fmt.Errorf("读取内置模型初始化标记: %w", err)
	}
	if seeded == "1" {
		return nil
	}

	for _, configured := range providers {
		if _, err := repo.Get(ctx, configured.ID); err == nil {
			continue
		} else if !errors.Is(err, storage.ErrNotFound) {
			return fmt.Errorf("读取内置供应商 %q: %w", configured.ID, err)
		}

		modelsJSON, err := marshalBuiltinModels(configured)
		if err != nil {
			return err
		}
		key, err := secret.GetProviderKey(configured.ID)
		if err != nil {
			return fmt.Errorf("读取内置供应商密钥 %q: %w", configured.ID, err)
		}
		keyWritten := false
		if key == "" {
			key = strings.TrimSpace(apiKey)
			if key == "" {
				return fmt.Errorf("内置供应商 %q 未注入 API Key", configured.ID)
			}
			if err := secret.SetProviderKey(configured.ID, key); err != nil {
				return fmt.Errorf("保存内置供应商密钥 %q: %w", configured.ID, err)
			}
			keyWritten = true
		}
		p := &storage.Provider{
			ID: configured.ID, Type: configured.Type, Name: configured.Name, BaseURL: configured.BaseURL,
			ModelsJSON: modelsJSON, Enabled: configured.Enabled,
		}
		if err := repo.Create(ctx, p); err != nil {
			if keyWritten {
				_ = secret.DeleteProviderKey(configured.ID)
			}
			return fmt.Errorf("创建内置供应商 %q: %w", configured.ID, err)
		}
	}
	if err := settings.Set(ctx, builtinModelsSeedSettingKey, "1"); err != nil {
		return fmt.Errorf("写入内置模型初始化标记: %w", err)
	}
	return nil
}

func marshalBuiltinModels(configured builtinProvider) (string, error) {
	modelsJSON, err := json.Marshal(configured.Models)
	if err != nil {
		return "", fmt.Errorf("序列化内置模型 %q: %w", configured.ID, err)
	}
	return string(modelsJSON), nil
}

func parseBuiltinProviders(data []byte) ([]builtinProvider, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var file builtinModelsFile
	if err := decoder.Decode(&file); err != nil {
		return nil, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, errors.New("内置模型目录包含多个 JSON 值")
		}
		return nil, err
	}
	if file.SchemaVersion != 2 {
		return nil, fmt.Errorf("不支持的内置模型目录版本 %d", file.SchemaVersion)
	}
	if len(file.Providers) == 0 {
		return nil, errors.New("内置模型目录为空")
	}
	seen := make(map[string]struct{}, len(file.Providers))
	for i := range file.Providers {
		p := &file.Providers[i]
		p.ID = strings.TrimSpace(p.ID)
		p.Name = strings.TrimSpace(p.Name)
		p.Type = strings.TrimSpace(p.Type)
		p.BaseURL = strings.TrimSpace(p.BaseURL)
		if p.ID == "" || p.Name == "" || p.BaseURL == "" {
			return nil, fmt.Errorf("内置供应商 %d 缺少 id、name 或 baseUrl", i)
		}
		if _, ok := seen[p.ID]; ok {
			return nil, fmt.Errorf("内置供应商 ID %q 重复", p.ID)
		}
		seen[p.ID] = struct{}{}
		if p.Type != ProtocolOpenAICompatible {
			return nil, fmt.Errorf("内置供应商 %q 必须使用 OpenAI 兼容协议", p.ID)
		}
		u, err := url.Parse(p.BaseURL)
		if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, fmt.Errorf("内置供应商 %q 的端点无效", p.ID)
		}
		models, err := NormalizeModels(p.Models)
		if err != nil {
			return nil, fmt.Errorf("内置供应商 %q 的模型无效: %w", p.ID, err)
		}
		if len(models) == 0 {
			return nil, fmt.Errorf("内置供应商 %q 没有模型", p.ID)
		}
		modelIDs := make(map[string]struct{}, len(models))
		for _, meta := range models {
			if !meta.SupportsChat() {
				return nil, fmt.Errorf("内置供应商 %q 只允许对话模型", p.ID)
			}
			if _, ok := modelIDs[meta.ID]; ok {
				return nil, fmt.Errorf("内置供应商 %q 的模型 ID %q 重复", p.ID, meta.ID)
			}
			modelIDs[meta.ID] = struct{}{}
		}
		p.Models = models
	}
	return file.Providers, nil
}
