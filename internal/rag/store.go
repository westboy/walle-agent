package rag

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
)

// SettingKeyEmbeddingModel 嵌入模型设置键；值格式 "providerID::modelID"（设计 §3.2）。
const SettingKeyEmbeddingModel = "rag.embeddingModelRef"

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
	DocumentID string `json:"documentId"`
	Status     string `json:"status"`
	ChunkCount int    `json:"chunkCount"`
	Error      string `json:"error,omitempty"`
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
	docRepo   *storage.DocumentRepo
	chunkRepo *storage.ChunkRepo
	settings  *storage.SettingsRepo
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
	settings *storage.SettingsRepo,
	bus *eventbus.Bus,
	factory EmbedderFactory,
) *Store {
	return &Store{docRepo: docRepo, chunkRepo: chunkRepo, settings: settings, bus: bus, factory: factory}
}

// CurrentEmbeddingModel 返回当前设置的嵌入模型引用；空串表示未配置。
func (s *Store) CurrentEmbeddingModel(ctx context.Context) (string, error) {
	ref, err := s.settings.Get(ctx, SettingKeyEmbeddingModel)
	if err != nil {
		return "", fmt.Errorf("读取嵌入模型设置: %w", err)
	}
	return ref, nil
}

// SetEmbeddingModel 切换嵌入模型：写设置 → 旧模型文档标 stale → 失效索引。
func (s *Store) SetEmbeddingModel(ctx context.Context, modelRef string) error {
	if err := s.settings.Set(ctx, SettingKeyEmbeddingModel, modelRef); err != nil {
		return fmt.Errorf("保存嵌入模型设置: %w", err)
	}
	if err := s.docRepo.MarkStaleExcept(ctx, modelRef); err != nil {
		return err
	}
	s.invalidateIndex()
	return nil
}

// ImportDocument 导入本地文件：解析 → 分块 → 嵌入 → 落库。
// 未配置嵌入模型、文件解析失败在创建文档记录前直接返回错误；
// 嵌入/写入失败会把文档置 error 状态并记录原因（设计：失败置 error 并记原因）。
func (s *Store) ImportDocument(ctx context.Context, path string) (*storage.Document, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("文档路径不能为空")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("解析文档路径: %w", err)
	}
	ref, err := s.CurrentEmbeddingModel(ctx)
	if err != nil {
		return nil, err
	}
	if ref == "" {
		return nil, ErrNoEmbeddingModel
	}
	text, err := ParseDocument(abs)
	if err != nil {
		return nil, fmt.Errorf("解析文档 %q: %w", filepath.Base(abs), err)
	}
	contents := SplitChunks(text)
	if len(contents) == 0 {
		return nil, fmt.Errorf("文档 %q 无可分块内容", filepath.Base(abs))
	}

	// 先落文档记录（pending）：后续嵌入/写入失败置 error 并记原因，用户在列表可见失败文档
	doc := &storage.Document{
		Name:           filepath.Base(abs),
		Path:           abs,
		Mime:           strings.ToLower(filepath.Ext(abs)),
		Status:         storage.DocumentStatusPending,
		EmbeddingModel: ref,
	}
	if err := s.docRepo.Create(ctx, doc); err != nil {
		return nil, err
	}

	emb, err := s.factory(ctx, ref)
	if err != nil {
		s.markError(ctx, doc.ID, err)
		return nil, fmt.Errorf("初始化嵌入客户端: %w", err)
	}
	vectors, err := emb.EmbedStrings(ctx, contents)
	if err != nil {
		s.markError(ctx, doc.ID, err)
		return nil, fmt.Errorf("嵌入失败: %w", err)
	}
	blobs, err := encodeBlobs(vectors)
	if err != nil {
		s.markError(ctx, doc.ID, err)
		return nil, err
	}
	if err := s.chunkRepo.InsertBatch(ctx, doc.ID, contents, blobs); err != nil {
		s.markError(ctx, doc.ID, err)
		return nil, fmt.Errorf("写入分块: %w", err)
	}
	if err := s.docRepo.UpdateStatus(ctx, doc.ID, storage.DocumentStatusReady, len(contents), ""); err != nil {
		return nil, fmt.Errorf("更新文档状态: %w", err)
	}
	doc.Status = storage.DocumentStatusReady
	doc.ChunkCount = len(contents)

	s.invalidateIndex()
	s.emitStatus(DocStatusPayload{DocumentID: doc.ID, Status: doc.Status, ChunkCount: doc.ChunkCount})
	return doc, nil
}

// ReembedDocument 用当前嵌入模型重新嵌入文档（stale 修复入口）：
// 从原路径重新解析分块并替换旧分块，保留文档 ID 与创建时间。
func (s *Store) ReembedDocument(ctx context.Context, id string) (*storage.Document, error) {
	doc, err := s.docRepo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	ref, err := s.CurrentEmbeddingModel(ctx)
	if err != nil {
		return nil, err
	}
	if ref == "" {
		return nil, ErrNoEmbeddingModel
	}
	text, err := ParseDocument(doc.Path)
	if err != nil {
		return nil, fmt.Errorf("重新解析文档 %q: %w", doc.Name, err)
	}
	contents := SplitChunks(text)
	if len(contents) == 0 {
		s.markError(ctx, id, errors.New("文档无可分块内容"))
		return nil, fmt.Errorf("文档 %q 无可分块内容", doc.Name)
	}
	if err := s.docRepo.UpdateStatus(ctx, id, storage.DocumentStatusPending, 0, ""); err != nil {
		return nil, fmt.Errorf("更新文档状态: %w", err)
	}
	emb, err := s.factory(ctx, ref)
	if err != nil {
		s.markError(ctx, id, err)
		return nil, fmt.Errorf("初始化嵌入客户端: %w", err)
	}
	vectors, err := emb.EmbedStrings(ctx, contents)
	if err != nil {
		s.markError(ctx, id, err)
		return nil, fmt.Errorf("嵌入失败: %w", err)
	}
	blobs, err := encodeBlobs(vectors)
	if err != nil {
		s.markError(ctx, id, err)
		return nil, err
	}
	if err := s.chunkRepo.DeleteByDocument(ctx, id); err != nil {
		s.markError(ctx, id, err)
		return nil, err
	}
	if err := s.chunkRepo.InsertBatch(ctx, id, contents, blobs); err != nil {
		s.markError(ctx, id, err)
		return nil, fmt.Errorf("写入分块: %w", err)
	}
	if err := s.docRepo.SetEmbeddingModel(ctx, id, ref); err != nil {
		return nil, err
	}
	if err := s.docRepo.UpdateStatus(ctx, id, storage.DocumentStatusReady, len(contents), ""); err != nil {
		return nil, fmt.Errorf("更新文档状态: %w", err)
	}
	s.invalidateIndex()
	s.emitStatus(DocStatusPayload{DocumentID: id, Status: storage.DocumentStatusReady, ChunkCount: len(contents)})
	return s.docRepo.Get(ctx, id)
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
		return nil, fmt.Errorf("初始化嵌入客户端: %w", err)
	}
	vectors, err := emb.EmbedStrings(ctx, []string{query})
	if err != nil {
		return nil, fmt.Errorf("嵌入检索词失败: %w", err)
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
	return s.docRepo.List(ctx)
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
			log.Printf("[rag] skip chunk %s: %v", cv.ChunkID, err)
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

// markError 把文档置 error 状态并记录原因（导入/重嵌入失败路径）。
func (s *Store) markError(ctx context.Context, docID string, cause error) {
	if err := s.docRepo.UpdateStatus(ctx, docID, storage.DocumentStatusError, 0, cause.Error()); err != nil {
		log.Printf("[rag] mark document %s error failed: %v", docID, err)
	}
	s.emitStatus(DocStatusPayload{DocumentID: docID, Status: storage.DocumentStatusError, Error: cause.Error()})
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
