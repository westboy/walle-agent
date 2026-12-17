package rag

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"walle-agent/internal/provider"
	"walle-agent/internal/storage"

	"go.uber.org/zap"
)

// fakeEmbedder 词袋嵌入：维度=词表大小，文本命中某词对应位记 1。
// 作为外部 HTTP 边界的确定性替身，使余弦排序结果可预期（非 mock 透传）。
type fakeEmbedder struct {
	vocab map[string]int
}

func newFakeEmbedder(words ...string) *fakeEmbedder {
	vocab := make(map[string]int, len(words))
	for i, w := range words {
		vocab[w] = i
	}
	return &fakeEmbedder{vocab: vocab}
}

func (f *fakeEmbedder) EmbedStrings(_ context.Context, texts []string) ([][]float64, error) {
	out := make([][]float64, len(texts))
	for i, t := range texts {
		v := make([]float64, len(f.vocab))
		for w, idx := range f.vocab {
			if strings.Contains(t, w) {
				v[idx] = 1
			}
		}
		out[i] = v
	}
	return out, nil
}

// failingEmbedder 恒失败的嵌入客户端（验证 error 状态落库与原因记录）。
type failingEmbedder struct{}

func (failingEmbedder) EmbedStrings(context.Context, []string) ([][]float64, error) {
	return nil, errors.New("嵌入服务不可用")
}

// newTestStore 临时库 + 不发事件的 Store；factory 注入嵌入客户端来源。
func newTestStore(t *testing.T, factory EmbedderFactory) *Store {
	t.Helper()
	store, _ := newTestStoreWithDB(t, factory)
	return store
}

func newTestStoreWithDB(t *testing.T, factory EmbedderFactory) (*Store, *storage.DB) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", dir)
	db, err := storage.Open()
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return NewStore(
		storage.NewDocumentRepo(db),
		storage.NewChunkRepo(db),
		storage.NewRAGRepo(db),
		nil,
		zap.NewNop(), factory,
	), db
}

func setModel(t *testing.T, store *Store, ref string) {
	t.Helper()
	if err := store.SetEmbeddingModel(context.Background(), ref); err != nil {
		t.Fatalf("set embedding model: %v", err)
	}
}

func writeDoc(t *testing.T, name, content string) string {
	t.Helper()
	return writeTemp(t, name, content)
}

func TestImportDocumentAndSearchCitations(t *testing.T) {
	ctx := context.Background()
	fake := newFakeEmbedder("猫", "狗", "种植")
	store := newTestStore(t, func(context.Context, string) (provider.Embedder, error) {
		return fake, nil
	})
	setModel(t, store, "p1::emb")

	// 三段各 500 字：互不聚合，形成三个独立分块
	content := "猫咪爱吃鱼。" + strings.Repeat("喵", 490) + "\n\n" +
		"狗是人类的朋友。" + strings.Repeat("汪", 486) + "\n\n" +
		"种植番茄。" + strings.Repeat("光", 492)
	path := writeDoc(t, "pets.md", content)

	doc, err := store.ImportDocument(ctx, path)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if doc.Status != storage.DocumentStatusReady {
		t.Fatalf("expected ready, got %s (error=%s)", doc.Status, doc.Error)
	}
	if doc.ChunkCount != 3 || doc.EmbeddingModel != "p1::emb" {
		t.Fatalf("unexpected document: %+v", doc)
	}
	if doc.Name != "pets.md" {
		t.Fatalf("unexpected name: %s", doc.Name)
	}

	// 检索"猫"：top1 必须是含"猫"的块，分数最高，且带完整溯源信息
	cits, err := store.Search(ctx, "猫", 2)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(cits) != 2 {
		t.Fatalf("expected 2 citations, got %d", len(cits))
	}
	if !strings.Contains(cits[0].Content, "猫") {
		t.Fatalf("top citation should mention 猫, got %q", cits[0].Content)
	}
	if cits[0].Score <= 0 || cits[0].Score < cits[1].Score {
		t.Fatalf("citations not sorted desc with positive top score: %v", cits)
	}
	if cits[0].DocumentID != doc.ID || cits[0].DocumentName != "pets.md" || cits[0].Seq != 1 {
		t.Fatalf("citation missing traceability info: %+v", cits[0])
	}

	// topK 超过可用数量时返回全部
	all, err := store.Search(ctx, "猫", 10)
	if err != nil || len(all) != 3 {
		t.Fatalf("expected all 3 citations, got %d (%v)", len(all), err)
	}

	// 详情：分块按序且不含向量
	detail, chunks, err := store.DocumentDetail(ctx, doc.ID)
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	if detail.ID != doc.ID || len(chunks) != 3 {
		t.Fatalf("unexpected detail: %+v chunks=%d", detail, len(chunks))
	}
	if chunks[0].Seq != 1 || chunks[2].Seq != 3 {
		t.Fatalf("chunks not ordered by seq: %+v", chunks)
	}
}

func TestSearchEmptyKnowledgeBase(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t, func(context.Context, string) (provider.Embedder, error) {
		return newFakeEmbedder("x"), nil
	})
	setModel(t, store, "p1::emb")

	cits, err := store.Search(ctx, "任意词", 5)
	if err != nil {
		t.Fatalf("search on empty kb should not error: %v", err)
	}
	if len(cits) != 0 {
		t.Fatalf("expected no citations, got %d", len(cits))
	}
}

func TestImportRequiresEmbeddingModel(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t, func(context.Context, string) (provider.Embedder, error) {
		return newFakeEmbedder("x"), nil
	})
	path := writeDoc(t, "a.md", "内容")

	// 未配置嵌入模型：导入与检索都明确失败（D2 不静默降级）
	if _, err := store.ImportDocument(ctx, path); !errors.Is(err, ErrNoEmbeddingModel) {
		t.Fatalf("expected ErrNoEmbeddingModel on import, got %v", err)
	}
	if _, err := store.Search(ctx, "内容", 5); !errors.Is(err, ErrNoEmbeddingModel) {
		t.Fatalf("expected ErrNoEmbeddingModel on search, got %v", err)
	}
	// 未创建任何文档记录
	docs, err := store.ListDocuments(ctx)
	if err != nil || len(docs) != 0 {
		t.Fatalf("expected no document records, got %d (%v)", len(docs), err)
	}
}

func TestImportUnsupportedFileRejected(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t, func(context.Context, string) (provider.Embedder, error) {
		return newFakeEmbedder("x"), nil
	})
	setModel(t, store, "p1::emb")

	path := writeDoc(t, "a.docx", "伪 word")
	if _, err := store.ImportDocument(ctx, path); err == nil {
		t.Fatal("expected error for unsupported file")
	}
	docs, err := store.ListDocuments(ctx)
	if err != nil || len(docs) != 0 {
		t.Fatalf("expected no document records, got %d (%v)", len(docs), err)
	}
}

func TestImportEmbedFailureMarksError(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t, func(context.Context, string) (provider.Embedder, error) {
		return failingEmbedder{}, nil
	})
	setModel(t, store, "p1::emb")
	path := writeDoc(t, "a.md", "一些内容")

	if _, err := store.ImportDocument(ctx, path); err == nil {
		t.Fatal("expected import error")
	}
	docs, err := store.ListDocuments(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(docs) != 1 {
		t.Fatalf("expected 1 document record, got %d", len(docs))
	}
	if docs[0].Status != storage.DocumentStatusError || docs[0].Error == "" {
		t.Fatalf("expected error status with reason, got %+v", docs[0])
	}
}

func TestStaleDocumentsAndReembed(t *testing.T) {
	ctx := context.Background()
	fake := newFakeEmbedder("猫", "狗")
	store := newTestStore(t, func(context.Context, string) (provider.Embedder, error) {
		return fake, nil
	})
	setModel(t, store, "p1::emb")

	path := writeDoc(t, "pets.md", strings.Repeat("猫", 500)+"\n\n"+strings.Repeat("狗", 500))
	doc, err := store.ImportDocument(ctx, path)
	if err != nil {
		t.Fatalf("import: %v", err)
	}

	// 切换嵌入模型：旧文档标 stale 且不参与检索
	if err := store.SetEmbeddingModel(ctx, "p2::emb2"); err != nil {
		t.Fatalf("switch model: %v", err)
	}
	docs, err := store.ListDocuments(ctx)
	if err != nil || len(docs) != 1 || docs[0].Status != storage.DocumentStatusStale {
		t.Fatalf("expected stale document, got %+v (%v)", docs, err)
	}
	cits, err := store.Search(ctx, "猫", 5)
	if err != nil {
		t.Fatalf("search after switch: %v", err)
	}
	if len(cits) != 0 {
		t.Fatalf("stale document should not be searchable, got %d citations", len(cits))
	}

	// 重新嵌入：恢复 ready、绑定新模型、可检索
	if _, err := store.ReembedDocument(ctx, doc.ID); err != nil {
		t.Fatalf("reembed: %v", err)
	}
	docs, err = store.ListDocuments(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if docs[0].Status != storage.DocumentStatusReady || docs[0].EmbeddingModel != "p2::emb2" {
		t.Fatalf("expected ready with new model, got %+v", docs[0])
	}
	if docs[0].ChunkCount != 2 {
		t.Fatalf("expected 2 chunks after reembed, got %d", docs[0].ChunkCount)
	}
	cits, err = store.Search(ctx, "猫", 5)
	if err != nil {
		t.Fatalf("search after reembed: %v", err)
	}
	if len(cits) != 2 || !strings.Contains(cits[0].Content, "猫") {
		t.Fatalf("expected 猫 top citation after reembed, got %+v", cits)
	}
}

func TestDeleteDocumentClearsIndex(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t, func(context.Context, string) (provider.Embedder, error) {
		return newFakeEmbedder("猫"), nil
	})
	setModel(t, store, "p1::emb")

	path := writeDoc(t, "a.md", strings.Repeat("猫", 100))
	doc, err := store.ImportDocument(ctx, path)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if cits, err := store.Search(ctx, "猫", 5); err != nil || len(cits) != 1 {
		t.Fatalf("expected 1 citation before delete, got %d (%v)", len(cits), err)
	}

	if err := store.DeleteDocument(ctx, doc.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	// 索引失效：检索不再返回已删除文档的块
	cits, err := store.Search(ctx, "猫", 5)
	if err != nil {
		t.Fatalf("search after delete: %v", err)
	}
	if len(cits) != 0 {
		t.Fatalf("expected index invalidated, got %d citations", len(cits))
	}
	docs, err := store.ListDocuments(ctx)
	if err != nil || len(docs) != 0 {
		t.Fatalf("expected empty document list, got %d (%v)", len(docs), err)
	}
	if _, _, err := store.DocumentDetail(ctx, doc.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for deleted document detail, got %v", err)
	}
}

func TestImportPDFEndToEnd(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t, func(context.Context, string) (provider.Embedder, error) {
		return newFakeEmbedder("PDF"), nil
	})
	setModel(t, store, "p1::emb")

	path := writeDoc(t, "sample.pdf", buildTestPDF("Hello PDF"))
	doc, err := store.ImportDocument(ctx, path)
	if err != nil {
		t.Fatalf("import pdf: %v", err)
	}
	if doc.Status != storage.DocumentStatusReady || doc.ChunkCount == 0 {
		t.Fatalf("unexpected pdf document: %+v", doc)
	}
	if doc.Mime != ".pdf" {
		t.Fatalf("unexpected mime: %s", doc.Mime)
	}
	cits, err := store.Search(ctx, "PDF", 5)
	if err != nil || len(cits) != 1 {
		t.Fatalf("expected 1 citation from pdf, got %d (%v)", len(cits), err)
	}
	_ = os.Remove(path)
}

func TestReembedDocumentInsertFailureKeepsPreviousChunks(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStoreWithDB(t, func(context.Context, string) (provider.Embedder, error) {
		return newFakeEmbedder("replacement"), nil
	})
	setModel(t, store, "p1::emb")

	doc := &storage.Document{
		Name: "guide.md", Path: writeDoc(t, "guide.md", "replacement content"),
		Status: storage.DocumentStatusReady, EmbeddingModel: "p1::emb",
	}
	if err := store.docRepo.Create(ctx, doc); err != nil {
		t.Fatalf("create document: %v", err)
	}
	if err := store.chunkRepo.InsertBatch(ctx, doc.ID, []string{"previous content"}, [][]byte{{1, 2, 3, 4}}); err != nil {
		t.Fatalf("insert previous chunk: %v", err)
	}
	if _, err := db.SQL.ExecContext(ctx, `CREATE TRIGGER fail_reembed_chunk_insert BEFORE INSERT ON chunks
		BEGIN SELECT RAISE(ABORT, 'injected chunk insert failure'); END;`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	if _, err := store.ReembedDocument(ctx, doc.ID); err == nil {
		t.Fatal("expected injected insert failure")
	}
	chunks, err := store.chunkRepo.ListByDocument(ctx, doc.ID)
	if err != nil {
		t.Fatalf("list previous chunks: %v", err)
	}
	if len(chunks) != 1 || chunks[0].Content != "previous content" {
		t.Fatalf("previous chunks were not preserved: %+v", chunks)
	}
	stored, err := store.docRepo.Get(ctx, doc.ID)
	if err != nil {
		t.Fatalf("get document: %v", err)
	}
	if stored.Status == storage.DocumentStatusReady {
		t.Fatal("failed replacement must not report ready")
	}
}

type embedderFunc func(context.Context, []string) ([][]float64, error)

func (f embedderFunc) EmbedStrings(ctx context.Context, texts []string) ([][]float64, error) {
	return f(ctx, texts)
}

func TestImportDuplicateRequiresExplicitReplace(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t, func(context.Context, string) (provider.Embedder, error) {
		return newFakeEmbedder("alpha"), nil
	})
	setModel(t, store, "p1::emb")
	path := writeDoc(t, "duplicate.md", "alpha content")

	first, err := store.ImportDocument(ctx, path)
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	if _, err := store.ImportDocument(ctx, path); err == nil {
		t.Fatal("expected duplicate error")
	} else {
		var duplicate *DuplicateError
		if !errors.As(err, &duplicate) || duplicate.DocumentID != first.ID {
			t.Fatalf("expected duplicate with existing id, got %v", err)
		}
	}
	documents, err := store.ListDocuments(ctx)
	if err != nil || len(documents) != 1 {
		t.Fatalf("duplicate import created extra document: %+v (%v)", documents, err)
	}

	replaced, err := store.ImportDocumentWithOptions(ctx, path, ImportOptions{ReplaceDuplicate: true})
	if err != nil {
		t.Fatalf("replace duplicate: %v", err)
	}
	if replaced.ID != first.ID {
		t.Fatalf("replace should preserve document id: first=%s replaced=%s", first.ID, replaced.ID)
	}
}

func TestImportCompletesStaleWhenModelChangesDuringEmbedding(t *testing.T) {
	ctx := context.Background()
	var store *Store
	store = newTestStore(t, func(context.Context, string) (provider.Embedder, error) {
		return embedderFunc(func(ctx context.Context, texts []string) ([][]float64, error) {
			if err := store.SetEmbeddingModel(ctx, "p2::emb2"); err != nil {
				return nil, err
			}
			vectors := make([][]float64, len(texts))
			for i := range vectors {
				vectors[i] = []float64{1}
			}
			return vectors, nil
		}), nil
	})
	setModel(t, store, "p1::emb")
	path := writeDoc(t, "race.md", "content")

	doc, err := store.ImportDocument(ctx, path)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if doc.Status != storage.DocumentStatusStale || doc.EmbeddingModel != "p1::emb" {
		t.Fatalf("model race must not report ready for old model: %+v", doc)
	}
	citations, err := store.Search(ctx, "content", 5)
	if err != nil || len(citations) != 0 {
		t.Fatalf("old model document must not be searchable: %+v (%v)", citations, err)
	}
}

func TestRecoverInterruptedImportsMarksPendingRetryable(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStoreWithDB(t, func(context.Context, string) (provider.Embedder, error) {
		return newFakeEmbedder("x"), nil
	})
	doc := &storage.Document{Name: "pending.md", Status: storage.DocumentStatusPending, EmbeddingModel: "p1::emb"}
	if err := store.docRepo.Create(ctx, doc); err != nil {
		t.Fatalf("create pending: %v", err)
	}
	count, err := store.RecoverInterruptedImports(ctx)
	if err != nil || count != 1 {
		t.Fatalf("recover count=%d err=%v", count, err)
	}
	stored, err := store.docRepo.Get(ctx, doc.ID)
	if err != nil {
		t.Fatalf("get recovered: %v", err)
	}
	if stored.Status != storage.DocumentStatusError || stored.ErrorCode != ErrorCodeInterrupted || stored.ErrorAction != ErrorActionRetry {
		t.Fatalf("unexpected recovered state: %+v", stored)
	}
}

func TestImportProgressReportsStages(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t, func(context.Context, string) (provider.Embedder, error) {
		return newFakeEmbedder("progress"), nil
	})
	setModel(t, store, "p1::emb")
	path := writeDoc(t, "progress.md", "progress content")
	var stages []ImportStage
	_, err := store.ImportDocumentWithOptions(ctx, path, ImportOptions{Progress: func(progress ImportProgress) {
		stages = append(stages, progress.Stage)
	}})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	joined := strings.Join(func() []string {
		out := make([]string, len(stages))
		for i, stage := range stages {
			out[i] = string(stage)
		}
		return out
	}(), ",")
	for _, want := range []string{"parsing", "chunking", "embedding", "storing"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing stage %s in %v", want, stages)
		}
	}
}
