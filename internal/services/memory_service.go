package services

import (
	"context"

	"walle-agent/internal/lifecycle"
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
	mgr       *memory.Manager
	lifecycle *lifecycle.Manager
}

// NewMemoryService 创建 MemoryService。
func NewMemoryService(mgr *memory.Manager, managers ...*lifecycle.Manager) *MemoryService {
	var manager *lifecycle.Manager
	if len(managers) > 0 {
		manager = managers[0]
	}
	return &MemoryService{mgr: mgr, lifecycle: manager}
}

// ListMemories 返回全部记忆（含停用）。
func (s *MemoryService) ListMemories() ([]MemoryDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	list, err := s.mgr.List(op.Context)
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
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	return s.mgr.Delete(op.Context, id)
}

// SetMemoryEnabled 启用/停用记忆。
func (s *MemoryService) SetMemoryEnabled(id string, enabled bool) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	return s.mgr.SetEnabled(op.Context, id, enabled)
}
