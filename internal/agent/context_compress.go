package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"walle-agent/internal/provider"
	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/adk/middlewares/reduction"
	"github.com/cloudwego/eino/adk/middlewares/summarization"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// 上下文策略按 Run 创建，在 ADK 每次准备模型请求时执行。
const (
	settingContextCompressEnabled = "context.compressEnabled" // "0" 关闭，缺省开
	settingContextMaxTokens       = "context.maxTokens"       // 估算 token 上限；缺省按模型 contextWindow 80%
	settingContextKeepTurns       = "context.keepTurns"       // 保留的最近对话轮数，缺省 4
	settingContextSummarizeModel  = "context.summarizeModel"  // 摘要模型引用；缺省沿用当前模型

	defaultKeepTurns       = 4
	defaultContextWindow   = 32000 // 未知模型 contextWindow 时的保守缺省
	contextSummaryPrompt   = "用不超过 500 字概括以下对话历史的关键决策与状态"
	maxContextSummaryChars = 500
	contextSummaryTimeout  = 60 * time.Second
)

// CompressSettings 上下文压缩配置（settings context.* 的解析形态，M6 T8）。
type CompressSettings struct {
	Enabled        bool
	MaxTokens      int    // >0 时优先于模型 contextWindow 推导
	KeepTurns      int    // 保留的最近对话轮数（user+assistant 一对为一轮）
	SummarizeModel string // 摘要模型引用；留空沿用当前模型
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

var (
	errContextWindow  = &provider.ClassifiedError{Code: provider.ErrorContextWindow, Message: "当前输入预计已占满模型上下文窗口，请缩小读取范围或精简输入后继续。"}
	errContextSummary = &provider.ClassifiedError{Code: provider.ErrorContextSummary, Message: "上下文整理失败，已保留进度。请检查模型配置后继续。"}
)

// 单次请求的上下文窗口和独立输入上限，零值表示供应商未提供该限制。
type modelLimits struct{ window, input, output int }

func (l modelLimits) fits(tokens int) bool {
	return (l.window <= 0 || tokens < l.window) && (l.input <= 0 || tokens <= l.input)
}

func (l modelLimits) threshold(configured int) int {
	window := l.window
	if window <= 0 {
		window = defaultContextWindow
	}
	n := window * 8 / 10
	if configured > 0 {
		n = configured
	}
	if l.window > 0 {
		n = min(n, l.window-1)
	}
	if l.input > 0 {
		n = min(n, l.input)
	}
	return max(1, n)
}

func toolCallTokens(calls []schema.ToolCall) int {
	total := 0
	for _, call := range calls {
		total += provider.EstimateTextTokens(call.Function.Name) + provider.EstimateTextTokens(call.Function.Arguments)
	}
	return total
}

func estimateTokens(msgs []*schema.Message) int {
	total := 0
	for _, m := range msgs {
		if m != nil {
			total += 4 + provider.EstimateTextTokens(m.Content) + toolCallTokens(m.ToolCalls)
			for _, part := range m.UserInputMultiContent {
				total += provider.EstimateTextTokens(part.Text)
				if part.Image != nil && part.Image.Base64Data != nil {
					total += provider.EstimateImageTokens(*part.Image.Base64Data)
				}
			}
		}
	}
	return total
}

func toolTokens(tools []*schema.ToolInfo) (int, error) {
	if len(tools) == 0 {
		return 0, nil
	}
	encoded, err := json.Marshal(tools)
	if err != nil {
		return 0, fmt.Errorf("估算工具定义: %w", err)
	}
	return provider.EstimateTextTokens(string(encoded)), nil
}

// 每个 Run 独占中间件。先由 Eino 按调用 ID 清理旧工具批次，再处理仍超出阈值的历史。
func (e *Engine) contextHandlers(ctx context.Context, ref string, cm model.ToolCallingChatModel, limits modelLimits, options RunOptions, onSummaryStarted func()) ([]adk.ChatModelAgentMiddleware, error) {
	cfg := e.loadCompressSettings(ctx)
	if !cfg.Enabled || options.fullAccess != nil || options.Source == storage.RunSourceCompare {
		setUsageCompression(ctx, "disabled")
		return nil, nil
	}
	threshold := limits.threshold(cfg.MaxTokens)
	reduce, err := reduction.New(ctx, &reduction.Config{
		SkipTruncation:            true, // 不将工具输出另存到宿主文件系统。
		ClearAtLeastTokens:        1,
		ClearRetentionSuffixLimit: 1,
		MaxTokensForClear:         int64(threshold),
		TokenCounter: func(_ context.Context, msgs []*schema.Message, tools []*schema.ToolInfo) (int64, error) {
			extra, err := toolTokens(tools)
			return int64(estimateTokens(msgs) + extra), err
		},
		ClearPostProcess: func(ctx context.Context, _ *adk.ChatModelAgentState) context.Context {
			setUsageCompression(ctx, "applied")
			return ctx
		},
	})
	if err != nil {
		return nil, err
	}
	// 固定模型和 Goal 复用原实例，摘要沿用端点授权并计入目标用量。
	if options.PinModel || cfg.SummarizeModel == "" || options.tokenBudget != nil {
		cfg.SummarizeModel = ref
	} else if cfg.SummarizeModel != ref {
		cm = nil
	}
	setUsageCompression(ctx, "not_needed")
	return []adk.ChatModelAgentMiddleware{reduce, &historyPolicy{engine: e, cfg: cfg, model: cm, limits: limits, threshold: threshold, onSummaryStarted: onSummaryStarted}}, nil
}

type historyPolicy struct {
	adk.BaseChatModelAgentMiddleware
	engine           *Engine
	cfg              CompressSettings
	model            model.ToolCallingChatModel
	limits           modelLimits
	threshold        int
	onSummaryStarted func()
	// 同一 Run 的历史前缀只处理一次，后续轮次由 reduction 处理新增的工具结果。
	summaryAttempted bool
	summaryErr       error
}

func (p *historyPolicy) BeforeModelRewriteState(ctx context.Context, state *adk.ChatModelAgentState, _ *adk.ModelContext) (context.Context, *adk.ChatModelAgentState, error) {
	extra, err := toolTokens(state.ToolInfos)
	if err != nil {
		return ctx, nil, err
	}
	msgs, err := p.compact(ctx, state.Messages, extra)
	if err != nil {
		return ctx, nil, err
	}
	state.Messages = msgs
	return ctx, state, nil
}

// 只改写传给模型的消息，保留原始会话、工作项和工具执行回执。
func (p *historyPolicy) compact(ctx context.Context, msgs []*schema.Message, extra int) ([]*schema.Message, error) {
	size := estimateTokens(msgs) + extra
	if size <= p.threshold {
		return msgs, nil
	}
	if !p.summaryAttempted {
		start, end := historyRange(msgs, p.cfg.KeepTurns, p.threshold-extra)
		if end > start {
			p.summaryAttempted = true
			if p.onSummaryStarted != nil {
				p.onSummaryStarted()
			}
			msgs, p.summaryErr = p.summarize(ctx, msgs, start, end, size)
			if p.summaryErr != nil {
				setUsageCompression(ctx, "failed")
			}
			size = estimateTokens(msgs) + extra
		}
	}
	if p.limits.fits(size) {
		return msgs, nil
	}
	reduced := fitToolResults(ctx, msgs, p.threshold-extra)
	if p.limits.fits(estimateTokens(reduced) + extra) {
		return reduced, nil
	}
	if p.summaryErr != nil {
		return nil, fmt.Errorf("%w: %w", errContextSummary, p.summaryErr)
	}
	return nil, errContextWindow
}

func historyRange(msgs []*schema.Message, keepTurns, limit int) (int, int) {
	start := 0
	for start < len(msgs) && msgs[start] != nil && msgs[start].Role == schema.System {
		start++
	}
	end := len(msgs)
	for i, m := range msgs[start:] {
		if !plainHistory(m) {
			end = start + i
			break
		}
	}
	cut := max(start, end-2*keepTurns)
	// 近期原文也放不下时，优先保留当前指令和独立的任务检查点。
	if end > start && estimateTokens(msgs[cut:]) > limit {
		cut = latestInputStart(msgs[start:end]) + start
	}
	return start, cut
}

// 续作检查点紧挨用户最新指令插入，须一并保留。
func latestInputStart(text []*schema.Message) int {
	cut := len(text) - 1
	for cut > 0 && text[cut].Role != schema.User {
		cut--
	}
	if cut > 0 && text[cut-1].Role == schema.User {
		cut--
	}
	return cut
}

func plainHistory(m *schema.Message) bool {
	return m != nil && (m.Role == schema.User || m.Role == schema.Assistant) && len(m.ToolCalls) == 0 && len(m.MultiContent) == 0 && len(m.UserInputMultiContent) == 0 && len(m.AssistantGenMultiContent) == 0
}

// Eino 保留最近批次。若该批次本身过大，只缩短供模型阅读的结果副本，不改写调用和持久证据。
func fitToolResults(ctx context.Context, msgs []*schema.Message, limit int) []*schema.Message {
	tools := 0
	for _, m := range msgs {
		if m.Role == schema.Tool {
			tools++
			limit -= 4
		} else {
			limit -= estimateTokens([]*schema.Message{m})
		}
	}
	if tools == 0 || limit <= 0 {
		return msgs
	}
	out := slices.Clone(msgs)
	const notice = "…（工具结果已节选，勿重复执行已完成的操作）"
	perTool := max(0, limit/tools-utf8.RuneCountInString(notice))
	for i, m := range msgs {
		if m.Role == schema.Tool && provider.EstimateTextTokens(m.Content) > perTool {
			copy := *m
			copy.Content = contextExcerpt(m.Content, perTool) + notice
			out[i] = &copy
			setUsageCompression(ctx, "applied")
		}
	}
	return out
}

func (p *historyPolicy) summarize(ctx context.Context, msgs []*schema.Message, start, end, size int) ([]*schema.Message, error) {
	cm := p.model
	if cm == nil {
		var err error
		cm, err = p.engine.summarizeModel(ctx, p.cfg)
		if err != nil {
			return msgs, err
		}
	}
	sumCtx, cancel := context.WithTimeout(ctx, contextSummaryTimeout)
	defer cancel()
	sumCtx = provider.WithUsagePurpose(sumCtx, "history_summary", p.cfg.SummarizeModel)
	mw, err := summarization.New(sumCtx, &summarization.Config{
		Model:        cm,
		Trigger:      &summarization.TriggerCondition{ContextTokens: p.threshold},
		ModelOptions: []model.Option{model.WithMaxTokens(maxContextSummaryChars)},
		TokenCounter: func(context.Context, *summarization.TokenCounterInput) (int, error) { return size, nil },
		GenModelInput: func(_ context.Context, _, _ *schema.Message, original []*schema.Message) ([]*schema.Message, error) {
			var text strings.Builder
			for _, m := range original[start:end] {
				fmt.Fprintf(&text, "%s: %s\n", m.Role, m.Content)
			}
			return []*schema.Message{schema.SystemMessage(contextSummaryPrompt), schema.UserMessage(contextExcerpt(text.String(), p.threshold))}, nil
		},
		Finalize: func(_ context.Context, original []*schema.Message, reply *schema.Message) ([]*schema.Message, error) {
			if reply == nil || strings.TrimSpace(reply.Content) == "" {
				return nil, errContextSummary
			}
			summary := schema.UserMessage("【上下文压缩摘要】" + truncateStr(reply.Content, maxContextSummaryChars))
			return slices.Replace(slices.Clone(original), start, end, summary), nil
		},
	})
	if err != nil {
		return msgs, err
	}
	_, result, err := mw.BeforeModelRewriteState(sumCtx, &adk.ChatModelAgentState{Messages: msgs}, nil)
	if err != nil {
		return msgs, err
	}
	setUsageCompression(ctx, "applied")
	return result.Messages, nil
}

// 过长的文本同时保留开头和末尾，命令结论通常在最后。
func contextExcerpt(text string, limit int) string {
	if provider.EstimateTextTokens(text) <= limit {
		return text
	}
	const marker = "\n…（中间内容已省略）…\n"
	n := max(0, (limit-utf8.RuneCountInString(marker))/2)
	chars := []rune(text)
	return string(chars[:n]) + marker + string(chars[len(chars)-n:])
}

// summarizeModel 只在普通对话显式指定其他摘要模型或故障转移时延迟加载。
func (e *Engine) summarizeModel(ctx context.Context, cfg CompressSettings) (model.ToolCallingChatModel, error) {
	providerID, modelID, err := ParseModelRef(cfg.SummarizeModel)
	if err != nil {
		return nil, err
	}
	return e.chatModel(ctx, providerID, modelID)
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
