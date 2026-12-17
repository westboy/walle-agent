// Package provider 连接模型端点，并将公开目录映射为本地模型元数据。
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// ModelCatalog 是一次显式同步得到的目录，和用户配置的账号相互独立。
type ModelCatalog struct {
	UpdatedAt string            `json:"updatedAt"`
	Providers []CatalogProvider `json:"providers"`
}

// CatalogProvider 使用目录标识区分同一厂商的不同地区和套餐。
type CatalogProvider struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	BaseURL string         `json:"baseUrl"`
	Models  []CatalogModel `json:"models"`
}

// CatalogModel 中的每百万 Token 参考价仅用于选型，未知价格与零价分开。
type CatalogModel struct {
	Meta        ModelMeta `json:"meta"`
	InputPrice  *float64  `json:"inputPrice,omitempty"`
	OutputPrice *float64  `json:"outputPrice,omitempty"`
}

type directoryProvider struct {
	Name, API, NPM string
	Models         map[string]directoryModel
}

type directoryModel struct {
	Name, Type, Status string
	Provider           struct{ NPM string }
	Limit              struct{ Context, Input, Output int }
	Cost               struct{ Input, Output *float64 }
	Modalities         struct{ Input, Output []string }
	ToolCall           bool `json:"tool_call"`
	Reasoning          bool
	Options            []struct {
		Type   string
		Values []string
	} `json:"reasoning_options"`
}

// FetchModelCatalog 只访问固定的公开目录，不经过带有用户凭据的推理客户端。
func FetchModelCatalog(ctx context.Context) (*ModelCatalog, error) {
	const maxBytes = 24 << 20
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://models.dev/api.json", nil)
	if err != nil {
		return nil, err
	}
	client := http.Client{Timeout: 25 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接 models.dev: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("models.dev 请求失败 (HTTP %d)", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取模型目录: %w", err)
	}
	if len(raw) > maxBytes {
		return nil, errors.New("模型目录超出大小限制")
	}
	providers, err := parseModelCatalog(raw)
	if err != nil {
		return nil, err
	}
	return &ModelCatalog{UpdatedAt: time.Now().UTC().Format(time.RFC3339), Providers: providers}, nil
}

func openAIProtocol(npm string) bool {
	return npm == "@ai-sdk/openai-compatible" || npm == "@ai-sdk/openai"
}

func (p directoryProvider) endpoint(id string) string {
	if !openAIProtocol(p.NPM) {
		return ""
	}
	if id == "openai" && p.API == "" {
		return openAIBaseURL
	}
	u, err := url.Parse(p.API)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(p.API, "{}") {
		return ""
	}
	return strings.TrimRight(p.API, "/")
}

func parseModelCatalog(raw []byte) ([]CatalogProvider, error) {
	var entries map[string]directoryProvider
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("解析 models.dev 目录: %w", err)
	}
	var result []CatalogProvider
	for id, p := range entries {
		endpoint := p.endpoint(id)
		if endpoint == "" {
			continue
		}
		group := CatalogProvider{ID: id, Name: p.Name, BaseURL: endpoint}
		if group.Name == "" {
			group.Name = id
		}
		for modelID, m := range p.Models {
			if !m.supported() {
				continue
			}
			meta := m.metadata(modelID)
			group.Models = append(group.Models, CatalogModel{Meta: meta, InputPrice: m.Cost.Input, OutputPrice: m.Cost.Output})
		}
		if len(group.Models) == 0 {
			continue
		}
		slices.SortFunc(group.Models, func(a, b CatalogModel) int { return strings.Compare(a.Meta.ID, b.Meta.ID) })
		result = append(result, group)
	}
	if len(result) == 0 {
		return nil, errors.New("models.dev 目录中未找到兼容的对话或嵌入模型")
	}
	slices.SortFunc(result, func(a, b CatalogProvider) int { return strings.Compare(a.ID, b.ID) })
	return result, nil
}

func (m directoryModel) supported() bool {
	if m.Status == "deprecated" || (m.Provider.NPM != "" && !openAIProtocol(m.Provider.NPM)) {
		return false
	}
	switch m.Type {
	case "", ModelTypeChat:
		return len(m.Modalities.Output) == 0 || slices.Contains(m.Modalities.Output, "text")
	case ModelTypeEmbedding:
		return true
	default:
		return false
	}
}

func (m directoryModel) metadata(id string) ModelMeta {
	modelType := m.Type
	if modelType == "" {
		modelType = ModelTypeChat
	}
	meta := ModelMeta{ID: id, Name: m.Name, Type: modelType, ContextWindow: m.Limit.Context, InputTokenLimit: m.Limit.Input, OutputTokenLimit: m.Limit.Output, Capabilities: []string{}}
	meta.InputModalities = m.Modalities.Input
	if meta.Name == "" {
		meta.Name = id
	}
	if m.ToolCall {
		meta.Capabilities = append(meta.Capabilities, "tools")
	}
	if slices.Contains(m.Modalities.Input, "image") {
		meta.Capabilities = append(meta.Capabilities, "vision")
	}
	if m.Reasoning {
		meta.Capabilities = append(meta.Capabilities, "reasoning")
		// 开关和预算不是 reasoning_effort，不能据此猜测低、中、高档位。
		for _, opt := range m.Options {
			if opt.Type == "effort" {
				meta.ReasoningEfforts = opt.Values
				break
			}
		}
	}
	return meta
}
