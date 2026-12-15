package services

import (
	"context"
	"time"

	"walle-agent/internal/artifact"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
)

// Artifact 产物 DTO：前后端数据结构。
type (
	// ArtifactDTO 产物列表项（面板列表展示）。
	ArtifactDTO struct {
		ID             string `json:"id"`
		ConversationID string `json:"conversationId"`
		RunID          string `json:"runId"`
		Title          string `json:"title"`
		Type           string `json:"type"`
		CurrentVersion int    `json:"currentVersion"`
		CreatedAt      string `json:"createdAt"`
	}
	// ArtifactVersionDTO 产物版本（版本下拉回切用）。
	ArtifactVersionDTO struct {
		Version   int    `json:"version"`
		Content   string `json:"content"`
		CreatedAt string `json:"createdAt"`
		RunID     string `json:"runId,omitempty"`
	}
	// ArtifactDetailDTO 产物详情：头记录 + 全部版本（编辑/预览用）。
	ArtifactDetailDTO struct {
		Artifact ArtifactDTO          `json:"artifact"`
		Versions []ArtifactVersionDTO `json:"versions"`
	}
)

// ArtifactService 产物面板 API（M5 T6）：列表/详情/新建/更新/版本/删除。
// 只做编排，业务规则（类型白名单、标题派生、版本递增）在 artifact.Manager。
type ArtifactService struct {
	mgr       *artifact.Manager
	msgRepo   *storage.MessageRepo
	lifecycle *lifecycle.Manager
}

// NewArtifactService 创建 ArtifactService。
func NewArtifactService(mgr *artifact.Manager, messageRepos ...*storage.MessageRepo) *ArtifactService {
	var messageRepo *storage.MessageRepo
	if len(messageRepos) > 0 {
		messageRepo = messageRepos[0]
	}
	return NewArtifactServiceWithLifecycle(mgr, messageRepo, nil)
}

// NewArtifactServiceWithLifecycle 创建带停机门控的 ArtifactService。
func NewArtifactServiceWithLifecycle(mgr *artifact.Manager, messageRepo *storage.MessageRepo, manager *lifecycle.Manager) *ArtifactService {
	return &ArtifactService{mgr: mgr, msgRepo: messageRepo, lifecycle: manager}
}

// ListByConversation 返回会话的全部产物（创建时间倒序）。
func (s *ArtifactService) ListByConversation(conversationID string) ([]ArtifactDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	list, err := s.mgr.List(op.Context, conversationID)
	if err != nil {
		return nil, err
	}
	out := make([]ArtifactDTO, 0, len(list))
	for i := range list {
		out = append(out, toArtifactDTO(&list[i]))
	}
	return out, nil
}

// GetDetail 返回会话范围内的产物与全部版本；不存在返回 storage.ErrNotFound。
func (s *ArtifactService) GetDetail(conversationID, id string) (*ArtifactDetailDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	a, err := s.authorizeArtifact(op.Context, conversationID, id)
	if err != nil {
		return nil, err
	}
	versions, err := s.mgr.Versions(op.Context, id)
	if err != nil {
		return nil, err
	}
	dto := toArtifactDTO(a)
	versionDTOs := make([]ArtifactVersionDTO, 0, len(versions))
	for i := range versions {
		dto, err := s.toArtifactVersionDTO(op.Context, conversationID, a, versions[i])
		if err != nil {
			return nil, err
		}
		versionDTOs = append(versionDTOs, dto)
	}
	return &ArtifactDetailDTO{Artifact: dto, Versions: versionDTOs}, nil
}

// SaveNew 新建产物（v1）。title 为空时取内容首行；type 见 artifact 类型白名单。
func (s *ArtifactService) SaveNew(conversationID, title, artifactType, content string) (*ArtifactDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	a, err := s.mgr.Create(op.Context, conversationID, "", artifactType, title, content)
	if err != nil {
		return nil, err
	}
	dto := toArtifactDTO(a)
	return &dto, nil
}

// UpdateContent 更新会话范围内的产物内容（生成新版本）；返回更新后的产物。
func (s *ArtifactService) UpdateContent(conversationID, artifactID, content string) (*ArtifactDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if _, err := s.authorizeArtifact(op.Context, conversationID, artifactID); err != nil {
		return nil, err
	}
	a, err := s.mgr.Update(op.Context, artifactID, content)
	if err != nil {
		return nil, err
	}
	dto := toArtifactDTO(a)
	return &dto, nil
}

// GetVersions 返回会话范围内的产物全部版本（按版本号升序）。
func (s *ArtifactService) GetVersions(conversationID, artifactID string) ([]ArtifactVersionDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	a, err := s.authorizeArtifact(op.Context, conversationID, artifactID)
	if err != nil {
		return nil, err
	}
	versions, err := s.mgr.Versions(op.Context, artifactID)
	if err != nil {
		return nil, err
	}
	out := make([]ArtifactVersionDTO, 0, len(versions))
	for i := range versions {
		dto, err := s.toArtifactVersionDTO(op.Context, conversationID, a, versions[i])
		if err != nil {
			return nil, err
		}
		out = append(out, dto)
	}
	return out, nil
}

// Delete 删除会话范围内的产物（级联版本）。
func (s *ArtifactService) Delete(conversationID, id string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	if _, err := s.authorizeArtifact(op.Context, conversationID, id); err != nil {
		return err
	}
	return s.mgr.Delete(op.Context, id)
}

func (s *ArtifactService) authorizeArtifact(ctx context.Context, conversationID, artifactID string) (*storage.Artifact, error) {
	if conversationID == "" || artifactID == "" {
		return nil, storage.ErrNotFound
	}
	a, err := s.mgr.Get(ctx, artifactID)
	if err != nil {
		return nil, err
	}
	if a.ConversationID == conversationID {
		return a, nil
	}
	if a.RunID != "" && s.msgRepo != nil {
		linked, err := s.msgRepo.HasRunReference(ctx, conversationID, a.RunID)
		if err == nil && linked {
			return a, nil
		}
	}
	return nil, storage.ErrNotFound
}

func (s *ArtifactService) toArtifactVersionDTO(ctx context.Context, conversationID string, artifact *storage.Artifact, version storage.ArtifactVersion) (ArtifactVersionDTO, error) {
	runID, err := s.mgr.RunIDForVersion(ctx, conversationID, artifact.ID, version.Version)
	if err != nil {
		return ArtifactVersionDTO{}, err
	}
	return ArtifactVersionDTO{
		Version: version.Version, Content: version.Content, RunID: runID,
		CreatedAt: version.CreatedAt.UTC().Format(time.RFC3339Nano),
	}, nil
}

// toArtifactDTO 产物实体转 DTO。
func toArtifactDTO(a *storage.Artifact) ArtifactDTO {
	return ArtifactDTO{
		ID:             a.ID,
		ConversationID: a.ConversationID,
		RunID:          a.RunID,
		Title:          a.Title,
		Type:           a.Type,
		CurrentVersion: a.CurrentVersion,
		CreatedAt:      a.CreatedAt.UTC().Format(time.RFC3339Nano),
	}
}
