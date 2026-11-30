// Package memory 实现跨会话个人记忆：
// 索引注入系统提示，save_memory/recall_memory 工具读写。
package memory

import (
	"context"
	"fmt"
	"strings"

	"walle-agent/internal/storage"
)

// Manager 记忆管理器。
type Manager struct {
	repo *storage.MemoryRepo
}

// NewManager 创建记忆管理器。
func NewManager(repo *storage.MemoryRepo) *Manager {
	return &Manager{repo: repo}
}

// IndexText 返回注入系统提示的记忆索引（category: summary 列表）。
func (m *Manager) IndexText(ctx context.Context) string {
	list, err := m.repo.ListEnabled(ctx)
	if err != nil || len(list) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("## 个人记忆\n以下是关于用户的长期记忆（类别: 摘要）。需要详情时用 recall_memory 检索：\n")
	for _, mem := range list {
		fmt.Fprintf(&sb, "- [%s] %s\n", mem.Category, mem.Summary)
	}
	return sb.String()
}

// Save 写入一条记忆（工具调用入口）。
func (m *Manager) Save(ctx context.Context, category, content, source string) (string, error) {
	category = strings.TrimSpace(category)
	content = strings.TrimSpace(content)
	if content == "" {
		return "", fmt.Errorf("记忆内容不能为空")
	}
	if category == "" {
		category = "fact"
	}
	mem := &storage.Memory{Category: category, Content: content, Source: source}
	if err := m.repo.Create(ctx, mem); err != nil {
		return "", err
	}
	return fmt.Sprintf("已记住（%s）：%s", category, content), nil
}

// Recall 按关键词检索记忆（工具调用入口）。
func (m *Manager) Recall(ctx context.Context, query string) (string, error) {
	if strings.TrimSpace(query) == "" {
		// 空查询返回全部启用记忆
		list, err := m.repo.ListEnabled(ctx)
		if err != nil {
			return "", err
		}
		return formatList(list), nil
	}
	list, err := m.repo.Search(ctx, query)
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		return "（没有相关记忆）", nil
	}
	return formatList(list), nil
}

// List 返回全部记忆（Service 层）。
func (m *Manager) List(ctx context.Context) ([]storage.Memory, error) {
	return m.repo.List(ctx)
}

// Delete 删除记忆。
func (m *Manager) Delete(ctx context.Context, id string) error {
	return m.repo.Delete(ctx, id)
}

// SetEnabled 启用/停用记忆。
func (m *Manager) SetEnabled(ctx context.Context, id string, enabled bool) error {
	return m.repo.SetEnabled(ctx, id, enabled)
}

func formatList(list []storage.Memory) string {
	var sb strings.Builder
	for _, mem := range list {
		fmt.Fprintf(&sb, "- [%s] %s\n", mem.Category, mem.Content)
	}
	return sb.String()
}
