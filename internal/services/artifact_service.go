package services

import (
	"context"

	"walle-agent/internal/artifact"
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
	mgr *artifact.Manager
}

// NewArtifactService 创建 ArtifactService。
func NewArtifactService(mgr *artifact.Manager) *ArtifactService {
	return &ArtifactService{mgr: mgr}
}

// ListByConversation 返回会话的全部产物（创建时间倒序）。
func (s *ArtifactService) ListByConversation(conversationID string) ([]ArtifactDTO, error) {
	list, err := s.mgr.List(context.Background(), conversationID)
	if err != nil {
		return nil, err
	}
	out := make([]ArtifactDTO, 0, len(list))
	for i := range list {
		out = append(out, toArtifactDTO(&list[i]))
	}
	return out, nil
}

// GetDetail 返回产物与全部版本；不存在返回 storage.ErrNotFound。
func (s *ArtifactService) GetDetail(id string) (*ArtifactDetailDTO, error) {
	a, versions, err := s.mgr.Detail(context.Background(), id)
	if err != nil {
		return nil, err
	}
	dto := toArtifactDTO(a)
	versionDTOs := make([]ArtifactVersionDTO, 0, len(versions))
	for i := range versions {
		versionDTOs = append(versionDTOs, ArtifactVersionDTO{
			Version:   versions[i].Version,
			Content:   versions[i].Content,
			CreatedAt: versions[i].CreatedAt.Format("2006-01-02 15:04"),
		})
	}
	return &ArtifactDetailDTO{Artifact: dto, Versions: versionDTOs}, nil
}

// SaveNew 新建产物（v1）。title 为空时取内容首行；type 见 artifact 类型白名单。
func (s *ArtifactService) SaveNew(conversationID, title, artifactType, content string) (*ArtifactDTO, error) {
	a, err := s.mgr.Create(context.Background(), conversationID, "", artifactType, title, content)
	if err != nil {
		return nil, err
	}
	dto := toArtifactDTO(a)
	return &dto, nil
}

// UpdateContent 更新产物内容（生成新版本）；返回更新后的产物。
func (s *ArtifactService) UpdateContent(artifactID, content string) (*ArtifactDTO, error) {
	a, err := s.mgr.Update(context.Background(), artifactID, content)
	if err != nil {
		return nil, err
	}
	dto := toArtifactDTO(a)
	return &dto, nil
}

// GetVersions 返回产物的全部版本（按版本号升序）。
func (s *ArtifactService) GetVersions(artifactID string) ([]ArtifactVersionDTO, error) {
	_, versions, err := s.mgr.Detail(context.Background(), artifactID)
	if err != nil {
		return nil, err
	}
	out := make([]ArtifactVersionDTO, 0, len(versions))
	for i := range versions {
		out = append(out, ArtifactVersionDTO{
			Version:   versions[i].Version,
			Content:   versions[i].Content,
			CreatedAt: versions[i].CreatedAt.Format("2006-01-02 15:04"),
		})
	}
	return out, nil
}

// Delete 删除产物（级联版本）。
func (s *ArtifactService) Delete(id string) error {
	return s.mgr.Delete(context.Background(), id)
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
		CreatedAt:      a.CreatedAt.Format("2006-01-02 15:04"),
	}
}
