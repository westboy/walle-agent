package storage

import (
	"context"
	"testing"
	"time"
)

func TestUsageCreateEstimatesCostFromPrices(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	usageRepo := NewUsageRepo(db)
	seedPrice(t, NewPriceRepo(db), "p1", "m1", 2, 8)

	// 100 万输入 + 50 万输出：2 + 4 = 6
	if err := usageRepo.Create(ctx, &UsageRecord{RunID: "r1", ProviderID: "p1", Model: "m1", InputTokens: 1_000_000, OutputTokens: 500_000}); err != nil {
		t.Fatalf("create: %v", err)
	}
	records, err := usageRepo.Recent(ctx, 10)
	if err != nil || len(records) != 1 {
		t.Fatalf("recent: %v len=%d", err, len(records))
	}
	if records[0].CostEstimate != 6 {
		t.Fatalf("cost = %v, want 6", records[0].CostEstimate)
	}
	if records[0].ID == "" || records[0].CreatedAt.IsZero() {
		t.Fatalf("expected generated id/created_at: %+v", records[0])
	}
}

func TestUsageCreateCostZeroWithoutPrice(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	usageRepo := NewUsageRepo(db)

	// 未配置价格（精确与通配均无）：记 0，不报错
	if err := usageRepo.Create(ctx, &UsageRecord{RunID: "r1", ProviderID: "p9", Model: "m9", InputTokens: 1000, OutputTokens: 2000, CostEstimate: 123}); err != nil {
		t.Fatalf("create: %v", err)
	}
	records, err := usageRepo.Recent(ctx, 10)
	if err != nil || len(records) != 1 {
		t.Fatalf("recent: %v len=%d", err, len(records))
	}
	if records[0].CostEstimate != 0 {
		t.Fatalf("unpriced cost = %v, want 0 (caller value must be overridden)", records[0].CostEstimate)
	}
}

func TestUsageCreateWildcardPriceApplies(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	usageRepo := NewUsageRepo(db)
	seedPrice(t, NewPriceRepo(db), PriceWildcardProvider, "shared-model", 1, 4)

	if err := usageRepo.Create(ctx, &UsageRecord{RunID: "r1", ProviderID: "any-uuid", Model: "shared-model", InputTokens: 2_000_000, OutputTokens: 0}); err != nil {
		t.Fatalf("create: %v", err)
	}
	records, _ := usageRepo.Recent(ctx, 10)
	if records[0].CostEstimate != 2 {
		t.Fatalf("wildcard cost = %v, want 2", records[0].CostEstimate)
	}
}

func TestUsageSumCostByRunIDs(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	usageRepo := NewUsageRepo(db)
	seedPrice(t, NewPriceRepo(db), "p1", "m1", 2, 8)

	for _, runID := range []string{"r1", "r2", "r3"} {
		if err := usageRepo.Create(ctx, &UsageRecord{RunID: runID, ProviderID: "p1", Model: "m1", InputTokens: 1_000_000, OutputTokens: 0}); err != nil {
			t.Fatal(err)
		}
	}
	cost, err := usageRepo.SumCostByRunIDs(ctx, []string{"r1", "r3"})
	if err != nil || cost != 4 {
		t.Fatalf("sum cost = %v (%v), want 4", cost, err)
	}
	if cost, err := usageRepo.SumCostByRunIDs(ctx, nil); err != nil || cost != 0 {
		t.Fatalf("empty run ids: %v (%v)", cost, err)
	}
}

// setupUsageFixture 造两组会话的用量：两个模型、跨两天，m9 无价格。
func setupUsageFixture(t *testing.T) *UsageRepo {
	t.Helper()
	db := newTestDB(t)
	usageRepo := NewUsageRepo(db)
	seedPrice(t, NewPriceRepo(db), "p1", "m1", 2, 8)
	seedPrice(t, NewPriceRepo(db), "p1", "m2", 10, 20)

	convRepo := NewConversationRepo(db)
	msgRepo := NewMessageRepo(db)
	for _, id := range []string{"conv-a", "conv-b"} {
		if err := convRepo.Create(context.Background(), &Conversation{ID: id, Title: "会话 " + id}); err != nil {
			t.Fatal(err)
		}
	}
	// conv-a 两个 run；conv-b 一个 run；另有一个无消息的孤立 run
	for _, run := range []struct {
		runID, convID string
		day           int
		model         string
		in, out       int
	}{
		{"run-a1", "conv-a", 20, "m1", 1_000_000, 500_000},
		{"run-a2", "conv-a", 21, "m2", 100_000, 0},
		{"run-b1", "conv-b", 21, "m1", 0, 250_000},
		{"run-orphan", "", 21, "m9", 700_000, 0},
	} {
		if run.convID != "" {
			if err := msgRepo.Create(context.Background(), &Message{ID: "msg-" + run.runID, ConversationID: run.convID, Role: RoleAssistant, Status: StatusDone, RunID: run.runID}); err != nil {
				t.Fatal(err)
			}
		}
		if err := usageRepo.Create(context.Background(), &UsageRecord{
			RunID: run.runID, ProviderID: "p1", Model: run.model,
			InputTokens: run.in, OutputTokens: run.out,
			CreatedAt: time.Date(2026, 11, run.day, 12, 0, 0, 0, time.UTC),
		}); err != nil {
			t.Fatal(err)
		}
	}
	return usageRepo
}

func TestUsageAggregateByModelAndDay(t *testing.T) {
	ctx := context.Background()
	usageRepo := setupUsageFixture(t)

	from := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 11, 21, 23, 59, 59, 0, time.UTC)

	in, out, cost, err := usageRepo.SumRange(ctx, from, to)
	if err != nil {
		t.Fatalf("sum range: %v", err)
	}
	if in != 1_800_000 || out != 750_000 {
		t.Fatalf("totals = %d/%d, want 1800000/750000", in, out)
	}
	// m1: 2*1 + 8*0.5 + 8*0.25 = 8；m2: 10*0.1 = 1；m9 无价格 0
	if cost != 9 {
		t.Fatalf("cost = %v, want 9", cost)
	}

	byModel, err := usageRepo.AggregateByModel(ctx, from, to)
	if err != nil {
		t.Fatalf("by model: %v", err)
	}
	if len(byModel) != 3 {
		t.Fatalf("by model len = %d, want 3", len(byModel))
	}
	// m1 总量 175 万 > m9 70 万 > m2 10 万
	if byModel[0].Model != "m1" || byModel[1].Model != "m9" || byModel[2].Model != "m2" {
		t.Fatalf("by model order: %+v", byModel)
	}
	if byModel[0].InputTokens != 1_000_000 || byModel[0].OutputTokens != 750_000 || byModel[0].Cost != 8 {
		t.Fatalf("m1 row: %+v", byModel[0])
	}

	byDay, err := usageRepo.AggregateByDay(ctx, from, to)
	if err != nil {
		t.Fatalf("by day: %v", err)
	}
	if len(byDay) != 2 {
		t.Fatalf("by day len = %d, want 2", len(byDay))
	}
	if byDay[0].Day != "2026-11-20" || byDay[0].InputTokens != 1_000_000 {
		t.Fatalf("day 20 row: %+v", byDay[0])
	}
	if byDay[1].Day != "2026-11-21" || byDay[1].InputTokens != 800_000 || byDay[1].OutputTokens != 250_000 {
		t.Fatalf("day 21 row: %+v", byDay[1])
	}
}

func TestUsageAggregateByConversation(t *testing.T) {
	ctx := context.Background()
	usageRepo := setupUsageFixture(t)

	rows, err := usageRepo.AggregateByConversation(ctx, 10)
	if err != nil {
		t.Fatalf("by conversation: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3 (conv-a, conv-b, 未关联)", len(rows))
	}
	// conv-a: 150 万 token；未关联: 70 万；conv-b: 25 万
	if rows[0].ConversationID != "conv-a" || rows[0].Title != "会话 conv-a" || rows[0].InputTokens != 1_100_000 {
		t.Fatalf("conv-a row: %+v", rows[0])
	}
	if rows[1].ConversationID != "" {
		t.Fatalf("orphan bucket should sort second: %+v", rows[1])
	}
	if rows[2].ConversationID != "conv-b" || rows[2].Cost != 2 {
		t.Fatalf("conv-b row: %+v", rows[2])
	}

	// limit 裁剪
	rows, err = usageRepo.AggregateByConversation(ctx, 1)
	if err != nil || len(rows) != 1 || rows[0].ConversationID != "conv-a" {
		t.Fatalf("limit=1: %v %+v", err, rows)
	}
}

func TestUsageRangeBoundaries(t *testing.T) {
	ctx := context.Background()
	usageRepo := setupUsageFixture(t)

	// 只含 11-20 一天
	in, _, _, err := usageRepo.SumRange(ctx, time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 20, 23, 59, 59, 0, time.UTC))
	if err != nil || in != 1_000_000 {
		t.Fatalf("single day sum = %d (%v), want 1000000", in, err)
	}

	// from 晚于 to：空结果
	in, out, cost, err := usageRepo.SumRange(ctx, time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC))
	if err != nil || in != 0 || out != 0 || cost != 0 {
		t.Fatalf("inverted range should be empty: %d/%d/%v (%v)", in, out, cost, err)
	}

	// 零值端 = 不设界（全量）
	in, _, _, err = usageRepo.SumRange(ctx, time.Time{}, time.Time{})
	if err != nil || in != 1_800_000 {
		t.Fatalf("unbounded sum = %d (%v), want 1800000", in, err)
	}

	// 空区间（无记录覆盖）返回零值行而非错误
	days, err := usageRepo.AggregateByDay(ctx, time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2030, 1, 2, 0, 0, 0, 0, time.UTC))
	if err != nil || len(days) != 0 {
		t.Fatalf("empty range days: %v len=%d", err, len(days))
	}
}

func TestUsageRecentOrderAndClamp(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	usageRepo := NewUsageRepo(db)

	base := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		if err := usageRepo.Create(ctx, &UsageRecord{RunID: "r", ProviderID: "p", Model: "m", InputTokens: i, CreatedAt: base.Add(time.Duration(i) * time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	records, err := usageRepo.Recent(ctx, 2)
	if err != nil || len(records) != 2 {
		t.Fatalf("recent: %v len=%d", err, len(records))
	}
	if !records[0].CreatedAt.After(records[1].CreatedAt) {
		t.Fatalf("expected newest first: %v then %v", records[0].CreatedAt, records[1].CreatedAt)
	}
	if records[0].InputTokens != 2 {
		t.Fatalf("newest record wrong: %+v", records[0])
	}

	// limit<=0 走默认 50；limit 超上限截断
	if _, err := usageRepo.Recent(ctx, 0); err != nil {
		t.Fatalf("recent default limit: %v", err)
	}
	if _, err := usageRepo.Recent(ctx, 10_000); err != nil {
		t.Fatalf("recent clamp: %v", err)
	}
}
