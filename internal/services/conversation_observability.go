package services

import (
	"context"
	"errors"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
)

// ConversationObservabilityDTO 是选定会话中已提交的用量、上下文和本轮指标。
type ConversationObservabilityDTO struct {
	ConversationID string            `json:"conversationId"`
	Revision       int64             `json:"revision"`
	Session        SessionUsageDTO   `json:"session"`
	Context        *ModelContextDTO  `json:"context,omitempty"`
	Recent         *ModelResponseDTO `json:"recent,omitempty"`
	Run            *ObservedRunDTO   `json:"run,omitempty"`
}

// SessionUsageDTO 按该会话的唯一计量归属汇总可确认的数据。
type SessionUsageDTO struct {
	InputTokens                      *int64             `json:"inputTokens,omitempty"`
	OutputTokens                     *int64             `json:"outputTokens,omitempty"`
	TotalTokens                      *int64             `json:"totalTokens,omitempty"`
	CachedReadTokens                 *int64             `json:"cachedReadTokens,omitempty"`
	CacheWriteTokens                 *int64             `json:"cacheWriteTokens,omitempty"`
	ReasoningTokens                  *int64             `json:"reasoningTokens,omitempty"`
	CacheHitPercent                  *float64           `json:"cacheHitPercent,omitempty"`
	RecordedRequests                 int64              `json:"recordedRequests"`
	IncompleteRequests               int64              `json:"incompleteRequests"`
	LegacyRecords                    int64              `json:"legacyRecords"`
	UnpricedRequests                 int64              `json:"unpricedRequests"`
	LegacyCostUnknownCurrency        *float64           `json:"legacyCostUnknownCurrency,omitempty"`
	LegacyCostUnknownCurrencyRecords int64              `json:"legacyCostUnknownCurrencyRecords"`
	Costs                            []UsageCurrencyDTO `json:"costs"`
	Sources                          []UsageSourceDTO   `json:"sources"`
}

// UsageSourceDTO 展示同一会话中按执行来源和实际模型分组的用量。
type UsageSourceDTO struct {
	Source           string `json:"source"`
	Purpose          string `json:"purpose"`
	ProviderID       string `json:"providerId"`
	Model            string `json:"model"`
	RecordedRequests int64  `json:"recordedRequests"`
	InputTokens      *int64 `json:"inputTokens,omitempty"`
	OutputTokens     *int64 `json:"outputTokens,omitempty"`
}

// UsageCurrencyDTO 是同币种下已计价请求的估算费用。
type UsageCurrencyDTO struct {
	Currency string  `json:"currency"`
	Amount   float64 `json:"amount"`
}

// ModelContextDTO 只使用一次实际请求和当时模型的窗口元数据。
type ModelContextDTO struct {
	RunID                string `json:"runId"`
	RequestID            string `json:"requestId"`
	ProviderID           string `json:"providerId"`
	Model                string `json:"model"`
	ModelRef             string `json:"modelRef"`
	Status               string `json:"status"`
	AtMS                 int64  `json:"atMs"`
	InputTokens          *int64 `json:"inputTokens,omitempty"`
	EstimatedInputTokens *int64 `json:"estimatedInputTokens,omitempty"`
	ReportedInputTokens  *int64 `json:"reportedInputTokens,omitempty"`
	WindowTokens         *int64 `json:"windowTokens,omitempty"`
	InputLimitTokens     *int64 `json:"inputLimitTokens,omitempty"`
	ReservedOutputTokens *int64 `json:"reservedOutputTokens,omitempty"`
	RemainingTokens      *int64 `json:"remainingTokens,omitempty"`
	Source               string `json:"source"`
	WindowSource         string `json:"windowSource"`
	Compression          string `json:"compression"`
}

// ModelResponseDTO 是最近一次已观测响应的用量，未知项留空。
type ModelResponseDTO struct {
	RunID            string   `json:"runId"`
	RequestID        string   `json:"requestId"`
	ProviderID       string   `json:"providerId"`
	Model            string   `json:"model"`
	Status           string   `json:"status"`
	AtMS             int64    `json:"atMs"`
	InputTokens      *int64   `json:"inputTokens,omitempty"`
	OutputTokens     *int64   `json:"outputTokens,omitempty"`
	CachedReadTokens *int64   `json:"cachedReadTokens,omitempty"`
	CacheWriteTokens *int64   `json:"cacheWriteTokens,omitempty"`
	ReasoningTokens  *int64   `json:"reasoningTokens,omitempty"`
	CacheHitPercent  *float64 `json:"cacheHitPercent,omitempty"`
}

// ObservedRunDTO 保存一轮执行的可比较测速样本和时间。
type ObservedRunDTO struct {
	RunID                   string   `json:"runId"`
	Source                  string   `json:"source"`
	Running                 bool     `json:"running"`
	FirstReplyMS            *int64   `json:"firstReplyMs,omitempty"`
	ElapsedMS               *int64   `json:"elapsedMs,omitempty"`
	OutputTokensPerSecond   *float64 `json:"outputTokensPerSecond,omitempty"`
	EndToEndTokensPerSecond *float64 `json:"endToEndTokensPerSecond,omitempty"`
	SampleOutputTokens      *int64   `json:"sampleOutputTokens,omitempty"`
	SampleDurationMS        *int64   `json:"sampleDurationMs,omitempty"`
	SampleCount             int64    `json:"sampleCount"`
	RequestCount            int64    `json:"requestCount"`
	SpeedSource             string   `json:"speedSource"`
}

// ContextEntryDTO 引用会话中已有的可见消息或工具摘要。
type ContextEntryDTO struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Text      string `json:"text"`
	MessageID string `json:"messageId"`
	RunID     string `json:"runId"`
	CreatedAt string `json:"createdAt"`
}

// ContextEntryPageDTO 包含分页内容及各类记录的计数。
type ContextEntryPageDTO struct {
	Items          []ContextEntryDTO `json:"items"`
	Total          int64             `json:"total"`
	UserCount      int64             `json:"userCount"`
	AssistantCount int64             `json:"assistantCount"`
	ToolCount      int64             `json:"toolCount"`
}

type observabilityModelCatalog interface {
	Models(providerID string) ([]provider.ModelMeta, error)
}

// ConfigureConversationObservability 装配只读会话指标入口。
func ConfigureConversationObservability(chat *ChatService, repo *storage.UsageRepo, models observabilityModelCatalog) {
	chat.usageRepo, chat.models = repo, models
}

// GetConversationObservability 读取当前会话的一致快照，不发起模型请求。
func (s *ChatService) GetConversationObservability(conversationID, runID, modelRef string) (*ConversationObservabilityDTO, error) {
	if s.usageRepo == nil {
		return nil, errors.New("当前实例没有会话指标数据")
	}
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	current, err := s.usageRepo.GetConversationObservability(op.Context, conversationID, runID)
	if err != nil {
		return nil, err
	}
	result := &ConversationObservabilityDTO{
		ConversationID: current.ConversationID, Revision: current.Revision,
		Session: sessionUsageDTO(current.Totals, current.Sources), Run: observedRunDTO(current.Run),
		Context: modelContextDTO(current.Context), Recent: modelResponseDTO(current.LatestResponse),
	}
	if result.Context == nil {
		if modelRef == "" {
			conversation, err := s.convRepo.Get(op.Context, conversationID)
			if err != nil {
				return nil, err
			}
			modelRef = conversation.ModelID
		}
		result.Context = s.configuredModelContext(modelRef)
	}
	return result, nil
}

// ListConversationContextEntries 分页查看当前会话已保存的消息和工具摘要。
func (s *ChatService) ListConversationContextEntries(conversationID, role string, offset, limit int) (*ContextEntryPageDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	page, err := s.msgRepo.ListConversationContextEntries(op.Context, conversationID, role, offset, limit)
	if err != nil {
		return nil, err
	}
	out := &ContextEntryPageDTO{
		Items: make([]ContextEntryDTO, 0, len(page.Items)), Total: page.Total,
		UserCount: page.Users, AssistantCount: page.Assistants, ToolCount: page.Tools,
	}
	for _, row := range page.Items {
		text := row.Text
		if row.Role == "tool" {
			text = progressToolLabel(text)
		}
		out.Items = append(out.Items, ContextEntryDTO{
			ID: row.ID, Role: row.Role, Text: text, MessageID: row.MessageID, RunID: row.RunID,
			CreatedAt: row.CreatedAt.UTC().Format(time.RFC3339Nano),
		})
	}
	return out, nil
}

func sessionUsageDTO(t storage.UsageTotals, sources []storage.UsageSourceTotal) SessionUsageDTO {
	result := SessionUsageDTO{
		InputTokens: t.InputTokens, OutputTokens: t.OutputTokens, TotalTokens: t.TotalTokens,
		CachedReadTokens: t.CacheReadTokens, CacheWriteTokens: t.CacheWriteTokens, ReasoningTokens: t.ReasoningTokens,
		RecordedRequests: t.RecordedRequests, IncompleteRequests: t.IncompleteRequests, LegacyRecords: t.LegacyRecords,
		UnpricedRequests: t.UnpricedRequests, Costs: make([]UsageCurrencyDTO, 0, len(t.Costs)),
		CacheHitPercent:                  percentOf(t.CacheComparableRead, t.CacheComparableInput),
		LegacyCostUnknownCurrencyRecords: t.LegacyCostUnknownCurrencyRecords,
		Sources:                          make([]UsageSourceDTO, 0, len(sources)),
	}
	for _, cost := range t.Costs {
		result.Costs = append(result.Costs, UsageCurrencyDTO{Currency: cost.Currency, Amount: cost.Amount})
	}
	for _, source := range sources {
		result.Sources = append(result.Sources, UsageSourceDTO{
			Source: source.Source, Purpose: source.Purpose, ProviderID: source.ProviderID, Model: source.Model,
			RecordedRequests: source.RecordedRequests, InputTokens: source.InputTokens, OutputTokens: source.OutputTokens,
		})
	}
	if t.LegacyCostUnknownCurrency > 0 {
		result.LegacyCostUnknownCurrency = &t.LegacyCostUnknownCurrency
	}
	return result
}

func observedRunDTO(run *storage.RunUsageMetrics) *ObservedRunDTO {
	if run == nil {
		return nil
	}
	result := &ObservedRunDTO{
		RunID: run.RunID, Source: run.Source, Running: run.Status == storage.RunRunning || run.Status == storage.RunPending,
		FirstReplyMS: run.TTFTMS, ElapsedMS: run.ElapsedMS, SampleCount: run.SpeedSamples,
		RequestCount: run.WorkRequests, SpeedSource: run.SpeedSource,
	}
	if run.SpeedSamples > 0 && run.SampledDurationMS > 0 {
		result.SampleOutputTokens, result.SampleDurationMS = &run.SampledOutputTokens, &run.SampledDurationMS
		rate := float64(run.SampledOutputTokens) * 1000 / float64(run.SampledDurationMS)
		result.OutputTokensPerSecond = &rate
	}
	if run.ElapsedMS != nil && *run.ElapsedMS > 0 && run.Totals.OutputTokens != nil && run.Totals.IncompleteRequests == 0 {
		rate := float64(*run.Totals.OutputTokens) * 1000 / float64(*run.ElapsedMS)
		result.EndToEndTokensPerSecond = &rate
	}
	return result
}

func modelContextDTO(attempt *storage.UsageAttempt) *ModelContextDTO {
	if attempt == nil {
		return nil
	}
	d := &ModelContextDTO{
		RunID: attempt.RunID, RequestID: attempt.ID, ProviderID: attempt.ProviderID, Model: attempt.Model,
		ModelRef: agent.MakeModelRef(attempt.ProviderID, attempt.Model), Status: attempt.State,
		AtMS: attempt.StartedAt.UnixMilli(), WindowTokens: attempt.Context.Window, InputLimitTokens: attempt.Context.InputLimit,
		ReservedOutputTokens: attempt.Context.ReservedOutput, WindowSource: attempt.Context.WindowSource,
		Compression: attempt.Context.Compression, Source: "unknown",
		EstimatedInputTokens: attempt.Context.EstimatedInput, ReportedInputTokens: attempt.Tokens.Input,
	}
	switch {
	case d.ReportedInputTokens != nil:
		d.InputTokens, d.Source = d.ReportedInputTokens, "reported"
	case d.EstimatedInputTokens != nil:
		d.InputTokens, d.Source = d.EstimatedInputTokens, "estimated"
	}
	if d.InputTokens != nil && d.WindowTokens != nil && *d.WindowTokens > 0 && d.ReservedOutputTokens != nil {
		remaining := *d.WindowTokens - *d.InputTokens - *d.ReservedOutputTokens
		if limit := attempt.Context.InputLimit; limit != nil && *limit > 0 {
			remaining = min(remaining, *limit-*d.InputTokens)
		}
		remaining = max(0, remaining)
		d.RemainingTokens = &remaining
	}
	return d
}

func modelResponseDTO(attempt *storage.UsageAttempt) *ModelResponseDTO {
	if attempt == nil {
		return nil
	}
	at := attempt.StartedAt
	if attempt.RespondedAt != nil {
		at = *attempt.RespondedAt
	}
	result := &ModelResponseDTO{
		RunID: attempt.RunID, RequestID: attempt.ID, ProviderID: attempt.ProviderID, Model: attempt.Model,
		Status: attempt.State, AtMS: at.UnixMilli(), InputTokens: attempt.Tokens.Input, OutputTokens: attempt.Tokens.Output,
		CachedReadTokens: attempt.Tokens.CacheRead, CacheWriteTokens: attempt.Tokens.CacheWrite, ReasoningTokens: attempt.Tokens.Reasoning,
	}
	if result.InputTokens != nil && result.CachedReadTokens != nil {
		result.CacheHitPercent = percentOf(*result.CachedReadTokens, *result.InputTokens)
	}
	return result
}

func percentOf(part, whole int64) *float64 {
	if whole <= 0 || part < 0 || part > whole {
		return nil
	}
	value := 100 * float64(part) / float64(whole)
	return &value
}

func (s *ChatService) configuredModelContext(modelRef string) *ModelContextDTO {
	if s.models == nil {
		return nil
	}
	providerID, modelID, err := agent.ParseModelRef(modelRef)
	if err != nil {
		return nil
	}
	models, err := s.models.Models(providerID)
	if err != nil {
		return nil
	}
	for _, model := range models {
		if model.ID != modelID {
			continue
		}
		dto := &ModelContextDTO{
			ProviderID: providerID, Model: modelID, ModelRef: modelRef, Status: "not_sent",
			Source: "unknown", WindowSource: "unknown",
		}
		if model.ContextWindow > 0 {
			window := int64(model.ContextWindow)
			dto.WindowTokens, dto.WindowSource = &window, "configured"
		}
		if model.InputTokenLimit > 0 {
			limit := int64(model.InputTokenLimit)
			dto.InputLimitTokens = &limit
		}
		return dto
	}
	return nil
}
