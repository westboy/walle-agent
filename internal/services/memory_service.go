package services

import (
	"context"

	"walle-agent/internal/memory"
)

// MemoryDTO 返回给前端的记忆条目。
type MemoryDTO struct {
	ID        string `json:"id"`
	Category  string `json:"category"`
	Content   string `json:"content"`
	Summary   string `json:"summary"`
	Source    string `json:"source"`
	Enabled   bool   `json:"enabled"`
	CreatedAt string `json:"createdAt"`
}

// MemoryService 记忆管理 API。
type MemoryService struct {
	mgr *memory.Manager
}

// NewMemoryService 创建 MemoryService。
func NewMemoryService(mgr *memory.Manager) *MemoryService {
	return &MemoryService{mgr: mgr}
}

// ListMemories 返回全部记忆（含停用）。
func (s *MemoryService) ListMemories() ([]MemoryDTO, error) {
	list, err := s.mgr.List(context.Background())
	if err != nil {
		return nil, err
	}
	out := make([]MemoryDTO, 0, len(list))
	for _, m := range list {
		out = append(out, MemoryDTO{
			ID: m.ID, Category: m.Category, Content: m.Content, Summary: m.Summary,
			Source: m.Source, Enabled: m.Enabled,
			CreatedAt: m.CreatedAt.Format("2006-01-02 15:04"),
		})
	}
	return out, nil
}

// DeleteMemory 删除记忆。
func (s *MemoryService) DeleteMemory(id string) error {
	return s.mgr.Delete(context.Background(), id)
}

// SetMemoryEnabled 启用/停用记忆。
func (s *MemoryService) SetMemoryEnabled(id string, enabled bool) error {
	return s.mgr.SetEnabled(context.Background(), id, enabled)
}
