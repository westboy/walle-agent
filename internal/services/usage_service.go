package services

import (
	"context"
	"fmt"
	"time"

	"walle-agent/internal/storage"
)

// UsageSummaryDTO 用量汇总：区间总量 + 按模型/按日分布。
type UsageSummaryDTO struct {
	From           time.Time       `json:"from"`
	To             time.Time       `json:"to"`
	InputTokens    int             `json:"inputTokens"`
	OutputTokens   int             `json:"outputTokens"`
	Cost           float64         `json:"cost"`
	Currency       string          `json:"currency"`
	UnpricedModels []string        `json:"unpricedModels"`
	ByModel        []ModelUsageDTO `json:"byModel"`
	ByDay          []DayUsageDTO   `json:"byDay"`
}

// ModelUsageDTO 单模型区间用量。
type ModelUsageDTO struct {
	ProviderID   string  `json:"providerId"`
	Model        string  `json:"model"`
	InputTokens  int     `json:"inputTokens"`
	OutputTokens int     `json:"outputTokens"`
	Cost         float64 `json:"cost"`
}

// DayUsageDTO 单日用量（UTC 日界）。
type DayUsageDTO struct {
	Day          string  `json:"day"`
	InputTokens  int     `json:"inputTokens"`
	OutputTokens int     `json:"outputTokens"`
	Cost         float64 `json:"cost"`
}

// ConversationUsageDTO 会话用量 TopN 行。
type ConversationUsageDTO struct {
	ConversationID string  `json:"conversationId"`
	Title          string  `json:"title"`
	InputTokens    int     `json:"inputTokens"`
	OutputTokens   int     `json:"outputTokens"`
	Cost           float64 `json:"cost"`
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
}

// ModelPriceDTO 模型价格行。
type ModelPriceDTO struct {
	ProviderID       string    `json:"providerId"`
	Model            string    `json:"model"`
	InputPerMillion  float64   `json:"inputPerMillion"`
	OutputPerMillion float64   `json:"outputPerMillion"`
	Currency         string    `json:"currency"`
	Note             string    `json:"note"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

// SetPriceInput 价格编辑入参。
type SetPriceInput struct {
	ProviderID       string  `json:"providerId"`
	Model            string  `json:"model"`
	InputPerMillion  float64 `json:"inputPerMillion"`
	OutputPerMillion float64 `json:"outputPerMillion"`
	Currency         string  `json:"currency"`
	Note             string  `json:"note"`
}

// UsageService 用量报表与价格管理 API。
type UsageService struct {
	usageRepo *storage.UsageRepo
	priceRepo *storage.PriceRepo
}

// NewUsageService 创建 UsageService。
func NewUsageService(usageRepo *storage.UsageRepo, priceRepo *storage.PriceRepo) *UsageService {
	return &UsageService{usageRepo: usageRepo, priceRepo: priceRepo}
}

// Summary 汇总 [from, to] 的 token 与成本（含日界对齐：from 取当天 00:00:00、
// to 取当天 23:59:59.999999999，均 UTC；from 晚于 to 时返回全零汇总）。
// 无价格配置（精确行与通配行均缺失）的模型列入 UnpricedModels，供前端标注。
// Currency 取价格表首行币种（报表假设单一币种），无价格行时缺省 CNY。
func (s *UsageService) Summary(from, to time.Time) (*UsageSummaryDTO, error) {
	from, to = alignDayRange(from, to)
	dto := &UsageSummaryDTO{From: from, To: to, Currency: "CNY", UnpricedModels: []string{}}
	if !from.IsZero() && !to.IsZero() && from.After(to) {
		return dto, nil
	}

	input, output, cost, err := s.usageRepo.SumRange(context.Background(), from, to)
	if err != nil {
		return nil, err
	}
	dto.InputTokens, dto.OutputTokens, dto.Cost = input, output, cost

	byModel, err := s.usageRepo.AggregateByModel(context.Background(), from, to)
	if err != nil {
		return nil, err
	}
	byDay, err := s.usageRepo.AggregateByDay(context.Background(), from, to)
	if err != nil {
		return nil, err
	}
	prices, err := s.priceRepo.List(context.Background())
	if err != nil {
		return nil, err
	}
	known := make(map[string]bool, len(prices))
	for i := range prices {
		if i == 0 && prices[i].Currency != "" {
			dto.Currency = prices[i].Currency
		}
		known[prices[i].ProviderID+"::"+prices[i].Model] = true
		known[storage.PriceWildcardProvider+"::"+prices[i].Model] = true
	}

	for _, m := range byModel {
		dto.ByModel = append(dto.ByModel, ModelUsageDTO{
			ProviderID: m.ProviderID, Model: m.Model,
			InputTokens: m.InputTokens, OutputTokens: m.OutputTokens, Cost: m.Cost,
		})
		if !known[m.ProviderID+"::"+m.Model] && !known[storage.PriceWildcardProvider+"::"+m.Model] {
			dto.UnpricedModels = append(dto.UnpricedModels, m.Model)
		}
	}
	for _, d := range byDay {
		dto.ByDay = append(dto.ByDay, DayUsageDTO{
			Day: d.Day, InputTokens: d.InputTokens, OutputTokens: d.OutputTokens, Cost: d.Cost,
		})
	}
	return dto, nil
}

// ByConversation 返回用量最高的 topN 个会话（topN<=0 取 10，上限 100）。
// 未关联会话（Run 无对应消息）以空 ConversationID 呈现，标题回退为"未关联会话"。
func (s *UsageService) ByConversation(topN int) ([]ConversationUsageDTO, error) {
	if topN <= 0 {
		topN = 10
	}
	if topN > 100 {
		topN = 100
	}
	rows, err := s.usageRepo.AggregateByConversation(context.Background(), topN)
	if err != nil {
		return nil, err
	}
	out := make([]ConversationUsageDTO, 0, len(rows))
	for _, c := range rows {
		title := c.Title
		if c.ConversationID == "" {
			title = "未关联会话"
		}
		out = append(out, ConversationUsageDTO{
			ConversationID: c.ConversationID, Title: title,
			InputTokens: c.InputTokens, OutputTokens: c.OutputTokens, Cost: c.Cost,
		})
	}
	return out, nil
}

// RecentRecords 返回最近 limit 条用量记录（limit<=0 取 20，上限 200）。
func (s *UsageService) RecentRecords(limit int) ([]UsageRecordDTO, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	records, err := s.usageRepo.Recent(context.Background(), limit)
	if err != nil {
		return nil, err
	}
	out := make([]UsageRecordDTO, 0, len(records))
	for _, u := range records {
		out = append(out, UsageRecordDTO{
			ID: u.ID, RunID: u.RunID, ProviderID: u.ProviderID, Model: u.Model,
			InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
			CostEstimate: u.CostEstimate, CreatedAt: u.CreatedAt,
		})
	}
	return out, nil
}

// ListPrices 返回全部价格行（含通配参考价）。
func (s *UsageService) ListPrices() ([]ModelPriceDTO, error) {
	prices, err := s.priceRepo.List(context.Background())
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
	p := storage.ModelPrice{
		ProviderID:       in.ProviderID,
		Model:            in.Model,
		InputPerMillion:  in.InputPerMillion,
		OutputPerMillion: in.OutputPerMillion,
		Currency:         in.Currency,
		Note:             in.Note,
	}
	if err := s.priceRepo.Set(context.Background(), &p); err != nil {
		return nil, fmt.Errorf("set price: %w", err)
	}
	dto := toPriceDTO(&p)
	return &dto, nil
}

func toPriceDTO(p *storage.ModelPrice) ModelPriceDTO {
	return ModelPriceDTO{
		ProviderID:       p.ProviderID,
		Model:            p.Model,
		InputPerMillion:  p.InputPerMillion,
		OutputPerMillion: p.OutputPerMillion,
		Currency:         p.Currency,
		Note:             p.Note,
		UpdatedAt:        p.UpdatedAt,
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
