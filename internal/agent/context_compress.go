package agent

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"walle-agent/internal/provider"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// M6 T8/D8：上下文压缩。engine.buildMessages 超阈值时，中间历史用小模型摘要压缩，
// 保留 system + 最近 N 轮原文；摘要作为一条 user 消息注入。settings 命名空间 context.*。
const (
	settingContextCompressEnabled = "context.compressEnabled" // "0" 关闭，缺省开
	settingContextMaxTokens       = "context.maxTokens"       // 估算 token 上限；缺省按模型 contextWindow 80%
	settingContextKeepTurns       = "context.keepTurns"       // 保留的最近对话轮数，缺省 4
	settingContextSummarizeModel  = "context.summarizeModel"  // 摘要模型引用；缺省第一个可用模型

	defaultKeepTurns        = 4
	defaultContextWindow    = 32000 // 未知模型 contextWindow 时的保守缺省
	contextSummaryPrompt    = "用不超过 500 字概括以下对话历史的关键决策与状态"
	maxContextSummaryChars  = 500
	contextSummaryTimeout   = 60 * time.Second
	contextSummaryRoleUser  = "user"
	contextSummaryRoleOther = "assistant"
)

// CompressSettings 上下文压缩配置（settings context.* 的解析形态，M6 T8）。
type CompressSettings struct {
	Enabled        bool
	MaxTokens      int    // >0 时优先于模型 contextWindow 推导
	KeepTurns      int    // 保留的最近对话轮数（user+assistant 一对为一轮）
	SummarizeModel string // 摘要模型引用；空 = 第一个可用模型
}

// loadCompressSettings 从 settings 读取压缩配置（缺省：开、按模型窗口推导）。
func (e *Engine) loadCompressSettings(ctx context.Context) CompressSettings {
	cfg := CompressSettings{Enabled: true, KeepTurns: defaultKeepTurns}
	if e.settings == nil {
		return cfg
	}
	if v, err := e.settings.Get(ctx, settingContextCompressEnabled); err == nil && v == "0" {
		cfg.Enabled = false
	}
	if v, err := e.settings.Get(ctx, settingContextKeepTurns); err == nil {
		if n, perr := strconv.Atoi(strings.TrimSpace(v)); perr == nil && n > 0 {
			cfg.KeepTurns = n
		}
	}
	if v, err := e.settings.Get(ctx, settingContextMaxTokens); err == nil {
		if n, perr := strconv.Atoi(strings.TrimSpace(v)); perr == nil && n > 0 {
			cfg.MaxTokens = n
		}
	}
	if v, err := e.settings.Get(ctx, settingContextSummarizeModel); err == nil {
		cfg.SummarizeModel = strings.TrimSpace(v)
	}
	return cfg
}

// resolveMaxTokens 推导压缩阈值：settings 优先，否则按模型 contextWindow 的 80%，未知模型 32000。
func (e *Engine) resolveMaxTokens(ctx context.Context, cfg CompressSettings, providerID, modelID string) int {
	if cfg.MaxTokens > 0 {
		return cfg.MaxTokens
	}
	if e.registry != nil {
		if models, err := e.registry.Models(providerID); err == nil {
			for _, m := range models {
				if m.ID == modelID && m.ContextWindow > 0 {
					return m.ContextWindow * 8 / 10
				}
			}
		}
	}
	return defaultContextWindow * 8 / 10
}

// estimateTokens 以 rune 数粗估 token（M6 T8 约定：不引 tokenizer，保守估重）。
func estimateTokens(msgs []*schema.Message) int {
	total := 0
	for _, m := range msgs {
		if m == nil {
			continue
		}
		total += len([]rune(m.Content))
		for _, tc := range m.ToolCalls {
			total += len([]rune(tc.Function.Name)) + len([]rune(tc.Function.Arguments))
		}
	}
	return total
}

// compressHistory 超窗时压缩中间历史（M6 T8/D8）：
// 保留 system + 最近 keepTurns 轮原文，中间历史经小模型摘要为一条 user 消息。
// 关闭、未超窗、无中间历史或摘要失败时原样返回（降级不改变现有行为）。
func (e *Engine) compressHistory(ctx context.Context, msgs []*schema.Message, cfg CompressSettings, maxTokens int) []*schema.Message {
	if !cfg.Enabled || len(msgs) == 0 {
		setUsageCompression(ctx, "disabled")
		return msgs
	}
	if estimateTokens(msgs) <= maxTokens {
		setUsageCompression(ctx, "not_needed")
		return msgs
	}
	start := 0
	for start < len(msgs) && msgs[start] != nil && msgs[start].Role == schema.System {
		start++
	}
	recentCount := cfg.KeepTurns * 2 // user+assistant 一对为一轮
	if len(msgs)-start <= recentCount {
		setUsageCompression(ctx, "unavailable")
		return msgs // 没有可压缩的中间历史
	}
	split := len(msgs) - recentCount
	middle := msgs[start:split]
	for _, message := range middle {
		if message == nil || message.Role == schema.System {
			setUsageCompression(ctx, "unavailable")
			return msgs
		}
	}
	summary, err := e.summarizeHistory(ctx, cfg, middle)
	if err != nil {
		setUsageCompression(ctx, "failed")
		// 摘要失败保持原样：超窗由模型自身报错，好过静默丢历史
		return msgs
	}
	out := make([]*schema.Message, 0, split-start+1)
	out = append(out, msgs[:start]...)
	out = append(out, schema.UserMessage("【上下文压缩摘要】更早的对话已由小模型摘要压缩：\n"+summary))
	out = append(out, msgs[split:]...)
	setUsageCompression(ctx, "applied")
	return out
}

// summarizeHistory 用小模型生成中间历史摘要（固定 prompt，M6 T8）。
func (e *Engine) summarizeHistory(ctx context.Context, cfg CompressSettings, middle []*schema.Message) (string, error) {
	cm, err := e.summarizeModel(ctx, cfg)
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	for _, m := range middle {
		role := contextSummaryRoleOther
		if m.Role == schema.User {
			role = contextSummaryRoleUser
		}
		fmt.Fprintf(&sb, "%s: %s\n", role, strings.TrimSpace(m.Content))
	}
	sumCtx, cancel := context.WithTimeout(ctx, contextSummaryTimeout)
	defer cancel()
	sumCtx = provider.WithUsagePurpose(sumCtx, "history_summary", cfg.SummarizeModel)
	resp, err := cm.Generate(sumCtx, []*schema.Message{
		schema.SystemMessage(contextSummaryPrompt),
		schema.UserMessage(sb.String()),
	})
	if err != nil {
		return "", fmt.Errorf("摘要生成失败: %w", err)
	}
	out := strings.TrimSpace(resp.Content)
	if out == "" {
		return "", fmt.Errorf("摘要模型返回空内容")
	}
	if runes := []rune(out); len(runes) > maxContextSummaryChars {
		out = string(runes[:maxContextSummaryChars])
	}
	return out, nil
}

// summarizeModel 选择摘要模型：settings 指定优先，否则第一个可用模型（judge 同款策略）。
func (e *Engine) summarizeModel(ctx context.Context, cfg CompressSettings) (model.ToolCallingChatModel, error) {
	if cfg.SummarizeModel != "" {
		providerID, modelID, err := ParseModelRef(cfg.SummarizeModel)
		if err != nil {
			return nil, err
		}
		return e.chatModel(ctx, providerID, modelID)
	}
	if e.registry != nil {
		cm, err := e.registry.FirstChatModel(ctx)
		if err != nil {
			return nil, err
		}
		return cm, nil
	}
	return nil, fmt.Errorf("无可用摘要模型（未配置 context.summarizeModel 且无可用 provider）")
}

// chatModel 创建 ChatModel：测试注入点优先，否则走 provider.Registry（缓存复用）。
func (e *Engine) chatModel(ctx context.Context, providerID, modelID string) (model.ToolCallingChatModel, error) {
	return e.chatModelWithEffort(ctx, providerID, modelID, "")
}

// chatModelWithEffort 创建带本次发送推理强度的 ChatModel；测试注入点忽略该覆盖项。
func (e *Engine) chatModelWithEffort(ctx context.Context, providerID, modelID, reasoningEffort string) (model.ToolCallingChatModel, error) {
	if e.modelFactory != nil {
		return e.modelFactory(providerID, modelID)
	}
	if e.registry == nil {
		return nil, fmt.Errorf("no model source configured")
	}
	return e.registry.ChatModelWithEffort(ctx, providerID, modelID, reasoningEffort)
}
