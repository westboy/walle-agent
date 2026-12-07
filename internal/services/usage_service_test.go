package services

import (
	"errors"
	"testing"
	"time"

	"walle-agent/internal/storage"
)

func setupUsageService(t *testing.T) (*UsageService, *storage.UsageRepo, *storage.PriceRepo, *storage.DB) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return NewUsageService(storage.NewUsageRepo(db), storage.NewPriceRepo(db)),
		storage.NewUsageRepo(db), storage.NewPriceRepo(db), db
}

// seedUsageRecord 测试辅助：写一条带显式时间的用量记录。
func seedUsageRecord(t *testing.T, repo *storage.UsageRepo, runID, providerID, model string, in, out int, at time.Time) {
	t.Helper()
	if err := repo.Create(t.Context(), &storage.UsageRecord{
		RunID: runID, ProviderID: providerID, Model: model,
		InputTokens: in, OutputTokens: out, CreatedAt: at,
	}); err != nil {
		t.Fatalf("create usage %s: %v", runID, err)
	}
}

func TestUsageSummaryAggregation(t *testing.T) {
	svc, usageRepo, priceRepo, _ := setupUsageService(t)
	if err := priceRepo.Set(t.Context(), &storage.ModelPrice{ProviderID: "p1", Model: "m1", InputPerMillion: 2, OutputPerMillion: 8, Currency: "USD"}); err != nil {
		t.Fatal(err)
	}

	day20 := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	day21 := time.Date(2026, 11, 21, 21, 0, 0, 0, time.UTC)
	seedUsageRecord(t, usageRepo, "r1", "p1", "m1", 1_000_000, 500_000, day20) // cost 6
	seedUsageRecord(t, usageRepo, "r2", "p1", "m1", 0, 250_000, day21)         // cost 2
	seedUsageRecord(t, usageRepo, "r3", "p1", "m2", 100_000, 0, day21)         // 无价格

	summary, err := svc.Summary(day20, day21)
	if err != nil {
		t.Fatalf("summary: %v", err)
	}
	if summary.InputTokens != 1_100_000 || summary.OutputTokens != 750_000 {
		t.Fatalf("totals = %d/%d, want 1100000/750000", summary.InputTokens, summary.OutputTokens)
	}
	if summary.Cost != 8 {
		t.Fatalf("cost = %v, want 8", summary.Cost)
	}
	if summary.Currency != "USD" {
		t.Fatalf("currency = %q, want USD", summary.Currency)
	}
	if len(summary.ByModel) != 2 {
		t.Fatalf("byModel len = %d, want 2", len(summary.ByModel))
	}
	if summary.ByModel[0].Model != "m1" || summary.ByModel[0].InputTokens != 1_000_000 || summary.ByModel[0].Cost != 8 {
		t.Fatalf("m1 row: %+v", summary.ByModel[0])
	}
	if summary.ByModel[1].Model != "m2" || summary.ByModel[1].Cost != 0 {
		t.Fatalf("m2 row: %+v", summary.ByModel[1])
	}
	if len(summary.ByDay) != 2 {
		t.Fatalf("byDay len = %d, want 2", len(summary.ByDay))
	}
	if summary.ByDay[0].Day != "2026-11-20" || summary.ByDay[1].Day != "2026-11-21" {
		t.Fatalf("byDay days: %+v", summary.ByDay)
	}
	if summary.ByDay[1].InputTokens != 100_000 || summary.ByDay[1].Cost != 2 {
		t.Fatalf("day21 row: %+v", summary.ByDay[1])
	}
	// 未配置价格的模型标注
	if len(summary.UnpricedModels) != 1 || summary.UnpricedModels[0] != "m2" {
		t.Fatalf("unpriced = %v, want [m2]", summary.UnpricedModels)
	}
}

func TestUsageSummaryWildcardPriceNotFlagged(t *testing.T) {
	svc, usageRepo, priceRepo, _ := setupUsageService(t)
	if err := priceRepo.Set(t.Context(), &storage.ModelPrice{ProviderID: storage.PriceWildcardProvider, Model: "m1", InputPerMillion: 1, OutputPerMillion: 1}); err != nil {
		t.Fatal(err)
	}
	seedUsageRecord(t, usageRepo, "r1", "some-uuid", "m1", 1_000_000, 0, time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC))

	summary, err := svc.Summary(time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("summary: %v", err)
	}
	if summary.Cost != 1 {
		t.Fatalf("cost = %v, want 1 (wildcard)", summary.Cost)
	}
	if len(summary.UnpricedModels) != 0 {
		t.Fatalf("unpriced = %v, want empty (wildcard hit)", summary.UnpricedModels)
	}
}

func TestUsageSummaryDayBoundaryAlignment(t *testing.T) {
	svc, usageRepo, _, _ := setupUsageService(t)

	// 区间前后各一分钟的记录应被排除；区间内 23:30 的记录应包含
	seedUsageRecord(t, usageRepo, "before", "p1", "m1", 1, 0, time.Date(2026, 11, 20, 23, 59, 0, 0, time.UTC))
	seedUsageRecord(t, usageRepo, "inside", "p1", "m1", 10, 0, time.Date(2026, 11, 21, 23, 30, 0, 0, time.UTC))
	seedUsageRecord(t, usageRepo, "after", "p1", "m1", 100, 0, time.Date(2026, 11, 22, 0, 1, 0, 0, time.UTC))

	// from/to 传白天任意时刻：from 对齐当天 00:00，to 对齐当天 23:59:59.999999999
	summary, err := svc.Summary(time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC), time.Date(2026, 11, 21, 2, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("summary: %v", err)
	}
	if summary.InputTokens != 10 {
		t.Fatalf("input = %d, want 10 (boundary alignment)", summary.InputTokens)
	}
	if summary.From != time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC) {
		t.Fatalf("from not aligned: %v", summary.From)
	}
	if summary.To != time.Date(2026, 11, 21, 23, 59, 59, 999999999, time.UTC) {
		t.Fatalf("to not aligned: %v", summary.To)
	}
}

func TestUsageSummarySharesDateScopeWithoutMixingEstimateCurrencies(t *testing.T) {
	svc, usage, prices, db := setupUsageService(t)
	ctx := t.Context()
	convs, messages := storage.NewConversationRepo(db), storage.NewMessageRepo(db)
	base := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	for _, row := range []struct {
		id, owner, currency string
		when                time.Time
	}{
		{"a", "selected", "CNY", base},
		{"b", "selected", "USD", base.Add(23 * time.Hour)},
		{"c", "excluded", "CNY", base.AddDate(0, 0, 1)},
	} {
		if _, err := convs.Get(ctx, row.owner); errors.Is(err, storage.ErrNotFound) {
			if err := convs.Create(ctx, &storage.Conversation{ID: row.owner, Title: row.owner}); err != nil {
				t.Fatal(err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
		if err := messages.Create(ctx, &storage.Message{RunID: row.id, ConversationID: row.owner,
			Role: storage.RoleAssistant, Status: storage.StatusDone}); err != nil {
			t.Fatal(err)
		}
		if err := prices.Set(ctx, &storage.ModelPrice{ProviderID: row.id, Model: "same-model", Currency: row.currency, InputPerMillion: 1}); err != nil {
			t.Fatal(err)
		}
		seedUsageRecord(t, usage, row.id, row.id, "same-model", 1_000_000, 0, row.when)
	}
	result, err := svc.Summary(base, base)
	if err != nil || len(result.ByModel) != 2 || len(result.ByDay) != 1 || len(result.ByConversation) != 1 ||
		result.ByConversation[0].ConversationID != "selected" || result.ByConversation[0].InputTokens != 2_000_000 ||
		result.TotalTokens == nil || *result.TotalTokens != 2_000_000 || len(result.Costs) != 2 || result.Cost != 0 || result.Currency != "" {
		t.Fatalf("date/currency scope not shared: %+v, %v", result, err)
	}
	for index, currency := range []string{"CNY", "USD"} {
		if result.Costs[index].Currency != currency || result.Costs[index].Amount != 1 || result.ByConversation[0].Costs[index] != result.Costs[index] {
			t.Fatalf("individual currency subtotal lost: %+v", result.Costs)
		}
	}
}

func TestUsageSummaryEmptyAndInvertedRange(t *testing.T) {
	svc, usageRepo, _, _ := setupUsageService(t)
	seedUsageRecord(t, usageRepo, "r1", "p1", "m1", 5, 5, time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC))

	// 无记录覆盖的区间：零值而非错误
	empty, err := svc.Summary(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2030, 1, 2, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("empty summary: %v", err)
	}
	if empty.InputTokens != 0 || empty.OutputTokens != 0 || empty.Cost != 0 {
		t.Fatalf("empty totals: %+v", empty)
	}
	if empty.Currency != "CNY" {
		t.Fatalf("default currency = %q, want CNY", empty.Currency)
	}
	if len(empty.ByModel) != 0 || len(empty.ByDay) != 0 || len(empty.UnpricedModels) != 0 {
		t.Fatalf("empty distributions: %+v", empty)
	}

	// from 晚于 to（跨日倒挂）：零汇总不报错
	inverted, err := svc.Summary(time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("inverted summary: %v", err)
	}
	if inverted.InputTokens != 0 {
		t.Fatalf("inverted totals: %+v", inverted)
	}
}

func TestUsageByConversationTopN(t *testing.T) {
	svc, usageRepo, _, db := setupUsageService(t)

	// 造两个会话与各 Run 的 assistant 消息（用量经 run_id 归属会话）
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	for _, id := range []string{"conv-a", "conv-b"} {
		if err := convRepo.Create(t.Context(), &storage.Conversation{ID: id, Title: "会话 " + id}); err != nil {
			t.Fatal(err)
		}
	}
	for _, run := range []struct{ runID, convID string }{{"run-a", "conv-a"}, {"run-b", "conv-b"}} {
		if err := msgRepo.Create(t.Context(), &storage.Message{
			ID: "msg-" + run.runID, ConversationID: run.convID,
			Role: storage.RoleAssistant, Status: storage.StatusDone, RunID: run.runID,
		}); err != nil {
			t.Fatal(err)
		}
	}

	at := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	seedUsageRecord(t, usageRepo, "run-a", "p1", "m1", 1_000_000, 0, at)
	seedUsageRecord(t, usageRepo, "run-b", "p1", "m1", 10, 0, at)
	seedUsageRecord(t, usageRepo, "run-orphan", "p1", "m1", 500_000, 0, at)

	rows, err := svc.ByConversation(10)
	if err != nil {
		t.Fatalf("by conversation: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	if rows[0].ConversationID != "conv-a" || rows[0].Title != "会话 conv-a" || rows[0].InputTokens != 1_000_000 {
		t.Fatalf("conv-a row: %+v", rows[0])
	}
	if rows[1].ConversationID != "" || rows[1].Title != "未关联会话" || rows[1].InputTokens != 500_000 {
		t.Fatalf("orphan row: %+v", rows[1])
	}
	if rows[2].ConversationID != "conv-b" || rows[2].InputTokens != 10 {
		t.Fatalf("conv-b row: %+v", rows[2])
	}

	// topN 裁剪与上限
	if rows, err := svc.ByConversation(1); err != nil || len(rows) != 1 || rows[0].ConversationID != "conv-a" {
		t.Fatalf("topN=1: %v %+v", err, rows)
	}
	if _, err := svc.ByConversation(1000); err != nil {
		t.Fatalf("topN clamp: %v", err)
	}
}

func TestUsageRecentRecordsClamp(t *testing.T) {
	svc, usageRepo, _, _ := setupUsageService(t)
	base := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 25; i++ {
		seedUsageRecord(t, usageRepo, "r", "p1", "m1", i, 0, base.Add(time.Duration(i)*time.Minute))
	}

	records, err := svc.RecentRecords(0)
	if err != nil {
		t.Fatalf("recent: %v", err)
	}
	if len(records) != 20 {
		t.Fatalf("default limit = %d, want 20", len(records))
	}
	if records[0].InputTokens != 24 {
		t.Fatalf("newest first broken: %d", records[0].InputTokens)
	}
	if records[0].ProviderID != "p1" || records[0].Model != "m1" || records[0].RunID != "r" {
		t.Fatalf("record fields: %+v", records[0])
	}

	if _, err := svc.RecentRecords(-5); err != nil {
		t.Fatalf("negative limit: %v", err)
	}
	if _, err := svc.RecentRecords(9999); err != nil {
		t.Fatalf("clamp limit: %v", err)
	}
}

func TestUsageSetPriceValidationAndRoundTrip(t *testing.T) {
	svc, _, _, _ := setupUsageService(t)

	// 非法入参：storage.ErrInvalidPrice 透出
	if _, err := svc.SetPrice(SetPriceInput{ProviderID: "", Model: "m"}); !errors.Is(err, storage.ErrInvalidPrice) {
		t.Fatalf("empty provider: %v", err)
	}
	if _, err := svc.SetPrice(SetPriceInput{ProviderID: "p", Model: "m", OutputPerMillion: -1}); !errors.Is(err, storage.ErrInvalidPrice) {
		t.Fatalf("negative price: %v", err)
	}

	// 合法入参：currency 缺省 CNY，updated_at 填充
	dto, err := svc.SetPrice(SetPriceInput{ProviderID: "p1", Model: "m1", InputPerMillion: 3, OutputPerMillion: 6})
	if err != nil {
		t.Fatalf("set price: %v", err)
	}
	if dto.Currency != "CNY" || dto.UpdatedAt.IsZero() {
		t.Fatalf("dto defaults: %+v", dto)
	}
	prices, err := svc.ListPrices()
	if err != nil || len(prices) != 1 {
		t.Fatalf("list prices: %v len=%d", err, len(prices))
	}
	if prices[0].ProviderID != "p1" || prices[0].InputPerMillion != 3 {
		t.Fatalf("persisted price: %+v", prices[0])
	}
}
