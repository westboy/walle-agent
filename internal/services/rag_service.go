package services

import (
	"context"

	"walle-agent/internal/lifecycle"
	"walle-agent/internal/rag"
	"walle-agent/internal/storage"
)

// RAG 知识库 DTO：前后端数据结构。
type (
	// DocumentDTO 知识库文档条目（列表展示）。
	DocumentDTO struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		Mime           string `json:"mime"`
		Status         string `json:"status"` // pending / ready / stale / error
		ChunkCount     int    `json:"chunkCount"`
		EmbeddingModel string `json:"embeddingModel"`
		Error          string `json:"error"`
		CreatedAt      string `json:"createdAt"`
	}
	// ChunkDTO 文档分块（不含向量）。
	ChunkDTO struct {
		Seq     int    `json:"seq"`
		Content string `json:"content"`
	}
	// DocumentDetailDTO 文档详情（引用抽屉用：文档元信息 + 分块）。
	DocumentDetailDTO struct {
		Document DocumentDTO `json:"document"`
		Chunks   []ChunkDTO  `json:"chunks"`
	}
)

// RAGService 知识库管理 API（M5 T3）：导入/列表/删除/详情/嵌入模型切换。
// 只做编排，业务逻辑在 rag.Store。
type RAGService struct {
	store     *rag.Store
	lifecycle *lifecycle.Manager
}

// NewRAGService 创建 RAGService。
func NewRAGService(store *rag.Store, managers ...*lifecycle.Manager) *RAGService {
	var manager *lifecycle.Manager
	if len(managers) > 0 {
		manager = managers[0]
	}
	return &RAGService{store: store, lifecycle: manager}
}

// ImportDocument 导入本地文件（绝对路径；服务层用户主动操作，不走工具 workspace 校验）。
// 返回导入后的文档；失败时错误信息面向用户（含引导设置嵌入模型的提示）。
func (s *RAGService) ImportDocument(path string) (*DocumentDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	doc, err := s.store.ImportDocument(op.Context, path)
	if err != nil {
		return nil, err
	}
	dto := toDocumentDTO(doc)
	return &dto, nil
}

// ListDocuments 返回全部文档（状态/块数/嵌入模型可见）。
func (s *RAGService) ListDocuments() ([]DocumentDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	docs, err := s.store.ListDocuments(op.Context)
	if err != nil {
		return nil, err
	}
	out := make([]DocumentDTO, 0, len(docs))
	for i := range docs {
		out = append(out, toDocumentDTO(&docs[i]))
	}
	return out, nil
}

// DeleteDocument 删除文档（级联删除分块）。
func (s *RAGService) DeleteDocument(id string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	return s.store.DeleteDocument(op.Context, id)
}

// GetDocumentDetail 返回文档与分块（不含向量；引用抽屉展示原文档与命中块）。
func (s *RAGService) GetDocumentDetail(id string) (*DocumentDetailDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	doc, chunks, err := s.store.DocumentDetail(op.Context, id)
	if err != nil {
		return nil, err
	}
	dto := toDocumentDTO(doc)
	chunkDTOs := make([]ChunkDTO, 0, len(chunks))
	for _, c := range chunks {
		chunkDTOs = append(chunkDTOs, ChunkDTO{Seq: c.Seq, Content: c.Content})
	}
	return &DocumentDetailDTO{Document: dto, Chunks: chunkDTOs}, nil
}

// SetEmbeddingModel 切换嵌入模型（格式 providerID::modelID）；旧文档标记 stale，需重新嵌入。
func (s *RAGService) SetEmbeddingModel(modelRef string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	return s.store.SetEmbeddingModel(op.Context, modelRef)
}

// CurrentEmbeddingModel 返回当前嵌入模型引用；空串表示未配置。
func (s *RAGService) CurrentEmbeddingModel() (string, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return "", err
	}
	defer op.Done()
	return s.store.CurrentEmbeddingModel(op.Context)
}

// ReembedDocument 用当前嵌入模型重新嵌入文档（stale 修复；原文件需仍可访问）。
func (s *RAGService) ReembedDocument(id string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	_, err = s.store.ReembedDocument(op.Context, id)
	return err
}

// toDocumentDTO 文档实体转 DTO。
func toDocumentDTO(d *storage.Document) DocumentDTO {
	return DocumentDTO{
		ID:             d.ID,
		Name:           d.Name,
		Mime:           d.Mime,
		Status:         d.Status,
		ChunkCount:     d.ChunkCount,
		EmbeddingModel: d.EmbeddingModel,
		Error:          d.Error,
		CreatedAt:      d.CreatedAt.Format("2006-01-02 15:04"),
	}
}
