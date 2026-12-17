package rag

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"

	"go.uber.org/zap"
)

// SettingKeyEmbeddingModel 嵌入模型设置键；值格式 "providerID::modelID"（设计 §3.2）。
const SettingKeyEmbeddingModel = storage.SettingKeyEmbeddingModel

// DefaultTopK 检索默认返回条数。
const DefaultTopK = 5

// 可用性哨兵错误。
var (
	// ErrNoEmbeddingModel 未配置嵌入模型：RAG 明确不可用（D2），引导用户去设置选择，不静默降级。
	ErrNoEmbeddingModel = errors.New("未配置嵌入模型，请先在设置中选择 RAG 嵌入模型")
	// ErrCorruptEmbedding 分块向量 BLOB 损坏（长度非 4 字节倍数）。
	ErrCorruptEmbedding = errors.New("嵌入向量数据损坏")
)

// DocStatusPayload 文档状态事件负载（与设计 §3.6 RagDocStatusPayload 字段对齐）。
type DocStatusPayload struct {
	DocumentID  string `json:"documentId"`
	Name        string `json:"name,omitempty"`
	Status      string `json:"status"`
	ChunkCount  int    `json:"chunkCount"`
	Error       string `json:"error,omitempty"`
	ErrorCode   string `json:"errorCode,omitempty"`
	ErrorAction string `json:"errorAction,omitempty"`
}

// Citation 检索命中引用：回答内 [n] 标记与前端引用芯片的溯源信息。
type Citation struct {
	ChunkID      string  `json:"chunkId"`
	DocumentID   string  `json:"documentId"`
	DocumentName string  `json:"documentName"`
	Seq          int     `json:"seq"`
	Score        float64 `json:"score"`
	Content      string  `json:"content"`
}

// EmbedderFactory 按模型引用构造嵌入客户端；生产实现为 provider.NewEmbedderFromRef，
// 测试替身直接返回 fake embedder（隔离外部 HTTP 边界）。
type EmbedderFactory func(ctx context.Context, modelRef string) (provider.Embedder, error)

// Store 知识库核心：导入/检索/删除 + 内存向量索引（导入、删除、切换模型时失效，D1）。
type Store struct {
	logger    *zap.Logger
	docRepo   *storage.DocumentRepo
	chunkRepo *storage.ChunkRepo
	ragRepo   *storage.RAGRepo
	bus       *eventbus.Bus
	factory   EmbedderFactory

	mu         sync.RWMutex
	index      []indexEntry
	indexModel string // index 对应的嵌入模型引用
	indexReady bool   // index 是否已按 indexModel 加载
}

// indexEntry 内存索引中的一条分块向量。
type indexEntry struct {
	chunkID    string
	documentID string
	docName    string
	seq        int
	content    string
	vector     []float64
}

// NewStore 创建知识库 Store。bus 为 nil 时不发事件（测试可用）。
func NewStore(
	docRepo *storage.DocumentRepo,
	chunkRepo *storage.ChunkRepo,
	ragRepo *storage.RAGRepo,
	bus *eventbus.Bus,
	logger *zap.Logger,
	factory EmbedderFactory,
) *Store {
	return &Store{logger: logger, docRepo: docRepo, chunkRepo: chunkRepo, ragRepo: ragRepo, bus: bus, factory: factory}
}

// CurrentEmbeddingModel 返回当前设置的嵌入模型引用；空串表示未配置。
func (s *Store) CurrentEmbeddingModel(ctx context.Context) (string, error) {
	ref, err := s.ragRepo.CurrentEmbeddingModel(ctx)
	if err != nil {
		return "", fmt.Errorf("读取嵌入模型设置: %w", err)
	}
	return ref, nil
}

// SetEmbeddingModel 原子切换嵌入模型并使旧模型文档退出检索，成功后失效内存索引。
func (s *Store) SetEmbeddingModel(ctx context.Context, modelRef string) error {
	_, err := s.SetEmbeddingModelWithImpact(ctx, modelRef)
	return err
}

// SetEmbeddingModelWithImpact 返回受切换影响的文档数，供界面在切换前确认。
func (s *Store) SetEmbeddingModelWithImpact(ctx context.Context, modelRef string) (int, error) {
	affected, err := s.ragRepo.SwitchEmbeddingModelWithImpact(ctx, modelRef)
	if err != nil {
		return 0, err
	}
	s.invalidateIndex()
	return affected, nil
}

// ImportDocument 导入本地文件：解析 → 分块 → 嵌入 → 落库。
// 未配置嵌入模型、文件解析失败在创建文档记录前直接返回错误；
// 嵌入/写入失败会把文档置 error 状态并记录原因（设计：失败置 error 并记原因）。
func (s *Store) ImportDocument(ctx context.Context, path string) (*storage.Document, error) {
	return s.ImportDocumentWithOptions(ctx, path, ImportOptions{})
}

// ImportDocumentWithOptions 支持进度回报与重复内容替换；替换保留原文档 ID 和创建时间。
func (s *Store) ImportDocumentWithOptions(ctx context.Context, path string, options ImportOptions) (*storage.Document, error) {
	if strings.TrimSpace(path) == "" {
		return nil, &OperationError{Code: ErrorCodeSourceUnreadable, Message: "文档路径不能为空", Action: ErrorActionReplaceSource, Err: errors.New("empty document path")}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, ClassifyError(fmt.Errorf("解析文档路径: %w", err))
	}
	ref, err := s.CurrentEmbeddingModel(ctx)
	if err != nil {
		return nil, err
	}
	if ref == "" {
		return nil, ErrNoEmbeddingModel
	}

	reportProgress(options, ImportStageParsing, 0, 0, "正在读取并解析文档")
	metadata, err := inspectSource(abs)
	if err != nil {
		return nil, ClassifyError(err)
	}
	existing, err := s.docRepo.FindByHash(ctx, metadata.hash)
	if err != nil {
		return nil, ClassifyError(fmt.Errorf("检查重复文档: %w", err))
	}
	if options.ReplaceDocumentID != "" {
		target, err := s.docRepo.Get(ctx, options.ReplaceDocumentID)
		if err != nil {
			return nil, ClassifyError(err)
		}
		if existing != nil && existing.ID != target.ID {
			return nil, &DuplicateError{DocumentID: existing.ID, DocumentName: existing.Name}
		}
		existing = target
	}
	if existing != nil && !options.ReplaceDuplicate && options.ReplaceDocumentID == "" {
		return nil, &DuplicateError{DocumentID: existing.ID, DocumentName: existing.Name}
	}

	text, err := ParseDocument(abs)
	if err != nil {
		return nil, ClassifyError(fmt.Errorf("解析文档 %q: %w", filepath.Base(abs), err))
	}
	if err := ensureSourceUnchanged(abs, metadata); err != nil {
		return nil, ClassifyError(err)
	}
	reportProgress(options, ImportStageChunking, 0, 0, "正在切分文档")
	contents := SplitChunks(text)
	if len(contents) == 0 {
		return nil, &OperationError{Code: ErrorCodeNoContent, Message: "文档没有可导入的内容", Action: ErrorActionReplaceSource, Err: errors.New("empty document")}
	}
	reportProgress(options, ImportStageChunking, len(contents), len(contents), fmt.Sprintf("已切分为 %d 个片段", len(contents)))

	doc := existing
	if doc == nil {
		doc = &storage.Document{
			Name:             filepath.Base(abs),
			Path:             abs,
			Mime:             strings.ToLower(filepath.Ext(abs)),
			Status:           storage.DocumentStatusPending,
			EmbeddingModel:   ref,
			ContentHash:      metadata.hash,
			SizeBytes:        metadata.size,
			SourceModifiedAt: metadata.modifiedAt,
			UpdatedAt:        time.Now().UTC(),
		}
		if err := s.docRepo.Create(ctx, doc); err != nil {
			return nil, ClassifyError(fmt.Errorf("创建文档记录: %w", err))
		}
		s.emitStatus(DocStatusPayload{DocumentID: doc.ID, Name: doc.Name, Status: doc.Status})
	}

	emb, err := s.factory(ctx, ref)
	if err != nil {
		classified := ClassifyError(fmt.Errorf("初始化嵌入客户端: %w", err))
		s.failDocument(ctx, doc.ID, classified)
		return nil, classified
	}
	reportProgress(options, ImportStageEmbedding, 0, len(contents), "正在生成向量")
	vectors, err := embedWithProgress(ctx, emb, contents, func(completed, total int) {
		reportProgress(options, ImportStageEmbedding, completed, total, "正在生成向量")
	})
	if err != nil {
		classified := ClassifyError(fmt.Errorf("嵌入失败: %w", err))
		s.failDocument(ctx, doc.ID, classified)
		return nil, classified
	}
	blobs, err := encodeBlobs(vectors)
	if err != nil {
		classified := ClassifyError(err)
		s.failDocument(ctx, doc.ID, classified)
		return nil, classified
	}

	reportProgress(options, ImportStageStoring, len(contents), len(contents), "正在写入知识库")
	currentRef, err := s.CurrentEmbeddingModel(ctx)
	if err != nil {
		classified := ClassifyError(err)
		s.failDocument(ctx, doc.ID, classified)
		return nil, classified
	}
	status := storage.DocumentStatusReady
	if currentRef != ref {
		status = storage.DocumentStatusStale
	}
	if err := s.ragRepo.ReplaceEmbedding(ctx, storage.ReplaceEmbeddingInput{
		DocumentID: doc.ID, ModelRef: ref, Status: status, Contents: contents, Blobs: blobs,
		Name: filepath.Base(abs), Path: abs, Mime: strings.ToLower(filepath.Ext(abs)),
		ContentHash: metadata.hash, SizeBytes: metadata.size, SourceModifiedAt: metadata.modifiedAt,
	}); err != nil {
		classified := ClassifyError(fmt.Errorf("写入分块: %w", err))
		s.failDocument(ctx, doc.ID, classified)
		return nil, classified
	}
	stored, err := s.docRepo.Get(ctx, doc.ID)
	if err != nil {
		return nil, ClassifyError(err)
	}
	s.invalidateIndex()
	s.emitStatus(DocStatusPayload{DocumentID: stored.ID, Name: stored.Name, Status: stored.Status, ChunkCount: stored.ChunkCount})
	return stored, nil
}

// ReembedDocument 用当前嵌入模型重新嵌入文档（stale 修复入口）：
// 从原路径重新解析分块并替换旧分块，保留文档 ID 与创建时间。
func (s *Store) ReembedDocument(ctx context.Context, id string) (*storage.Document, error) {
	return s.ReembedDocumentWithProgress(ctx, id, nil)
}

// ReembedDocumentWithProgress 重新读取源文件并上报阶段进度；失败时保留旧分块。
func (s *Store) ReembedDocumentWithProgress(ctx context.Context, id string, progress func(ImportProgress)) (*storage.Document, error) {
	options := ImportOptions{Progress: progress}
	doc, err := s.docRepo.Get(ctx, id)
	if err != nil {
		return nil, ClassifyError(err)
	}
	ref, err := s.CurrentEmbeddingModel(ctx)
	if err != nil {
		return nil, err
	}
	if ref == "" {
		return nil, ErrNoEmbeddingModel
	}

	reportProgress(options, ImportStageParsing, 0, 0, "正在重新读取源文件")
	metadata, err := inspectSource(doc.Path)
	if err != nil {
		classified := ClassifyError(err)
		s.failDocument(ctx, id, classified)
		return nil, classified
	}
	text, err := ParseDocument(doc.Path)
	if err != nil {
		classified := ClassifyError(fmt.Errorf("重新解析文档 %q: %w", doc.Name, err))
		s.failDocument(ctx, id, classified)
		return nil, classified
	}
	if err := ensureSourceUnchanged(doc.Path, metadata); err != nil {
		classified := ClassifyError(err)
		s.failDocument(ctx, id, classified)
		return nil, classified
	}
	contents := SplitChunks(text)
	if len(contents) == 0 {
		classified := &OperationError{Code: ErrorCodeNoContent, Message: "文档没有可提取文字", Action: ErrorActionReplaceSource, Err: errors.New("empty document")}
		s.failDocument(ctx, id, classified)
		return nil, classified
	}
	reportProgress(options, ImportStageChunking, len(contents), len(contents), fmt.Sprintf("已切分为 %d 个片段", len(contents)))
	if err := s.docRepo.UpdateStatus(ctx, id, storage.DocumentStatusPending, doc.ChunkCount, ""); err != nil {
		return nil, ClassifyError(err)
	}
	s.emitStatus(DocStatusPayload{DocumentID: id, Name: doc.Name, Status: storage.DocumentStatusPending, ChunkCount: doc.ChunkCount})

	emb, err := s.factory(ctx, ref)
	if err != nil {
		classified := ClassifyError(fmt.Errorf("初始化嵌入客户端: %w", err))
		s.failDocument(ctx, id, classified)
		return nil, classified
	}
	reportProgress(options, ImportStageEmbedding, 0, len(contents), "正在生成向量")
	vectors, err := embedWithProgress(ctx, emb, contents, func(completed, total int) {
		reportProgress(options, ImportStageEmbedding, completed, total, "正在生成向量")
	})
	if err != nil {
		classified := ClassifyError(fmt.Errorf("嵌入失败: %w", err))
		s.failDocument(ctx, id, classified)
		return nil, classified
	}
	blobs, err := encodeBlobs(vectors)
	if err != nil {
		classified := ClassifyError(err)
		s.failDocument(ctx, id, classified)
		return nil, classified
	}
	reportProgress(options, ImportStageStoring, len(contents), len(contents), "正在替换旧分块")
	currentRef, err := s.CurrentEmbeddingModel(ctx)
	if err != nil {
		classified := ClassifyError(err)
		s.failDocument(ctx, id, classified)
		return nil, classified
	}
	status := storage.DocumentStatusReady
	if currentRef != ref {
		status = storage.DocumentStatusStale
	}
	if err := s.ragRepo.ReplaceEmbedding(ctx, storage.ReplaceEmbeddingInput{
		DocumentID: id, ModelRef: ref, Status: status, Contents: contents, Blobs: blobs,
		Name: doc.Name, Path: doc.Path, Mime: doc.Mime, ContentHash: metadata.hash,
		SizeBytes: metadata.size, SourceModifiedAt: metadata.modifiedAt,
	}); err != nil {
		classified := ClassifyError(fmt.Errorf("替换分块: %w", err))
		s.failDocument(ctx, id, classified)
		return nil, classified
	}
	stored, err := s.docRepo.Get(ctx, id)
	if err != nil {
		return nil, ClassifyError(err)
	}
	s.invalidateIndex()
	s.emitStatus(DocStatusPayload{DocumentID: id, Name: stored.Name, Status: stored.Status, ChunkCount: stored.ChunkCount})
	return stored, nil
}

// Search 嵌入 query 后对全部匹配当前嵌入模型的分块做余弦排序，取 topK 返回引用。
// topK <= 0 取 DefaultTopK；知识库为空返回空结果而非错误；
// 未配置嵌入模型返回 ErrNoEmbeddingModel（D2：明确不可用，不静默降级）。
func (s *Store) Search(ctx context.Context, query string, topK int) ([]Citation, error) {
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("检索词不能为空")
	}
	ref, err := s.CurrentEmbeddingModel(ctx)
	if err != nil {
		return nil, err
	}
	if ref == "" {
		return nil, ErrNoEmbeddingModel
	}
	if topK <= 0 {
		topK = DefaultTopK
	}
	entries, err := s.indexFor(ctx, ref)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return []Citation{}, nil
	}
	emb, err := s.factory(ctx, ref)
	if err != nil {
		return nil, ClassifyError(fmt.Errorf("初始化嵌入客户端: %w", err))
	}
	vectors, err := emb.EmbedStrings(ctx, []string{query})
	if err != nil {
		return nil, ClassifyError(fmt.Errorf("嵌入检索词失败: %w", err))
	}
	if len(vectors) != 1 || len(vectors[0]) == 0 {
		return nil, ClassifyError(errors.New("嵌入服务返回了无效检索向量"))
	}
	queryVec := vectors[0]

	type scored struct {
		entry indexEntry
		score float64
	}
	list := make([]scored, 0, len(entries))
	for _, e := range entries {
		// 维度不符的块跳过（数据与当前模型不一致时的防御，正常由 stale 机制拦截）
		if len(e.vector) != len(queryVec) {
			continue
		}
		list = append(list, scored{entry: e, score: Cosine(queryVec, e.vector)})
	}
	// 分数降序；同分按文档与序号稳定排序，保证结果可复现
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].score != list[j].score {
			return list[i].score > list[j].score
		}
		if list[i].entry.documentID != list[j].entry.documentID {
			return list[i].entry.documentID < list[j].entry.documentID
		}
		return list[i].entry.seq < list[j].entry.seq
	})
	if topK > len(list) {
		topK = len(list)
	}
	citations := make([]Citation, 0, topK)
	for _, sc := range list[:topK] {
		citations = append(citations, Citation{
			ChunkID:      sc.entry.chunkID,
			DocumentID:   sc.entry.documentID,
			DocumentName: sc.entry.docName,
			Seq:          sc.entry.seq,
			Score:        sc.score,
			Content:      sc.entry.content,
		})
	}
	return citations, nil
}

// ListDocuments 返回全部文档（管理页列表）。
func (s *Store) ListDocuments(ctx context.Context) ([]storage.Document, error) {
	documents, err := s.docRepo.List(ctx)
	if err != nil {
		return nil, err
	}
	annotateSourceState(documents)
	return documents, nil
}

// DocumentDetail 返回文档及其分块（不含向量，引用抽屉用）。
func (s *Store) DocumentDetail(ctx context.Context, id string) (*storage.Document, []storage.Chunk, error) {
	doc, err := s.docRepo.Get(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	chunks, err := s.chunkRepo.ListByDocument(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	return doc, chunks, nil
}

// DeleteDocument 删除文档（级联删除分块）并失效索引。
func (s *Store) DeleteDocument(ctx context.Context, id string) error {
	if err := s.docRepo.Delete(ctx, id); err != nil {
		return err
	}
	s.invalidateIndex()
	return nil
}

// indexFor 返回当前嵌入模型的内存索引；模型变更或导入/删除后自动重载。
func (s *Store) indexFor(ctx context.Context, ref string) ([]indexEntry, error) {
	s.mu.RLock()
	if s.indexReady && s.indexModel == ref {
		idx := s.index
		s.mu.RUnlock()
		return idx, nil
	}
	s.mu.RUnlock()

	rows, err := s.chunkRepo.ListVectorsByModel(ctx, ref)
	if err != nil {
		return nil, err
	}
	entries := make([]indexEntry, 0, len(rows))
	for _, cv := range rows {
		if len(cv.Embedding) == 0 {
			continue
		}
		vec, err := DecodeFloat32(cv.Embedding)
		if err != nil {
			// 单条损坏不阻断整体检索：记录后跳过
			s.logger.Warn("rag.chunk_skipped", zap.String("chunk_id", cv.ChunkID), zap.String("error_type", fmt.Sprintf("%T", err)))
			continue
		}
		entries = append(entries, indexEntry{
			chunkID:    cv.ChunkID,
			documentID: cv.DocumentID,
			docName:    cv.DocumentName,
			seq:        cv.Seq,
			content:    cv.Content,
			vector:     vec,
		})
	}

	s.mu.Lock()
	s.index = entries
	s.indexModel = ref
	s.indexReady = true
	s.mu.Unlock()
	return entries, nil
}

// invalidateIndex 标记内存索引失效（导入/删除/切换模型后调用）。
func (s *Store) invalidateIndex() {
	s.mu.Lock()
	s.indexReady = false
	s.mu.Unlock()
}

// failDocument 用独立收尾上下文记录失败，避免用户取消后错误状态无法落库。
func (s *Store) failDocument(ctx context.Context, docID string, cause error) {
	classified := ClassifyError(cause)
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.docRepo.UpdateFailure(cleanupCtx, docID, classified.Message, classified.Code, classified.Action); err != nil {
		s.logger.Error("rag.status_update_failed", zap.String("document_id", docID), zap.String("error_type", fmt.Sprintf("%T", err)))
	}
	s.emitStatus(DocStatusPayload{
		DocumentID: docID, Status: storage.DocumentStatusError, Error: classified.Message,
		ErrorCode: classified.Code, ErrorAction: classified.Action,
	})
}

// emitStatus 发布文档状态事件（前端刷新列表）；bus 为空时跳过。
func (s *Store) emitStatus(payload DocStatusPayload) {
	if s.bus == nil {
		return
	}
	s.bus.Publish("chat:event", events.StreamEvent{
		Type:      events.EventRagDocStatus,
		Seq:       0,
		Payload:   payload,
		Timestamp: time.Now().UnixMilli(),
	})
}

func embedWithProgress(ctx context.Context, emb provider.Embedder, contents []string, progress provider.EmbeddingProgress) ([][]float64, error) {
	if reporter, ok := emb.(provider.ProgressEmbedder); ok {
		return reporter.EmbedStringsWithProgress(ctx, contents, progress)
	}
	vectors, err := emb.EmbedStrings(ctx, contents)
	if err == nil && progress != nil {
		progress(len(contents), len(contents))
	}
	return vectors, err
}

// encodeBlobs 校验嵌入结果维度一致并编码为存储 BLOB。
func encodeBlobs(vectors [][]float64) ([][]byte, error) {
	if len(vectors) == 0 {
		return nil, errors.New("嵌入结果为空")
	}
	dim := len(vectors[0])
	blobs := make([][]byte, len(vectors))
	for i, v := range vectors {
		if len(v) != dim {
			return nil, fmt.Errorf("嵌入结果维度不一致：第 %d 块为 %d 维，期望 %d 维", i+1, len(v), dim)
		}
		blobs[i] = EncodeFloat32(v)
	}
	return blobs, nil
}
