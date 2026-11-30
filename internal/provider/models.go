package provider

// ModelMeta 描述一个模型的元信息（上下文长度/能力位）。
type ModelMeta struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	ContextWindow int      `json:"contextWindow"`
	Capabilities  []string `json:"capabilities"` // tools / vision / reasoning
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

// Templates 返回内置端点模板（M1：全部为 OpenAI 兼容协议）。
func Templates() []ProviderTemplate {
	return []ProviderTemplate{
		{
			Type: "openai-compatible", Name: "DeepSeek", BaseURL: "https://api.deepseek.com", NeedKey: true,
			Description: "DeepSeek 官方 API（V3/R1 系列）",
			Models: []ModelMeta{
				{ID: "deepseek-chat", Name: "DeepSeek Chat", ContextWindow: 65536, Capabilities: []string{"tools"}},
				{ID: "deepseek-reasoner", Name: "DeepSeek Reasoner", ContextWindow: 65536, Capabilities: []string{"tools", "reasoning"}},
			},
		},
		{
			Type: "openai-compatible", Name: "智谱 GLM", BaseURL: "https://open.bigmodel.cn/api/paas/v4", NeedKey: true,
			Description: "智谱开放平台（GLM 系列）",
			Models: []ModelMeta{
				{ID: "glm-5", Name: "GLM-5", ContextWindow: 131072, Capabilities: []string{"tools"}},
			},
		},
		{
			Type: "openai-compatible", Name: "Kimi", BaseURL: "https://api.moonshot.cn/v1", NeedKey: true,
			Description: "Moonshot Kimi API",
			Models: []ModelMeta{
				{ID: "kimi-k3", Name: "Kimi K3", ContextWindow: 131072, Capabilities: []string{"tools"}},
			},
		},
		{
			Type: "openai-compatible", Name: "OpenAI", BaseURL: "https://api.openai.com/v1", NeedKey: true,
			Description: "OpenAI 官方 API",
			Models: []ModelMeta{
				{ID: "gpt-5", Name: "GPT-5", ContextWindow: 200000, Capabilities: []string{"tools", "vision"}},
			},
		},
		{
			Type: "openai-compatible", Name: "Ollama (本地)", BaseURL: "http://localhost:11434/v1", NeedKey: false,
			Description: "本地 Ollama 的 OpenAI 兼容端点，完全离线",
			Models:      []ModelMeta{},
		},
	}
}
