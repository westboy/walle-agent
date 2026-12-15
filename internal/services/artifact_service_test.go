package services

import (
	"context"
	"testing"
	"time"

	"walle-agent/internal/artifact"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/storage"
)

// TestArtifactServiceDTO 覆盖服务层编排契约：六个 API 的 DTO 形态与
// 版本递增语义（SaveNew → UpdateContent → GetVersions/GetDetail/List）。
func TestArtifactServiceDTO(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	convRepo := storage.NewConversationRepo(db)
	conv := &storage.Conversation{Title: "服务测试"}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatalf("create conv: %v", err)
	}
	svc := NewArtifactService(artifact.NewManager(storage.NewArtifactRepo(db), eventbus.New(64)))

	// 新建（title 留空 → 内容首行派生）
	dto, err := svc.SaveNew(conv.ID, "", artifact.TypeCode, "func main() {}")
	if err != nil {
		t.Fatalf("save new: %v", err)
	}
	if dto.ID == "" || dto.CurrentVersion != 1 || dto.Title != "func main() {}" {
		t.Fatalf("unexpected dto: %+v", dto)
	}

	// 更新 → v2
	updated, err := svc.UpdateContent(conv.ID, dto.ID, "func main() { println(1) }")
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.CurrentVersion != 2 {
		t.Fatalf("current version = %d, want 2", updated.CurrentVersion)
	}

	// 版本列表（升序、含内容）
	versions, err := svc.GetVersions(conv.ID, dto.ID)
	if err != nil {
		t.Fatalf("get versions: %v", err)
	}
	if len(versions) != 2 || versions[0].Version != 1 || versions[1].Content != "func main() { println(1) }" {
		t.Fatalf("unexpected versions: %+v", versions)
	}
	for _, version := range versions {
		if version.RunID != "" {
			t.Fatalf("manual version exposed a run source: %+v", version)
		}
		if _, err := time.Parse(time.RFC3339Nano, version.CreatedAt); err != nil {
			t.Fatalf("version timestamp is not a UTC instant: %q, %v", version.CreatedAt, err)
		}
	}

	// 详情（头记录 + 版本）
	detail, err := svc.GetDetail(conv.ID, dto.ID)
	if err != nil {
		t.Fatalf("get detail: %v", err)
	}
	if detail.Artifact.ID != dto.ID || len(detail.Versions) != 2 {
		t.Fatalf("unexpected detail: %+v", detail)
	}

	// 列表与删除
	list, err := svc.ListByConversation(conv.ID)
	if err != nil || len(list) != 1 || list[0].ID != dto.ID {
		t.Fatalf("list: %v %+v", err, list)
	}
	if err := svc.Delete(conv.ID, dto.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := svc.GetDetail(conv.ID, dto.ID); err != storage.ErrNotFound {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestArtifactServiceProjectsVersionRunSourceWithinConversation(t *testing.T) {
	ctx := context.Background()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "来源会话"}
	other := &storage.Conversation{Title: "其他会话"}
	for _, item := range []*storage.Conversation{conversation, other} {
		if err := conversations.Create(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	runs := storage.NewRunRepo(db, testTaskPolicy())
	first, err := runs.Prepare(ctx, storage.PrepareRunInput{ConversationID: conversation.ID, Source: storage.RunSourceChat, Content: "第一轮"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := runs.Prepare(ctx, storage.PrepareRunInput{ConversationID: conversation.ID, Source: storage.RunSourceChat, Content: "第二轮"})
	if err != nil {
		t.Fatal(err)
	}
	manager := artifact.NewManager(storage.NewArtifactRepo(db), eventbus.New(64))
	record, err := manager.Create(ctx, conversation.ID, first.Run.ID, artifact.TypeMarkdown, "报告", "v1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.UpdateForRun(ctx, record.ID, "v2", second.Run.ID); err != nil {
		t.Fatal(err)
	}
	service := NewArtifactService(manager)
	versions, err := service.GetVersions(conversation.ID, record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 2 || versions[0].RunID != first.Run.ID || versions[1].RunID != second.Run.ID {
		t.Fatalf("version sources = %+v", versions)
	}
	if _, err := service.GetVersions(other.ID, record.ID); err != storage.ErrNotFound {
		t.Fatalf("cross-conversation artifact read error = %v", err)
	}
}
