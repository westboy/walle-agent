package services

import (
	"context"
	"fmt"
	"time"

	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
)

// UsageSummaryDTO 用量汇总：区间总量 + 按模型/按日分布。
type UsageSummaryDTO struct {
	From                             time.Time               `json:"from"`
	To                               time.Time               `json:"to"`
	InputTokens                      int                     `json:"inputTokens"`
	OutputTokens                     int                     `json:"outputTokens"`
	Cost                             float64                 `json:"cost"`
	Currency                         string                  `json:"currency"`
	UnpricedModels                   []string                `json:"unpricedModels"`
	ByModel                          []ModelUsageDTO         `json:"byModel"`
	ByDay                            []DayUsageDTO           `json:"byDay"`
	ByConversation                   []ConversationUsageDTO  `json:"byConversation"`
	KnownInputTokens                 *int64                  `json:"knownInputTokens,omitempty"`
	KnownOutputTokens                *int64                  `json:"knownOutputTokens,omitempty"`
	TotalTokens                      *int64                  `json:"totalTokens,omitempty"`
	Costs                            []UsageCurrencyTotalDTO `json:"costs"`
	RecordedRequests                 int64                   `json:"recordedRequests"`
	IncompleteRequests               int64                   `json:"incompleteRequests"`
	LegacyRecords                    int64                   `json:"legacyRecords"`
	UnpricedRequests                 int64                   `json:"unpricedRequests"`
	SubscriptionRequests             int64                   `json:"subscriptionRequests"`
	LegacyCostUnknownCurrency        float64                 `json:"legacyCostUnknownCurrency"`
	LegacyCostUnknownCurrencyRecords int64                   `json:"legacyCostUnknownCurrencyRecords"`
}

// UsageCurrencyTotalDTO is a subtotal in the recorded currency.
type UsageCurrencyTotalDTO struct {
	Currency string  `json:"currency"`
	Amount   float64 `json:"amount"`
}

// ModelUsageDTO 单模型区间用量。
type ModelUsageDTO struct {
	ProviderID           string                  `json:"providerId"`
	Model                string                  `json:"model"`
	InputTokens          int                     `json:"inputTokens"`
	OutputTokens         int                     `json:"outputTokens"`
	Cost                 float64                 `json:"cost"`
	Costs                []UsageCurrencyTotalDTO `json:"costs"`
	KnownInputTokens     *int64                  `json:"knownInputTokens,omitempty"`
	KnownOutputTokens    *int64                  `json:"knownOutputTokens,omitempty"`
	SubscriptionRequests int64                   `json:"subscriptionRequests"`
}

// DayUsageDTO 单日用量（UTC 日界）。
type DayUsageDTO struct {
	Day                  string                  `json:"day"`
	InputTokens          int                     `json:"inputTokens"`
	OutputTokens         int                     `json:"outputTokens"`
	Cost                 float64                 `json:"cost"`
	Costs                []UsageCurrencyTotalDTO `json:"costs"`
	KnownInputTokens     *int64                  `json:"knownInputTokens,omitempty"`
	KnownOutputTokens    *int64                  `json:"knownOutputTokens,omitempty"`
	SubscriptionRequests int64                   `json:"subscriptionRequests"`
}

// ConversationUsageDTO 会话用量 TopN 行。
type ConversationUsageDTO struct {
	ConversationID       string                  `json:"conversationId"`
	Title                string                  `json:"title"`
	InputTokens          int                     `json:"inputTokens"`
	OutputTokens         int                     `json:"outputTokens"`
	Cost                 float64                 `json:"cost"`
	Costs                []UsageCurrencyTotalDTO `json:"costs"`
	KnownInputTokens     *int64                  `json:"knownInputTokens,omitempty"`
	KnownOutputTokens    *int64                  `json:"knownOutputTokens,omitempty"`
	SubscriptionRequests int64                   `json:"subscriptionRequests"`
}

// UsageRecordDTO 单条用量记录。
type UsageRecordDTO struct {
	ID           string    `json:"id"`
	RunID        string    `json:"runId"`
	ProviderID   string    `json:"providerId"`
	Model        string    `json:"model"`
	InputTokens  int       `json:"inputTokens"`
	OutputTokens int       `json:"outputTokens"`
	CostEstimate float64   `json:"costEstimate"`
	CreatedAt    time.Time `json:"createdAt"`
	State        string    `json:"state"`
	Currency     string    `json:"currency"`
	CostKnown    bool      `json:"costKnown"`
	Legacy       bool      `json:"legacy"`
	BillingKind  string    `json:"billingKind"`
}

// ModelPriceDTO 模型价格行。
type ModelPriceDTO struct {
	ProviderID           string    `json:"providerId"`
	Model                string    `json:"model"`
	InputPerMillion      float64   `json:"inputPerMillion"`
	OutputPerMillion     float64   `json:"outputPerMillion"`
	Currency             string    `json:"currency"`
	Note                 string    `json:"note"`
	UpdatedAt            time.Time `json:"updatedAt"`
	CacheReadPerMillion  *float64  `json:"cacheReadPerMillion,omitempty"`
	CacheWritePerMillion *float64  `json:"cacheWritePerMillion,omitempty"`
}

// SetPriceInput 价格编辑入参。
type SetPriceInput struct {
	ProviderID           string   `json:"providerId"`
	Model                string   `json:"model"`
	InputPerMillion      float64  `json:"inputPerMillion"`
	OutputPerMillion     float64  `json:"outputPerMillion"`
	Currency             string   `json:"currency"`
	Note                 string   `json:"note"`
	CacheReadPerMillion  *float64 `json:"cacheReadPerMillion,omitempty"`
	CacheWritePerMillion *float64 `json:"cacheWritePerMillion,omitempty"`
}

// UsageService 用量报表与价格管理 API。
type UsageService struct {
	usageRepo *storage.UsageRepo
	priceRepo *storage.PriceRepo
	lifecycle *lifecycle.Manager
}

// NewUsageService 创建 UsageService。
func NewUsageService(usageRepo *storage.UsageRepo, priceRepo *storage.PriceRepo, managers ...*lifecycle.Manager) *UsageService {
	var manager *lifecycle.Manager
	if len(managers) > 0 {
		manager = managers[0]
	}
	return &UsageService{usageRepo: usageRepo, priceRepo: priceRepo, lifecycle: manager}
}

// Summary reads one immutable ledger snapshot across all groups for the selected UTC days.
func (s *UsageService) Summary(from, to time.Time) (*UsageSummaryDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	from, to = alignDayRange(from, to)
	dto := &UsageSummaryDTO{From: from, To: to, Currency: "CNY", UnpricedModels: []string{}, Costs: []UsageCurrencyTotalDTO{},
		ByModel: []ModelUsageDTO{}, ByDay: []DayUsageDTO{}, ByConversation: []ConversationUsageDTO{}}
	if !from.IsZero() && !to.IsZero() && from.After(to) {
		return dto, nil
	}

	toExclusive := to
	if !to.IsZero() {
		toExclusive = to.Add(time.Nanosecond)
	}
	report, err := s.usageRepo.GetUsageReport(op.Context, from, toExclusive, 10)
	if err != nil {
		return nil, err
	}
	totals := report.Totals
	dto.KnownInputTokens, dto.KnownOutputTokens, dto.TotalTokens = totals.InputTokens, totals.OutputTokens, totals.TotalTokens
	dto.InputTokens, dto.OutputTokens = usageCounter(totals.InputTokens), usageCounter(totals.OutputTokens)
	dto.RecordedRequests, dto.IncompleteRequests, dto.LegacyRecords = totals.RecordedRequests, totals.IncompleteRequests, totals.LegacyRecords
	dto.UnpricedRequests, dto.SubscriptionRequests = totals.UnpricedRequests, totals.SubscriptionRequests
	dto.LegacyCostUnknownCurrency, dto.LegacyCostUnknownCurrencyRecords = totals.LegacyCostUnknownCurrency, totals.LegacyCostUnknownCurrencyRecords
	dto.Costs, dto.Cost = usageCosts(totals.Costs), comparableUsageCost(totals.Costs)
	if len(totals.Costs) == 1 {
		dto.Currency = totals.Costs[0].Currency
	} else if len(totals.Costs) > 1 {
		dto.Currency = ""
	}
	seenUnpriced := make(map[string]bool)
	for _, m := range report.ByModel {
		dto.ByModel = append(dto.ByModel, ModelUsageDTO{
			ProviderID: m.Key, Model: m.Detail, InputTokens: usageCounter(m.Totals.InputTokens), OutputTokens: usageCounter(m.Totals.OutputTokens),
			Cost: comparableUsageCost(m.Totals.Costs), Costs: usageCosts(m.Totals.Costs), KnownInputTokens: m.Totals.InputTokens, KnownOutputTokens: m.Totals.OutputTokens,
			SubscriptionRequests: m.Totals.SubscriptionRequests,
		})
		if m.Totals.UnpricedRequests > 0 && !seenUnpriced[m.Detail] {
			dto.UnpricedModels = append(dto.UnpricedModels, m.Detail)
			seenUnpriced[m.Detail] = true
		}
	}
	for _, d := range report.ByDay {
		dto.ByDay = append(dto.ByDay, DayUsageDTO{
			Day: d.Key, InputTokens: usageCounter(d.Totals.InputTokens), OutputTokens: usageCounter(d.Totals.OutputTokens),
			Cost: comparableUsageCost(d.Totals.Costs), Costs: usageCosts(d.Totals.Costs), KnownInputTokens: d.Totals.InputTokens, KnownOutputTokens: d.Totals.OutputTokens,
			SubscriptionRequests: d.Totals.SubscriptionRequests,
		})
	}
	dto.ByConversation = usageConversationDTOs(report.ByConversation)
	return dto, nil
}

func usageCounter(value *int64) int {
	if value == nil {
		return 0
	}
	return int(*value)
}

func comparableUsageCost(costs []storage.UsageCurrencyTotal) float64 {
	if len(costs) == 1 {
		return costs[0].Amount
	}
	return 0
}

func usageCosts(costs []storage.UsageCurrencyTotal) []UsageCurrencyTotalDTO {
	out := make([]UsageCurrencyTotalDTO, 0, len(costs))
	for _, cost := range costs {
		out = append(out, UsageCurrencyTotalDTO{Currency: cost.Currency, Amount: cost.Amount})
	}
	return out
}

func usageConversationDTOs(rows []storage.UsageReportGroup) []ConversationUsageDTO {
	out := make([]ConversationUsageDTO, 0, len(rows))
	for _, row := range rows {
		out = append(out, ConversationUsageDTO{ConversationID: row.Key, Title: row.Detail,
			InputTokens: usageCounter(row.Totals.InputTokens), OutputTokens: usageCounter(row.Totals.OutputTokens),
			Cost: comparableUsageCost(row.Totals.Costs), Costs: usageCosts(row.Totals.Costs), KnownInputTokens: row.Totals.InputTokens, KnownOutputTokens: row.Totals.OutputTokens,
			SubscriptionRequests: row.Totals.SubscriptionRequests})
	}
	return out
}

// ByConversation 返回用量最高的 topN 个会话（topN<=0 取 10，上限 100）。
// 未关联会话（Run 无对应消息）以空 ConversationID 呈现，标题回退为"未关联会话"。
func (s *UsageService) ByConversation(topN int) ([]ConversationUsageDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if topN <= 0 {
		topN = 10
	}
	if topN > 100 {
		topN = 100
	}
	rows, err := s.usageRepo.ConversationUsageGroups(op.Context, time.Time{}, time.Time{}, topN)
	if err != nil {
		return nil, err
	}
	return usageConversationDTOs(rows), nil
}

// RecentRecords 返回最近 limit 条用量记录（limit<=0 取 20，上限 200）。
func (s *UsageService) RecentRecords(limit int) ([]UsageRecordDTO, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	records, err := s.usageRepo.Recent(op.Context, limit)
	if err != nil {
		return nil, err
	}
	out := make([]UsageRecordDTO, 0, len(records))
	for _, u := range records {
		out = append(out, UsageRecordDTO{
			ID: u.ID, RunID: u.RunID, ProviderID: u.ProviderID, Model: u.Model,
			InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
			CostEstimate: u.CostEstimate, CreatedAt: u.CreatedAt,
			State: u.State, Currency: u.Currency, CostKnown: u.CostKnown, Legacy: u.Legacy, BillingKind: u.BillingKind,
		})
	}
	return out, nil
}

// ListPrices 返回全部价格行（含通配参考价）。
func (s *UsageService) ListPrices() ([]ModelPriceDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	prices, err := s.priceRepo.List(op.Context)
	if err != nil {
		return nil, err
	}
	out := make([]ModelPriceDTO, 0, len(prices))
	for _, p := range prices {
		out = append(out, toPriceDTO(&p))
	}
	return out, nil
}

// SetPrice 写入或更新价格（即时生效于后续用量写入）。
// 校验：provider/model 非空、单价非负（storage.ErrInvalidPrice）。
func (s *UsageService) SetPrice(in SetPriceInput) (*ModelPriceDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	p := storage.ModelPrice{
		ProviderID:           in.ProviderID,
		Model:                in.Model,
		InputPerMillion:      in.InputPerMillion,
		OutputPerMillion:     in.OutputPerMillion,
		Currency:             in.Currency,
		Note:                 in.Note,
		CacheReadPerMillion:  in.CacheReadPerMillion,
		CacheWritePerMillion: in.CacheWritePerMillion,
	}
	if err := s.priceRepo.Set(op.Context, &p); err != nil {
		return nil, fmt.Errorf("set price: %w", err)
	}
	dto := toPriceDTO(&p)
	return &dto, nil
}

func toPriceDTO(p *storage.ModelPrice) ModelPriceDTO {
	return ModelPriceDTO{
		ProviderID:           p.ProviderID,
		Model:                p.Model,
		InputPerMillion:      p.InputPerMillion,
		OutputPerMillion:     p.OutputPerMillion,
		Currency:             p.Currency,
		Note:                 p.Note,
		UpdatedAt:            p.UpdatedAt,
		CacheReadPerMillion:  p.CacheReadPerMillion,
		CacheWritePerMillion: p.CacheWritePerMillion,
	}
}

// alignDayRange 按 UTC 日界对齐区间：from 截到当天 00:00:00，to 拉到当天
// 23:59:59.999999999（零值端保持不设界，由 repo 处理）。
func alignDayRange(from, to time.Time) (time.Time, time.Time) {
	from = from.UTC()
	to = to.UTC()
	if !from.IsZero() {
		from = time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.UTC)
	}
	if !to.IsZero() {
		to = time.Date(to.Year(), to.Month(), to.Day(), 23, 59, 59, 999999999, time.UTC)
	}
	return from, to
}
