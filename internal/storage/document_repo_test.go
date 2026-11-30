package storage

import (
	"context"
	"testing"
)

func TestDocumentRepoCRUDStaleAndCascade(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	docRepo := NewDocumentRepo(db)
	chunkRepo := NewChunkRepo(db)

	doc := &Document{Name: "guide.md", Path: "/tmp/guide.md", Mime: ".md", EmbeddingModel: "p1::emb"}
	if err := docRepo.Create(ctx, doc); err != nil {
		t.Fatalf("create document: %v", err)
	}
	if doc.ID == "" {
		t.Fatal("expected generated ID")
	}
	if doc.Status != DocumentStatusPending {
		t.Fatalf("expected pending status, got %s", doc.Status)
	}

	got, err := docRepo.Get(ctx, doc.ID)
	if err != nil {
		t.Fatalf("get document: %v", err)
	}
	if got.Name != "guide.md" || got.EmbeddingModel != "p1::emb" {
		t.Fatalf("unexpected document: %+v", got)
	}

	// 批量写分块：BLOB 不透传解析，存储层只保证原样存取
	blobs := [][]byte{{1, 2, 3, 4}, {5, 6, 7, 8}}
	if err := chunkRepo.InsertBatch(ctx, doc.ID, []string{"第一块", "第二块"}, blobs); err != nil {
		t.Fatalf("insert chunks: %v", err)
	}
	if err := docRepo.UpdateStatus(ctx, doc.ID, DocumentStatusReady, 2, ""); err != nil {
		t.Fatalf("update status: %v", err)
	}

	// ListByDocument 不含 embedding 列，按 seq 升序
	chunks, err := chunkRepo.ListByDocument(ctx, doc.ID)
	if err != nil || len(chunks) != 2 {
		t.Fatalf("list chunks: %v len=%d", err, len(chunks))
	}
	if chunks[0].Seq != 1 || chunks[1].Seq != 2 || chunks[0].Content != "第一块" {
		t.Fatalf("unexpected chunks: %+v", chunks)
	}

	// 向量加载按嵌入模型过滤（stale 文档不参与检索的存储层保障）
	vecs, err := chunkRepo.ListVectorsByModel(ctx, "p1::emb")
	if err != nil || len(vecs) != 2 {
		t.Fatalf("list vectors: %v len=%d", err, len(vecs))
	}
	if vecs[0].DocumentName != "guide.md" || string(vecs[0].Embedding) != string(blobs[0]) {
		t.Fatalf("unexpected vector row: %+v", vecs[0])
	}
	other, err := chunkRepo.ListVectorsByModel(ctx, "p2::other")
	if err != nil || len(other) != 0 {
		t.Fatalf("expected no vectors for other model, got %d (%v)", len(other), err)
	}

	// error 状态的文档不被 MarkStaleExcept 伪装（失败文档应走重新导入）
	failed := &Document{Name: "bad.md", Status: DocumentStatusError, EmbeddingModel: "p1::emb"}
	if err := docRepo.Create(ctx, failed); err != nil {
		t.Fatalf("create failed doc: %v", err)
	}

	// 切换嵌入模型：旧模型 ready 文档标 stale，其向量不再加载
	if err := docRepo.MarkStaleExcept(ctx, "p2::other"); err != nil {
		t.Fatalf("mark stale: %v", err)
	}
	got, err = docRepo.Get(ctx, doc.ID)
	if err != nil {
		t.Fatalf("get after stale: %v", err)
	}
	if got.Status != DocumentStatusStale {
		t.Fatalf("expected stale, got %s", got.Status)
	}
	failed, _ = docRepo.Get(ctx, failed.ID)
	if failed.Status != DocumentStatusError {
		t.Fatalf("error document must stay error, got %s", failed.Status)
	}
	staleVecs, err := chunkRepo.ListVectorsByModel(ctx, "p1::emb")
	if err != nil || len(staleVecs) != 0 {
		t.Fatalf("stale document vectors should not load, got %d (%v)", len(staleVecs), err)
	}

	// 删除文档级联清理分块
	if err := docRepo.Delete(ctx, doc.ID); err != nil {
		t.Fatalf("delete document: %v", err)
	}
	chunks, err = chunkRepo.ListByDocument(ctx, doc.ID)
	if err != nil || len(chunks) != 0 {
		t.Fatalf("expected cascade delete, got %d chunks (%v)", len(chunks), err)
	}
	if _, err := docRepo.Get(ctx, doc.ID); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestDocumentRepoUpdateStatusMissing(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	docRepo := NewDocumentRepo(db)
	if err := docRepo.UpdateStatus(ctx, "missing", DocumentStatusReady, 1, ""); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestChunkRepoInsertBatchValidation(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	docRepo := NewDocumentRepo(db)
	chunkRepo := NewChunkRepo(db)
	doc := &Document{Name: "d.md"}
	if err := docRepo.Create(ctx, doc); err != nil {
		t.Fatalf("create doc: %v", err)
	}
	if err := chunkRepo.InsertBatch(ctx, doc.ID, []string{"a"}, nil); err == nil {
		t.Fatal("expected error when blobs count mismatches contents")
	}
	if err := chunkRepo.InsertBatch(ctx, doc.ID, nil, nil); err == nil {
		t.Fatal("expected error when contents empty")
	}
}
