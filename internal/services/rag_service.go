package services

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/rag"
	"walle-agent/internal/storage"

	"github.com/google/uuid"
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
		ErrorCode      string `json:"errorCode"`
		ErrorAction    string `json:"errorAction"`
		SizeBytes      int64  `json:"sizeBytes"`
		SourceState    string `json:"sourceState"` // available / modified / missing
		CreatedAt      string `json:"createdAt"`
		UpdatedAt      string `json:"updatedAt"`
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
	// ImportJobDTO 是一次导入或重嵌入任务的运行时快照。
	ImportJobDTO struct {
		ID         string `json:"id"`
		Kind       string `json:"kind"`   // import / reembed
		Status     string `json:"status"` // running / completed / failed / cancelled / duplicate
		Stage      string `json:"stage"`
		Name       string `json:"name"`
		DocumentID string `json:"documentId,omitempty"`
		Completed  int    `json:"completed"`
		Total      int    `json:"total"`
		Message    string `json:"message"`
		ErrorCode  string `json:"errorCode,omitempty"`
		Error      string `json:"error,omitempty"`
		Action     string `json:"action,omitempty"`
		CreatedAt  string `json:"createdAt"`
		UpdatedAt  string `json:"updatedAt"`
	}
)

// EmbeddingModelValidator 在保存知识库设置前验证模型引用，防止把对话模型写入嵌入配置。
// currentRef 用于仅兼容已经保存的旧版未分类引用。
type EmbeddingModelValidator func(context.Context, string, string) error

// RAGService 知识库管理 API（M5 T3）：导入/列表/删除/详情/嵌入模型切换。
// 只做编排，业务逻辑在 rag.Store。
type RAGService struct {
	store                  *rag.Store
	lifecycle              *lifecycle.Manager
	bus                    *eventbus.Bus
	validateEmbeddingModel EmbeddingModelValidator

	mu   sync.Mutex
	jobs map[string]*importJob
}

type importJob struct {
	dto    ImportJobDTO
	cancel context.CancelFunc
}

// NewRAGService 创建 RAGService；生产装配必须注入嵌入模型校验器，测试可显式传 nil。
func NewRAGService(store *rag.Store, bus *eventbus.Bus, manager *lifecycle.Manager, validator EmbeddingModelValidator) *RAGService {
	return &RAGService{store: store, lifecycle: manager, bus: bus, validateEmbeddingModel: validator, jobs: make(map[string]*importJob)}
}

// ImportDocument 保留同步导入入口，兼容既有调用方；界面使用 StartImport 获取进度与取消能力。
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

// StartImport 异步导入本地文件，立即返回任务标识；重复内容默认返回 duplicate 任务供界面确认。
func (s *RAGService) StartImport(path string, replaceDuplicate bool) (*ImportJobDTO, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("文档路径不能为空")
	}
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(op.Context)
	now := time.Now().UTC()
	job := &importJob{
		dto: ImportJobDTO{
			ID: uuid.NewString(), Kind: "import", Status: "running", Stage: string(rag.ImportStageParsing),
			Name: filepath.Base(path), Message: "等待开始", CreatedAt: now.Format("2006-01-02 15:04"), UpdatedAt: now.Format("2006-01-02 15:04"),
		},
		cancel: cancel,
	}
	s.mu.Lock()
	s.jobs[job.dto.ID] = job
	s.mu.Unlock()
	s.publishJob(job.dto)
	go s.runImport(op, ctx, cancel, job, path, rag.ImportOptions{ReplaceDuplicate: replaceDuplicate})
	result := job.dto
	return &result, nil
}

// StartReplaceSource 为失败文档选择新源文件，并保留原文档 ID 与创建时间。
func (s *RAGService) StartReplaceSource(id, path string) (*ImportJobDTO, error) {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(path) == "" {
		return nil, errors.New("文档 ID 和源文件路径不能为空")
	}
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	doc, err := s.store.Document(op.Context, id)
	if err != nil {
		op.Done()
		return nil, err
	}
	ctx, cancel := context.WithCancel(op.Context)
	now := time.Now().UTC()
	job := &importJob{dto: ImportJobDTO{
		ID: uuid.NewString(), Kind: "replace", Status: "running", Stage: string(rag.ImportStageParsing),
		Name: doc.Name, DocumentID: doc.ID, Message: "等待开始", CreatedAt: now.Format("2006-01-02 15:04"), UpdatedAt: now.Format("2006-01-02 15:04"),
	}, cancel: cancel}
	s.mu.Lock()
	s.jobs[job.dto.ID] = job
	s.mu.Unlock()
	s.publishJob(job.dto)
	go s.runImport(op, ctx, cancel, job, path, rag.ImportOptions{ReplaceDocumentID: id})
	result := job.dto
	return &result, nil
}

func (s *RAGService) runImport(op *lifecycle.Operation, ctx context.Context, cancel context.CancelFunc, job *importJob, path string, options rag.ImportOptions) {
	defer op.Done()
	defer cancel()
	doc, err := s.store.ImportDocumentWithOptions(ctx, path, rag.ImportOptions{
		ReplaceDuplicate:  options.ReplaceDuplicate,
		ReplaceDocumentID: options.ReplaceDocumentID,
		Progress: func(progress rag.ImportProgress) {
			s.updateJob(job.dto.ID, func(dto *ImportJobDTO) {
				dto.Stage = string(progress.Stage)
				dto.Completed = progress.Completed
				dto.Total = progress.Total
				dto.Message = progress.Message
			})
		},
	})
	if err != nil {
		classified := rag.ClassifyError(err)
		status := "failed"
		if classified.Code == rag.ErrorCodeDuplicate {
			status = "duplicate"
		}
		if classified.Code == rag.ErrorCodeCancelled {
			status = "cancelled"
		}
		s.updateJob(job.dto.ID, func(dto *ImportJobDTO) {
			dto.Status = status
			dto.ErrorCode = classified.Code
			dto.Error = classified.Message
			dto.Action = classified.Action
			dto.Message = classified.Message
			if duplicate, ok := errors.AsType[*rag.DuplicateError](err); ok {
				dto.DocumentID = duplicate.DocumentID
			}
		})
		return
	}
	s.updateJob(job.dto.ID, func(dto *ImportJobDTO) {
		dto.Status = "completed"
		dto.Stage = string(rag.ImportStageComplete)
		dto.DocumentID = doc.ID
		dto.Name = doc.Name
		dto.Completed = doc.ChunkCount
		dto.Total = doc.ChunkCount
		dto.Message = "导入完成"
	})
}

// GetImportJob 返回任务当前快照。
func (s *RAGService) GetImportJob(id string) (*ImportJobDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job, ok := s.jobs[id]
	if !ok {
		return nil, errors.New("导入任务不存在或已过期")
	}
	result := job.dto
	return &result, nil
}

// ListImportJobs 返回最近任务快照，供页面刷新后恢复进度。
func (s *RAGService) ListImportJobs() ([]ImportJobDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ImportJobDTO, 0, len(s.jobs))
	for _, job := range s.jobs {
		out = append(out, job.dto)
	}
	sortImportJobs(out)
	return out, nil
}

// CancelImport 取消正在运行的任务；已结束任务返回当前状态，不重复改变结果。
func (s *RAGService) CancelImport(id string) (*ImportJobDTO, error) {
	s.mu.Lock()
	job, ok := s.jobs[id]
	if !ok {
		s.mu.Unlock()
		return nil, errors.New("导入任务不存在或已过期")
	}
	if job.dto.Status == "running" {
		job.cancel()
	}
	result := job.dto
	s.mu.Unlock()
	return &result, nil
}

// StartReembed 异步重新嵌入单个文档。
func (s *RAGService) StartReembed(id string) (*ImportJobDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	doc, err := s.store.Document(op.Context, id)
	if err != nil {
		op.Done()
		return nil, err
	}
	ctx, cancel := context.WithCancel(op.Context)
	now := time.Now().UTC()
	job := &importJob{dto: ImportJobDTO{
		ID: uuid.NewString(), Kind: "reembed", Status: "running", Stage: string(rag.ImportStageParsing),
		Name: doc.Name, DocumentID: doc.ID, Message: "等待开始", CreatedAt: now.Format("2006-01-02 15:04"), UpdatedAt: now.Format("2006-01-02 15:04"),
	}, cancel: cancel}
	s.mu.Lock()
	s.jobs[job.dto.ID] = job
	s.mu.Unlock()
	s.publishJob(job.dto)
	go s.runReembed(op, ctx, cancel, job, id)
	result := job.dto
	return &result, nil
}

func (s *RAGService) runReembed(op *lifecycle.Operation, ctx context.Context, cancel context.CancelFunc, job *importJob, id string) {
	defer op.Done()
	defer cancel()
	doc, err := s.store.ReembedDocumentWithProgress(ctx, id, func(progress rag.ImportProgress) {
		s.updateJob(job.dto.ID, func(dto *ImportJobDTO) {
			dto.Stage = string(progress.Stage)
			dto.Completed = progress.Completed
			dto.Total = progress.Total
			dto.Message = progress.Message
		})
	})
	if err != nil {
		classified := rag.ClassifyError(err)
		status := "failed"
		if classified.Code == rag.ErrorCodeCancelled {
			status = "cancelled"
		}
		s.updateJob(job.dto.ID, func(dto *ImportJobDTO) {
			dto.Status = status
			dto.ErrorCode = classified.Code
			dto.Error = classified.Message
			dto.Action = classified.Action
			dto.Message = classified.Message
		})
		return
	}
	s.updateJob(job.dto.ID, func(dto *ImportJobDTO) {
		dto.Status = "completed"
		dto.Stage = string(rag.ImportStageComplete)
		dto.DocumentID = doc.ID
		dto.Name = doc.Name
		dto.Completed = doc.ChunkCount
		dto.Total = doc.ChunkCount
		dto.Message = "重新嵌入完成"
	})
}

// StartReembedAll 为所有待重新嵌入或失败的文档建立任务。
func (s *RAGService) StartReembedAll() ([]ImportJobDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	documents, err := s.store.ListDocuments(op.Context)
	op.Done()
	if err != nil {
		return nil, err
	}
	out := make([]ImportJobDTO, 0)
	for i := range documents {
		if documents[i].Status != storage.DocumentStatusStale && documents[i].Status != storage.DocumentStatusError {
			continue
		}
		job, err := s.StartReembed(documents[i].ID)
		if err != nil {
			return nil, err
		}
		out = append(out, *job)
	}
	return out, nil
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

// EmbeddingModelSwitchImpact 返回切换模型后需要重新嵌入的文档数。
func (s *RAGService) EmbeddingModelSwitchImpact(modelRef string) (int, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return 0, err
	}
	defer op.Done()
	return s.store.CountDocumentsForModelSwitch(op.Context, modelRef)
}

// SetEmbeddingModel 切换嵌入模型（格式 providerID::modelID）；旧文档标记 stale，需重新嵌入。
func (s *RAGService) SetEmbeddingModel(modelRef string) error {
	if strings.TrimSpace(modelRef) == "" {
		return errors.New("嵌入模型不能为空")
	}
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	if s.validateEmbeddingModel != nil {
		currentRef, err := s.store.CurrentEmbeddingModel(op.Context)
		if err != nil {
			return err
		}
		if err := s.validateEmbeddingModel(op.Context, modelRef, currentRef); err != nil {
			return err
		}
	}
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

// ReembedDocument 保留同步重嵌入入口；界面使用 StartReembed 获取进度。
func (s *RAGService) ReembedDocument(id string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	_, err = s.store.ReembedDocument(op.Context, id)
	return err
}

func (s *RAGService) updateJob(id string, update func(*ImportJobDTO)) {
	s.mu.Lock()
	job, ok := s.jobs[id]
	if !ok {
		s.mu.Unlock()
		return
	}
	update(&job.dto)
	job.dto.UpdatedAt = time.Now().UTC().Format("2006-01-02 15:04")
	snapshot := job.dto
	s.mu.Unlock()
	s.publishJob(snapshot)
	s.pruneJobs()
}

func (s *RAGService) publishJob(job ImportJobDTO) {
	if s.bus == nil {
		return
	}
	s.bus.Publish("chat:event", events.StreamEvent{
		Type: events.EventRagImportStatus, Payload: job, Timestamp: time.Now().UnixMilli(),
	})
}

func (s *RAGService) pruneJobs() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.jobs) <= 100 {
		return
	}
	oldestID := ""
	oldestTime := time.Now().Add(24 * time.Hour)
	for id, job := range s.jobs {
		if job.dto.Status == "running" {
			continue
		}
		created, err := time.Parse("2006-01-02 15:04", job.dto.CreatedAt)
		if err == nil && created.Before(oldestTime) {
			oldestTime = created
			oldestID = id
		}
	}
	if oldestID != "" {
		delete(s.jobs, oldestID)
	}
}

func sortImportJobs(jobs []ImportJobDTO) {
	for i := 1; i < len(jobs); i++ {
		for j := i; j > 0 && jobs[j].CreatedAt > jobs[j-1].CreatedAt; j-- {
			jobs[j], jobs[j-1] = jobs[j-1], jobs[j]
		}
	}
}

// toDocumentDTO 文档实体转 DTO。
func toDocumentDTO(d *storage.Document) DocumentDTO {
	updatedAt := d.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = d.CreatedAt
	}
	return DocumentDTO{
		ID: d.ID, Name: d.Name, Mime: d.Mime, Status: d.Status, ChunkCount: d.ChunkCount,
		EmbeddingModel: d.EmbeddingModel, Error: d.Error, ErrorCode: d.ErrorCode, ErrorAction: d.ErrorAction,
		SizeBytes: d.SizeBytes, SourceState: d.SourceState, CreatedAt: d.CreatedAt.Format("2006-01-02 15:04"),
		UpdatedAt: updatedAt.Format("2006-01-02 15:04"),
	}
}
