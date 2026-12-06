// Package workitem 实现 Run 级 Agent 内部任务清单。
package workitem

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
)

const (
	maxSubjectRunes     = 200
	maxDescriptionRunes = 4000
	maxActiveFormRunes  = 200
)

var (
	ErrEmptySubject  = errors.New("工作项主题不能为空")
	ErrInvalidStatus = errors.New("工作项状态必须是 pending / in_progress / completed")
)

// CreateInput 创建工作项入参。
type CreateInput struct {
	Subject     string
	Description string
	ActiveForm  string
}

// UpdateInput 更新工作项入参；指针字段区分“未传”与“显式清空”。
type UpdateInput struct {
	Status      string
	Subject     *string
	Description *string
	ActiveForm  *string
}

// Manager 工作项领域管理器。
type Manager struct {
	repo *storage.WorkItemRepo
	bus  *eventbus.Bus
}

// NewManager 创建工作项管理器。
func NewManager(repo *storage.WorkItemRepo, bus *eventbus.Bus) *Manager {
	return &Manager{repo: repo, bus: bus}
}

// Create 在 Run 内创建工作项；conversationID 仅作为父级归属保存。
func (m *Manager) Create(ctx context.Context, conversationID, runID string, in CreateInput) (*storage.WorkItem, error) {
	if strings.TrimSpace(conversationID) == "" {
		return nil, errors.New("会话 ID 不能为空")
	}
	if strings.TrimSpace(runID) == "" {
		return nil, errors.New("Run ID 不能为空")
	}
	subject := strings.TrimSpace(in.Subject)
	if subject == "" {
		return nil, ErrEmptySubject
	}
	if err := validateText("主题", subject, maxSubjectRunes); err != nil {
		return nil, err
	}
	if err := validateText("描述", in.Description, maxDescriptionRunes); err != nil {
		return nil, err
	}
	if err := validateText("进行中显示文本", in.ActiveForm, maxActiveFormRunes); err != nil {
		return nil, err
	}
	item := &storage.WorkItem{
		ConversationID: conversationID,
		RunID:          runID,
		Subject:        subject,
		Description:    strings.TrimSpace(in.Description),
		ActiveForm:     strings.TrimSpace(in.ActiveForm),
		Status:         storage.WorkItemPending,
	}
	if err := m.repo.Create(ctx, item); err != nil {
		return nil, err
	}
	m.publishChange(item.ConversationID, item.RunID)
	return item, nil
}

// List 返回 Run 全部工作项。
func (m *Manager) List(ctx context.Context, runID string) ([]storage.WorkItem, error) {
	if strings.TrimSpace(runID) == "" {
		return nil, errors.New("Run ID 不能为空")
	}
	return m.repo.ListByRun(ctx, runID)
}

// Get 返回 Run 内指定工作项。
func (m *Manager) Get(ctx context.Context, runID, id string) (*storage.WorkItem, error) {
	if strings.TrimSpace(runID) == "" || strings.TrimSpace(id) == "" {
		return nil, errors.New("Run ID 和工作项 ID 不能为空")
	}
	return m.repo.GetInRun(ctx, runID, id)
}

// Update 更新 Run 内工作项字段与状态。
func (m *Manager) Update(ctx context.Context, runID, id string, in UpdateInput) (*storage.WorkItem, error) {
	if strings.TrimSpace(runID) == "" || strings.TrimSpace(id) == "" {
		return nil, errors.New("Run ID 和工作项 ID 不能为空")
	}
	if in.Status != "" && !validStatus(in.Status) {
		return nil, ErrInvalidStatus
	}
	changes := storage.WorkItemChanges{Status: in.Status}
	if in.Subject != nil {
		subject := strings.TrimSpace(*in.Subject)
		if subject == "" {
			return nil, ErrEmptySubject
		}
		if err := validateText("主题", subject, maxSubjectRunes); err != nil {
			return nil, err
		}
		changes.Subject = &subject
	}
	if in.Description != nil {
		if err := validateText("描述", *in.Description, maxDescriptionRunes); err != nil {
			return nil, err
		}
		description := strings.TrimSpace(*in.Description)
		changes.Description = &description
	}
	if in.ActiveForm != nil {
		if err := validateText("进行中显示文本", *in.ActiveForm, maxActiveFormRunes); err != nil {
			return nil, err
		}
		activeForm := strings.TrimSpace(*in.ActiveForm)
		changes.ActiveForm = &activeForm
	}
	item, err := m.repo.Update(ctx, runID, id, changes)
	if err != nil {
		return nil, err
	}
	m.publishChange(item.ConversationID, item.RunID)
	return item, nil
}

// Delete 删除 Run 内工作项。
func (m *Manager) Delete(ctx context.Context, runID, id string) error {
	if strings.TrimSpace(runID) == "" || strings.TrimSpace(id) == "" {
		return errors.New("Run ID 和工作项 ID 不能为空")
	}
	conversationID, err := m.repo.DeleteReturningConversation(ctx, runID, id)
	if err != nil {
		return err
	}
	m.publishChange(conversationID, runID)
	return nil
}

func (m *Manager) publishChange(conversationID, runID string) {
	if m.bus != nil {
		m.bus.Publish("chat:event", events.StreamEvent{
			ConversationID: conversationID, RunID: runID,
			Type: events.EventWorkItemsChanged, Timestamp: time.Now().UnixMilli(),
		})
	}
}

func validStatus(status string) bool {
	return status == storage.WorkItemPending || status == storage.WorkItemInProgress || status == storage.WorkItemCompleted
}

func validateText(name, value string, maxRunes int) error {
	if utf8.RuneCountInString(value) > maxRunes {
		return fmt.Errorf("%s长度不能超过 %d 字", name, maxRunes)
	}
	return nil
}
