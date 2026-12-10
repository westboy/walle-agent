package storage

import (
	"context"
	"testing"
)

func TestRAGRepoReplaceEmbeddingRollback(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	documents := NewDocumentRepo(db)
	chunks := NewChunkRepo(db)
	doc := &Document{Name: "guide.md", Status: DocumentStatusReady, EmbeddingModel: "old::model", ChunkCount: 1}
	if err := documents.Create(ctx, doc); err != nil {
		t.Fatalf("create document: %v", err)
	}
	if err := chunks.InsertBatch(ctx, doc.ID, []string{"previous"}, [][]byte{{1, 2, 3, 4}}); err != nil {
		t.Fatalf("insert previous chunk: %v", err)
	}
	if _, err := db.SQL.ExecContext(ctx, `CREATE TRIGGER fail_rag_replacement BEFORE INSERT ON chunks
		BEGIN SELECT RAISE(ABORT, 'injected chunk insert failure'); END;`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	repo := NewRAGRepo(db)
	err := repo.ReplaceEmbedding(ctx, ReplaceEmbeddingInput{
		DocumentID: doc.ID, ModelRef: "new::model", Contents: []string{"replacement"}, Blobs: [][]byte{{5, 6, 7, 8}},
	})
	if err == nil {
		t.Fatal("expected injected insert failure")
	}
	remaining, err := chunks.ListByDocument(ctx, doc.ID)
	if err != nil {
		t.Fatalf("list chunks: %v", err)
	}
	if len(remaining) != 1 || remaining[0].Content != "previous" {
		t.Fatalf("transaction did not preserve previous chunks: %+v", remaining)
	}
	stored, err := documents.Get(ctx, doc.ID)
	if err != nil {
		t.Fatalf("get document: %v", err)
	}
	if stored.Status != DocumentStatusReady || stored.EmbeddingModel != "old::model" || stored.ChunkCount != 1 {
		t.Fatalf("transaction changed document despite rollback: %+v", stored)
	}
}

func TestRAGRepoReplaceEmbeddingCommits(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	documents := NewDocumentRepo(db)
	chunks := NewChunkRepo(db)
	doc := &Document{Name: "guide.md", Status: DocumentStatusPending, EmbeddingModel: "old::model"}
	if err := documents.Create(ctx, doc); err != nil {
		t.Fatalf("create document: %v", err)
	}
	if err := chunks.InsertBatch(ctx, doc.ID, []string{"previous"}, [][]byte{{1, 2, 3, 4}}); err != nil {
		t.Fatalf("insert previous chunk: %v", err)
	}

	repo := NewRAGRepo(db)
	if err := repo.ReplaceEmbedding(ctx, ReplaceEmbeddingInput{
		DocumentID: doc.ID, ModelRef: "new::model", Contents: []string{"first", "second"}, Blobs: [][]byte{{1}, {2}},
	}); err != nil {
		t.Fatalf("replace embedding: %v", err)
	}
	remaining, err := chunks.ListByDocument(ctx, doc.ID)
	if err != nil {
		t.Fatalf("list chunks: %v", err)
	}
	if len(remaining) != 2 || remaining[0].Content != "first" || remaining[1].Content != "second" {
		t.Fatalf("unexpected replacement chunks: %+v", remaining)
	}
	stored, err := documents.Get(ctx, doc.ID)
	if err != nil {
		t.Fatalf("get document: %v", err)
	}
	if stored.Status != DocumentStatusReady || stored.EmbeddingModel != "new::model" || stored.ChunkCount != 2 || stored.Error != "" {
		t.Fatalf("unexpected committed document: %+v", stored)
	}
}

func TestRAGRepoSwitchEmbeddingModelRollback(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	settings := NewSettingsRepo(db)
	if err := settings.Set(ctx, "rag.embeddingModelRef", "old::model"); err != nil {
		t.Fatalf("save old model: %v", err)
	}
	documents := NewDocumentRepo(db)
	doc := &Document{Name: "guide.md", Status: DocumentStatusReady, EmbeddingModel: "old::model"}
	if err := documents.Create(ctx, doc); err != nil {
		t.Fatalf("create document: %v", err)
	}
	if _, err := db.SQL.ExecContext(ctx, `CREATE TRIGGER fail_rag_stale BEFORE UPDATE ON documents
		WHEN NEW.status = 'stale' BEGIN SELECT RAISE(ABORT, 'injected stale failure'); END;`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	repo := NewRAGRepo(db)
	if err := repo.SwitchEmbeddingModel(ctx, "new::model"); err == nil {
		t.Fatal("expected injected stale failure")
	}
	ref, err := settings.Get(ctx, "rag.embeddingModelRef")
	if err != nil {
		t.Fatalf("read old model: %v", err)
	}
	if ref != "old::model" {
		t.Fatalf("settings changed despite rollback: %q", ref)
	}
}
