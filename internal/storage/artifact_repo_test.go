package storage

import (
	"context"
	"testing"
)

// TestArtifactRepoVersioning 覆盖产物 repo 持久化语义：
// 创建写 v1、更新版本递增、列表按时间倒序、版本可回切、删除级联版本。
func TestArtifactRepoVersioning(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	convRepo := NewConversationRepo(db)
	repo := NewArtifactRepo(db)

	conv := &Conversation{Title: "产物测试"}
	if err := convRepo.Create(ctx, conv); err != nil {
		t.Fatalf("create conv: %v", err)
	}

	a := &Artifact{ConversationID: conv.ID, Title: "周报", Type: "markdown"}
	if err := repo.Create(ctx, a, "# 第一版"); err != nil {
		t.Fatalf("create artifact: %v", err)
	}
	if a.ID == "" || a.CurrentVersion != 1 {
		t.Fatalf("unexpected artifact after create: %+v", a)
	}

	// 更新内容产生新版本
	updated, err := repo.UpdateContent(ctx, a.ID, "# 第二版")
	if err != nil {
		t.Fatalf("update content: %v", err)
	}
	if updated.CurrentVersion != 2 {
		t.Fatalf("current version = %d, want 2", updated.CurrentVersion)
	}
	versions, err := repo.Versions(ctx, a.ID)
	if err != nil {
		t.Fatalf("versions: %v", err)
	}
	if len(versions) != 2 || versions[0].Version != 1 || versions[1].Version != 2 {
		t.Fatalf("unexpected versions: %+v", versions)
	}
	if versions[0].Content != "# 第一版" || versions[1].Content != "# 第二版" {
		t.Fatalf("version contents wrong: %+v", versions)
	}

	// 版本回切：可按版本号取历史内容
	v1, err := repo.Version(ctx, a.ID, 1)
	if err != nil {
		t.Fatalf("version 1: %v", err)
	}
	if v1.Content != "# 第一版" {
		t.Fatalf("version 1 content = %q", v1.Content)
	}
	if _, err := repo.Version(ctx, a.ID, 99); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound for missing version, got %v", err)
	}

	// 列表按创建时间倒序
	a2 := &Artifact{ConversationID: conv.ID, Title: "第二个", Type: "code"}
	if err := repo.Create(ctx, a2, "print(1)"); err != nil {
		t.Fatalf("create second artifact: %v", err)
	}
	list, err := repo.ListByConversation(ctx, conv.ID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 2 || list[0].ID != a2.ID {
		t.Fatalf("list order wrong (want newest first): %+v", list)
	}

	// 不存在返回 ErrNotFound
	if _, err := repo.Get(ctx, "no-such-id"); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := repo.Delete(ctx, "no-such-id"); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound on delete, got %v", err)
	}
}

// TestArtifactRepoCascade 覆盖级联删除语义：
// 删产物级联版本；删会话级联产物（FK ON DELETE CASCADE + foreign_keys=ON）。
func TestArtifactRepoCascade(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	convRepo := NewConversationRepo(db)
	repo := NewArtifactRepo(db)

	conv := &Conversation{Title: "级联测试"}
	if err := convRepo.Create(ctx, conv); err != nil {
		t.Fatalf("create conv: %v", err)
	}
	a := &Artifact{ConversationID: conv.ID, Title: "t", Type: "html"}
	if err := repo.Create(ctx, a, "<p>x</p>"); err != nil {
		t.Fatalf("create artifact: %v", err)
	}

	// 删产物 → 版本级联清空
	if err := repo.Delete(ctx, a.ID); err != nil {
		t.Fatalf("delete artifact: %v", err)
	}
	versions, err := repo.Versions(ctx, a.ID)
	if err != nil {
		t.Fatalf("versions after delete: %v", err)
	}
	if len(versions) != 0 {
		t.Fatalf("expected versions cascaded, got %d", len(versions))
	}

	// 删会话 → 产物级联清空
	a2 := &Artifact{ConversationID: conv.ID, Title: "t2", Type: "svg"}
	if err := repo.Create(ctx, a2, "<svg/>"); err != nil {
		t.Fatalf("create artifact 2: %v", err)
	}
	if err := convRepo.Delete(ctx, conv.ID); err != nil {
		t.Fatalf("delete conv: %v", err)
	}
	list, err := repo.ListByConversation(ctx, conv.ID)
	if err != nil {
		t.Fatalf("list after conv delete: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("expected artifacts cascaded with conversation, got %d", len(list))
	}
}
