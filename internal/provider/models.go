package provider

import (
	"fmt"
	"slices"
	"strings"
)

const (
	// ModelTypeChat 表示模型用于对话生成。
	ModelTypeChat = "chat"
	// ModelTypeEmbedding 表示模型用于文本向量化。
	ModelTypeEmbedding = "embedding"
)

// ModelMeta 描述一个模型的元信息（用途/上下文长度/能力位/推理强度）。
type ModelMeta struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Type             string   `json:"type,omitempty"` // chat / embedding；空值兼容旧配置
	ContextWindow    int      `json:"contextWindow"`
	InputTokenLimit  int      `json:"inputTokenLimit,omitempty"`
	OutputTokenLimit int      `json:"outputTokenLimit,omitempty"`
	Capabilities     []string `json:"capabilities"` // tools / vision / reasoning
	InputModalities  []string `json:"inputModalities,omitempty"`
	ImageOverride    string   `json:"imageOverride,omitempty"`
	ReasoningEfforts []string `json:"reasoningEfforts,omitempty"`
	ReasoningEffort  string   `json:"reasoningEffort,omitempty"`
	ReasoningSummary bool     `json:"reasoningSummary,omitempty"`
}

// SupportsChat 判断模型是否可用于对话；旧版未分类模型按对话模型兼容。
func (m ModelMeta) SupportsChat() bool {
	return m.Type == "" || m.Type == ModelTypeChat
}

// SupportsEmbedding 判断模型是否明确用于嵌入；旧版未分类模型由引用校验层单独兼容。
func (m ModelMeta) SupportsEmbedding() bool {
	return m.Type == ModelTypeEmbedding
}

// ImageSupport 本地选择优先于目录；缺少目录的旧账号只采信已有的视觉能力。
func (m ModelMeta) ImageSupport() string {
	switch m.ImageOverride {
	case "allow":
		return "supported"
	case "deny":
		return "unsupported"
	}
	if len(m.InputModalities) > 0 {
		if slices.Contains(m.InputModalities, "image") {
			return "supported"
		}
		return "unsupported"
	}
	if slices.Contains(m.Capabilities, "vision") {
		return "supported"
	}
	return "unknown"
}

// NormalizeModels 校验并规范化模型元数据。推理强度由模型自行声明，默认值必须落在支持列表内。
func NormalizeModels(models []ModelMeta) ([]ModelMeta, error) {
	out := make([]ModelMeta, len(models))
	copy(out, models)
	for i := range out {
		out[i].Type = strings.TrimSpace(out[i].Type)
		if out[i].Type != "" && out[i].Type != ModelTypeChat && out[i].Type != ModelTypeEmbedding {
			return nil, fmt.Errorf("模型 %q 的用途 %q 无效", out[i].ID, out[i].Type)
		}
		if v := out[i].ImageOverride; v != "" && v != "allow" && v != "deny" {
			return nil, fmt.Errorf("模型 %q 的图片输入设置无效", out[i].ID)
		}
		efforts := make([]string, 0, len(out[i].ReasoningEfforts))
		for _, raw := range out[i].ReasoningEfforts {
			effort := strings.TrimSpace(raw)
			if effort == "" {
				continue
			}
			if !validReasoningEffort(effort) {
				return nil, fmt.Errorf("模型 %q 的推理强度 %q 不合法", out[i].ID, raw)
			}
			duplicate := false
			for _, existing := range efforts {
				if existing == effort {
					duplicate = true
					break
				}
			}
			if !duplicate {
				efforts = append(efforts, effort)
			}
		}
		out[i].ReasoningEfforts = efforts
		out[i].ReasoningEffort = strings.TrimSpace(out[i].ReasoningEffort)
		if out[i].ReasoningEffort != "" && !containsString(efforts, out[i].ReasoningEffort) {
			return nil, fmt.Errorf("模型 %q 的默认推理强度 %q 不在支持列表内", out[i].ID, out[i].ReasoningEffort)
		}
	}
	return out, nil
}

func validReasoningEffort(effort string) bool {
	if len(effort) > 32 {
		return false
	}
	for _, r := range effort {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// ProviderTemplate 是内置的端点模板，用户选模板填 Key 即用。
type ProviderTemplate struct {
	Type        string      `json:"type"`
	Name        string      `json:"name"`
	BaseURL     string      `json:"baseUrl"`
	NeedKey     bool        `json:"needKey"`
	Models      []ModelMeta `json:"models"`
	Description string      `json:"description"`
}

const openAIBaseURL = "https://api.openai.com/v1"

// Templates 返回内置端点模板（M1：全部为 OpenAI 兼容协议）。
func Templates() []ProviderTemplate {
	return []ProviderTemplate{
		{
			Type: "openai-compatible", Name: "DeepSeek", BaseURL: "https://api.deepseek.com", NeedKey: true,
			Description: "DeepSeek 官方 API（V3/R1 系列）",
			Models: []ModelMeta{
				{ID: "deepseek-chat", Name: "DeepSeek Chat", Type: ModelTypeChat, ContextWindow: 65536, Capabilities: []string{"tools"}},
				{ID: "deepseek-reasoner", Name: "DeepSeek Reasoner", Type: ModelTypeChat, ContextWindow: 65536, Capabilities: []string{"tools", "reasoning"}},
			},
		},
		{
			Type: "openai-compatible", Name: "智谱 GLM", BaseURL: "https://open.bigmodel.cn/api/paas/v4", NeedKey: true,
			Description: "智谱开放平台（GLM 系列）",
			Models: []ModelMeta{
				{ID: "glm-5", Name: "GLM-5", Type: ModelTypeChat, ContextWindow: 131072, Capabilities: []string{"tools"}},
			},
		},
		{
			Type: "openai-compatible", Name: "Kimi", BaseURL: "https://api.moonshot.cn/v1", NeedKey: true,
			Description: "Moonshot Kimi API",
			Models: []ModelMeta{
				{ID: "kimi-k3", Name: "Kimi K3", Type: ModelTypeChat, ContextWindow: 131072, Capabilities: []string{"tools"}},
			},
		},
		{
			Type: "openai-compatible", Name: "OpenAI", BaseURL: openAIBaseURL, NeedKey: true,
			Description: "OpenAI 官方 API",
			Models: []ModelMeta{
				{ID: "gpt-5", Name: "GPT-5", Type: ModelTypeChat, ContextWindow: 200000, Capabilities: []string{"tools", "vision", "reasoning"}, ReasoningEfforts: []string{"low", "medium", "high"}, ReasoningEffort: "medium"},
				{ID: "text-embedding-3-small", Name: "Text Embedding 3 Small", Type: ModelTypeEmbedding, ContextWindow: 8191, Capabilities: []string{}},
			},
		},
		{
			Type: "openai-compatible", Name: "Ollama (本地)", BaseURL: "http://localhost:11434/v1", NeedKey: false,
			Description: "本地 Ollama 的 OpenAI 兼容端点，完全离线",
			Models:      []ModelMeta{},
		},
	}
}
