package memory

import (
	"context"
	"strings"
	"testing"

	"walle-agent/internal/storage"
)

func newTestManager(t *testing.T) *Manager {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return NewManager(storage.NewMemoryRepo(db))
}

func TestSaveRecallIndex(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t)

	// 索引初始为空
	if idx := m.IndexText(ctx); idx != "" {
		t.Fatalf("expected empty index, got %q", idx)
	}

	// 保存两条
	if _, err := m.Save(ctx, "profile", "用户在使用 StepFun 的 API", "agent"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Save(ctx, "preference", "喜欢简洁的回答", "user"); err != nil {
		t.Fatal(err)
	}

	// 索引含摘要
	idx := m.IndexText(ctx)
	if !strings.Contains(idx, "StepFun") || !strings.Contains(idx, "简洁") {
		t.Fatalf("index missing content:\n%s", idx)
	}

	// 召回
	got, err := m.Recall(ctx, "API")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "StepFun") || strings.Contains(got, "简洁") {
		t.Fatalf("recall mismatch:\n%s", got)
	}

	// 空查询返回全部
	all, err := m.Recall(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(all, "StepFun") || !strings.Contains(all, "简洁") {
		t.Fatalf("recall-all mismatch:\n%s", all)
	}

	// 停用后不进索引
	list, _ := m.List(ctx)
	if err := m.SetEnabled(ctx, list[0].ID, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(m.IndexText(ctx), list[0].Summary) {
		t.Fatal("disabled memory should not appear in index")
	}

	// 删除
	if err := m.Delete(ctx, list[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(ctx, list[0].ID); err != storage.ErrNotFound {
		t.Fatalf("expected ErrNotFound on re-delete, got %v", err)
	}
}

func TestSaveValidates(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t)
	if _, err := m.Save(ctx, "fact", "   ", "agent"); err == nil {
		t.Fatal("empty content should error")
	}
}
