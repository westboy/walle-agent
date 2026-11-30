package storage

import (
	"context"
	"errors"
	"testing"
)

func TestPriceRepoSetUpsertAndList(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo := NewPriceRepo(db)

	if err := repo.Set(ctx, &ModelPrice{ProviderID: "p1", Model: "m1", InputPerMillion: 2, OutputPerMillion: 8}); err != nil {
		t.Fatalf("set: %v", err)
	}
	got, err := repo.Get(ctx, "p1", "m1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.InputPerMillion != 2 || got.OutputPerMillion != 8 || got.Currency != "CNY" {
		t.Fatalf("unexpected price: %+v", got)
	}
	if got.UpdatedAt.IsZero() {
		t.Fatal("expected updated_at filled")
	}

	// 同主键再写 = 更新（用户改价）
	if err := repo.Set(ctx, &ModelPrice{ProviderID: "p1", Model: "m1", InputPerMillion: 5, OutputPerMillion: 10, Currency: "USD", Note: "n"}); err != nil {
		t.Fatalf("re-set: %v", err)
	}
	list, err := repo.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v len=%d", err, len(list))
	}
	if list[0].InputPerMillion != 5 || list[0].Currency != "USD" || list[0].Note != "n" {
		t.Fatalf("upsert did not apply: %+v", list[0])
	}
}

func TestPriceGetWildcardFallback(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo := NewPriceRepo(db)

	// 精确行优先于通配行
	if err := repo.Set(ctx, &ModelPrice{ProviderID: PriceWildcardProvider, Model: "m1", InputPerMillion: 1, OutputPerMillion: 2}); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Get(ctx, "p1", "m1")
	if err != nil || got.ProviderID != PriceWildcardProvider {
		t.Fatalf("wildcard fallback failed: %+v %v", got, err)
	}
	if err := repo.Set(ctx, &ModelPrice{ProviderID: "p1", Model: "m1", InputPerMillion: 9, OutputPerMillion: 9}); err != nil {
		t.Fatal(err)
	}
	got, err = repo.Get(ctx, "p1", "m1")
	if err != nil || got.ProviderID != "p1" || got.InputPerMillion != 9 {
		t.Fatalf("exact row should win: %+v %v", got, err)
	}

	// 完全缺失返回 ErrNotFound
	if _, err := repo.Get(ctx, "p1", "unknown-model"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestPriceSeedDoesNotOverwriteUserEdit(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo := NewPriceRepo(db)

	seeds := BuiltinModelPrices()
	if err := repo.SeedBuiltinPrices(ctx, seeds); err != nil {
		t.Fatalf("seed: %v", err)
	}
	// 幂等：重复种子不报错、不增量
	if err := repo.SeedBuiltinPrices(ctx, seeds); err != nil {
		t.Fatalf("re-seed: %v", err)
	}
	list, err := repo.List(ctx)
	if err != nil || len(list) != len(seeds) {
		t.Fatalf("list after re-seed: %v len=%d want=%d", err, len(list), len(seeds))
	}

	// 用户改价后再次种子：用户值保留
	target := seeds[0]
	if err := repo.Set(ctx, &ModelPrice{ProviderID: target.ProviderID, Model: target.Model, InputPerMillion: 99, OutputPerMillion: 99}); err != nil {
		t.Fatal(err)
	}
	if err := repo.SeedBuiltinPrices(ctx, seeds); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Get(ctx, target.ProviderID, target.Model)
	if err != nil || got.InputPerMillion != 99 {
		t.Fatalf("user edit overwritten by seed: %+v %v", got, err)
	}
}

func TestPriceRejectsInvalid(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo := NewPriceRepo(db)

	cases := []ModelPrice{
		{ProviderID: "", Model: "m"},
		{ProviderID: "p", Model: ""},
		{ProviderID: "p", Model: "m", InputPerMillion: -1},
		{ProviderID: "p", Model: "m", OutputPerMillion: -0.5},
	}
	for i := range cases {
		if err := repo.Set(ctx, &cases[i]); !errors.Is(err, ErrInvalidPrice) {
			t.Fatalf("case %d: expected ErrInvalidPrice, got %v", i, err)
		}
	}
	list, err := repo.List(ctx)
	if err != nil || len(list) != 0 {
		t.Fatalf("invalid rows should not persist: %v len=%d", err, len(list))
	}
}

// seedPrice 测试辅助：写入一条价格。
func seedPrice(t *testing.T, repo *PriceRepo, providerID, model string, in, out float64) {
	t.Helper()
	if err := repo.Set(context.Background(), &ModelPrice{ProviderID: providerID, Model: model, InputPerMillion: in, OutputPerMillion: out}); err != nil {
		t.Fatalf("seed price %s/%s: %v", providerID, model, err)
	}
}
