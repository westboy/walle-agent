// Package workitem 管理已认领执行的任务清单及业务证据。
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
		return nil, errors.New("对话 ID 不能为空")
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
	if err := m.repo.CreateForExecution(ctx, item); err != nil {
		return nil, err
	}
	m.publishChange(item)
	return item, nil
}

// ReviewOperationsForRun 返回当前 Run 的操作阻塞与同键熔断决策。
func (m *Manager) ReviewOperationsForRun(ctx context.Context, conversationID, runID string) (storage.TaskOperationReviewDecision, error) {
	return m.repo.ReviewOperationsForRun(ctx, conversationID, runID)
}

// List 返回 Run 全部工作项。
func (m *Manager) List(ctx context.Context, runID string) ([]storage.WorkItem, error) {
	if strings.TrimSpace(runID) == "" {
		return nil, errors.New("Run ID 不能为空")
	}
	return m.repo.ListForExecution(ctx, runID)
}

// Get 返回 Run 内指定工作项。
func (m *Manager) Get(ctx context.Context, runID, id string) (*storage.WorkItem, error) {
	if strings.TrimSpace(runID) == "" || strings.TrimSpace(id) == "" {
		return nil, errors.New("Run ID 和工作项 ID 不能为空")
	}
	return m.repo.GetForExecution(ctx, runID, id)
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
	item, err := m.repo.UpdateForExecution(ctx, runID, id, changes)
	if err != nil {
		return nil, err
	}
	m.publishChange(item)
	return item, nil
}

// Delete 删除 Run 内工作项。
func (m *Manager) Delete(ctx context.Context, runID, id string) error {
	if strings.TrimSpace(runID) == "" || strings.TrimSpace(id) == "" {
		return errors.New("Run ID 和工作项 ID 不能为空")
	}
	item, err := m.repo.DeleteForExecution(ctx, runID, id)
	if err != nil {
		return err
	}
	m.publishChange(item)
	return nil
}

func (m *Manager) publishChange(item *storage.WorkItem) {
	if m.bus != nil {
		m.bus.Publish("chat:event", events.StreamEvent{
			ConversationID: item.ConversationID, RunID: item.RunID,
			Type: events.EventWorkItemsChanged, Timestamp: time.Now().UnixMilli(),
		})
		if item.TaskID != "" {
			m.publishTaskChange(item.ConversationID, item.RunID, item.TaskID, item.Revision)
		}
	}
}

func (m *Manager) publishTaskChange(conversationID, runID, taskID string, revision int64) {
	if m.bus != nil {
		m.bus.Publish("chat:event", events.StreamEvent{
			ConversationID: conversationID, RunID: runID, Type: events.EventConversationTaskChanged,
			Timestamp: time.Now().UnixMilli(), Payload: events.ConversationTaskChangedPayload{TaskID: taskID, Revision: revision},
		})
	}
}

// BeginOperation records a tool's effect boundary before execution.
func (m *Manager) ListConversationTasks(ctx context.Context, conversationID string, includeCompleted ...bool) ([]storage.ConversationTask, error) {
	if m == nil || m.repo == nil {
		return nil, fmt.Errorf("workitem repository is required")
	}
	return m.repo.ConversationTasks().List(ctx, conversationID, includeCompleted...)
}

func (m *Manager) GetConversationTaskView(ctx context.Context, conversationID, taskID string) (*storage.ConversationTaskView, error) {
	if m == nil || m.repo == nil {
		return nil, fmt.Errorf("workitem repository is required")
	}
	return m.repo.ConversationTasks().GetView(ctx, conversationID, taskID)
}

func (m *Manager) ListConversationTaskOperations(ctx context.Context, conversationID, taskID string) ([]storage.TaskOperation, error) {
	if m == nil || m.repo == nil {
		return nil, fmt.Errorf("workitem repository is required")
	}
	return m.repo.ConversationTasks().ListOperations(ctx, conversationID, taskID)
}

func (m *Manager) BeginOperation(ctx context.Context, input storage.TaskOperationInput) (*storage.TaskOperation, error) {
	operation, err := m.repo.BeginOperation(ctx, input)
	if err == nil {
		m.publishOperationChange(ctx, input.ConversationID, input.RunID)
	}
	return operation, err
}

// FinishOperation persists the actual result or records that its effect requires review.
func (m *Manager) FinishOperation(ctx context.Context, input storage.FinishTaskOperationInput) error {
	err := m.repo.FinishOperation(ctx, input)
	if err == nil {
		m.publishOperationChange(ctx, input.ConversationID, input.RunID)
	}
	return err
}

func (m *Manager) publishOperationChange(ctx context.Context, conversationID, runID string) {
	if m.bus == nil {
		return
	}
	task, err := m.repo.TaskForActiveExecution(ctx, conversationID, runID)
	if err == nil {
		m.publishTaskChange(conversationID, runID, task.ID, task.Revision)
	}
}

// ResumeFacts returns the persisted bounded context for the exact admitted Run.
func (m *Manager) ResumeFacts(ctx context.Context, conversationID, runID string) (*storage.TaskResumeFacts, error) {
	return m.repo.ResumeFacts(ctx, conversationID, runID)
}

// Complete records an explicit completion candidate after the domain rules accept it.
func (m *Manager) Complete(ctx context.Context, conversationID, runID string, input storage.TaskCompletionInput) (*storage.TaskCompletion, error) {
	completion, err := m.repo.RecordCompletion(ctx, conversationID, runID, input)
	if err == nil {
		if task, taskErr := m.repo.TaskForActiveExecution(ctx, conversationID, runID); taskErr == nil {
			m.publishTaskChange(conversationID, runID, task.ID, task.Revision)
		}
	}
	return completion, err
}

// SetApprovalWaiting changes the persisted phase of an existing task and emits its revision.
func (m *Manager) SetApprovalWaiting(ctx context.Context, conversationID, runID string, waiting bool) error {
	task, err := m.repo.SetApprovalWaiting(ctx, conversationID, runID, waiting)
	if err == nil && task != nil {
		m.publishTaskChange(conversationID, runID, task.ID, task.Revision)
	}
	return err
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
