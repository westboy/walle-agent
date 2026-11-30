package storage

import (
	"context"
	"testing"
)

func TestIMChannelRepoCRUD(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo := NewIMChannelRepo(db)

	ch := &IMChannel{
		Platform: IMPlatformFeishu, Direction: IMDirectionIn, Name: "飞书手机端",
		AppID: "cli_test", BindCode: "654321", Enabled: true,
	}
	if err := repo.Create(ctx, ch); err != nil {
		t.Fatalf("create: %v", err)
	}
	if ch.ID == "" || ch.CreatedAt.IsZero() {
		t.Fatal("expected generated ID and CreatedAt")
	}

	got, err := repo.Get(ctx, ch.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Name != "飞书手机端" || got.Platform != IMPlatformFeishu || got.Direction != IMDirectionIn ||
		got.AppID != "cli_test" || got.BindCode != "654321" || !got.Enabled {
		t.Fatalf("unexpected channel: %+v", got)
	}

	// Update 不得触碰 bind_code（配对码只能经 ResetBindCode 变更）。
	got.Name = "飞书手机端改名"
	got.WebhookURL = "https://open.feishu.cn/open-apis/bot/v2/hook/abc"
	if err := repo.Update(ctx, got); err != nil {
		t.Fatalf("update: %v", err)
	}
	after, err := repo.Get(ctx, ch.ID)
	if err != nil {
		t.Fatalf("get after update: %v", err)
	}
	if after.Name != "飞书手机端改名" || after.BindCode != "654321" {
		t.Fatalf("update should preserve bind_code: %+v", after)
	}

	if err := repo.ResetBindCode(ctx, ch.ID, "112233"); err != nil {
		t.Fatalf("reset bind code: %v", err)
	}
	after, _ = repo.Get(ctx, ch.ID)
	if after.BindCode != "112233" {
		t.Fatalf("bind code not reset: %+v", after)
	}

	if err := repo.SetEnabled(ctx, ch.ID, false); err != nil {
		t.Fatalf("set enabled: %v", err)
	}
	after, _ = repo.Get(ctx, ch.ID)
	if after.Enabled {
		t.Fatal("expected disabled")
	}

	if err := repo.Delete(ctx, ch.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := repo.Get(ctx, ch.ID); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
	// 不存在记录的写操作同样报 ErrNotFound。
	if err := repo.ResetBindCode(ctx, "no-such-id", "000000"); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestIMChannelRepoDirectionFilters(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo := NewIMChannelRepo(db)

	in := &IMChannel{ID: "in-1", Platform: IMPlatformFeishu, Direction: IMDirectionIn, Name: "in", Enabled: true}
	out := &IMChannel{ID: "out-1", Platform: IMPlatformWecom, Direction: IMDirectionOut, Name: "out", Enabled: true}
	off := &IMChannel{ID: "out-2", Platform: IMPlatformWecom, Direction: IMDirectionOut, Name: "off"}
	for _, ch := range []*IMChannel{in, out, off} {
		if err := repo.Create(ctx, ch); err != nil {
			t.Fatalf("create %s: %v", ch.ID, err)
		}
	}

	inbound, err := repo.ListEnabledInbound(ctx)
	if err != nil || len(inbound) != 1 || inbound[0].ID != "in-1" {
		t.Fatalf("inbound filter: %v %+v", err, inbound)
	}
	outbound, err := repo.ListEnabledOutbound(ctx)
	if err != nil || len(outbound) != 1 || outbound[0].ID != "out-1" {
		t.Fatalf("outbound filter should exclude disabled: %v %+v", err, outbound)
	}
	all, err := repo.List(ctx)
	if err != nil || len(all) != 3 {
		t.Fatalf("list all: %v len=%d", err, len(all))
	}
}

func TestIMBindingRepoBindUnbindCascade(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	channels := NewIMChannelRepo(db)
	bindings := NewIMBindingRepo(db)

	ch := &IMChannel{ID: "ch-1", Platform: IMPlatformFeishu, Direction: IMDirectionIn, Name: "飞书", Enabled: true}
	if err := channels.Create(ctx, ch); err != nil {
		t.Fatalf("create channel: %v", err)
	}

	// 重复绑定幂等（唯一索引 + INSERT OR IGNORE）。
	if err := bindings.Bind(ctx, "ch-1", "ou_a"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if err := bindings.Bind(ctx, "ch-1", "ou_a"); err != nil {
		t.Fatalf("re-bind: %v", err)
	}
	bound, err := bindings.IsBound(ctx, "ch-1", "ou_a")
	if err != nil || !bound {
		t.Fatalf("expected bound, err=%v", err)
	}
	if bound, _ := bindings.IsBound(ctx, "ch-1", "ou_b"); bound {
		t.Fatal("ou_b must not be bound")
	}

	list, err := bindings.ListByChannel(ctx, "ch-1")
	if err != nil || len(list) != 1 || list[0].OpenID != "ou_a" {
		t.Fatalf("list bindings: %v %+v", err, list)
	}

	if err := bindings.Unbind(ctx, "ch-1", "ou_b"); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound for unknown binding, got %v", err)
	}
	if err := bindings.Unbind(ctx, "ch-1", "ou_a"); err != nil {
		t.Fatalf("unbind: %v", err)
	}
	if bound, _ := bindings.IsBound(ctx, "ch-1", "ou_a"); bound {
		t.Fatal("expected unbound")
	}

	// 删渠道级联清空绑定（foreign_keys=ON）。
	if err := bindings.Bind(ctx, "ch-1", "ou_c"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if err := channels.Delete(ctx, "ch-1"); err != nil {
		t.Fatalf("delete channel: %v", err)
	}
	list, err = bindings.ListByChannel(ctx, "ch-1")
	if err != nil || len(list) != 0 {
		t.Fatalf("expected cascade delete, got %v %+v", err, list)
	}
}
