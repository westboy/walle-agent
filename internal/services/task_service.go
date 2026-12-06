package services

import (
	"context"
	"fmt"
	"time"

	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
	"walle-agent/internal/task"
)

// TaskDTO 返回给前端的任务信息。
type TaskDTO struct {
	ID             string  `json:"id"`
	ConversationID string  `json:"conversationId"`
	Type           string  `json:"type"`
	Status         string  `json:"status"`
	RunID          string  `json:"runId"`
	PresetID       string  `json:"presetId"`
	Prompt         string  `json:"prompt"`
	ScheduleCron   string  `json:"scheduleCron"`
	ScheduleActive bool    `json:"scheduleActive"`
	IdleOnly       bool    `json:"idleOnly"`
	ResultSummary  string  `json:"resultSummary"`
	NextRunAt      *string `json:"nextRunAt"`
	CreatedAt      string  `json:"createdAt"`
	FinishedAt     *string `json:"finishedAt"`
}

// TaskService 任务中心 API。
type TaskService struct {
	manager   *task.Manager
	scheduler *task.Scheduler
	taskRepo  *storage.TaskRepo
	lifecycle *lifecycle.Manager
}

// NewTaskService 创建 TaskService。
func NewTaskService(manager *task.Manager, scheduler *task.Scheduler, taskRepo *storage.TaskRepo, managers ...*lifecycle.Manager) *TaskService {
	var lifecycleManager *lifecycle.Manager
	if len(managers) > 0 {
		lifecycleManager = managers[0]
	}
	return &TaskService{manager: manager, scheduler: scheduler, taskRepo: taskRepo, lifecycle: lifecycleManager}
}

// ListTasks 返回任务列表；typeFilter 为空返回全部。
func (s *TaskService) ListTasks(typeFilter string) ([]TaskDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	tasks, err := s.taskRepo.List(op.Context, typeFilter)
	if err != nil {
		return nil, err
	}
	out := make([]TaskDTO, 0, len(tasks))
	for i := range tasks {
		out = append(out, toTaskDTO(&tasks[i]))
	}
	return out, nil
}

// CancelTask 取消任务。
func (s *TaskService) CancelTask(taskID string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	if err := s.manager.Cancel(op.Context, taskID); err != nil {
		return err
	}
	s.scheduler.Remove(taskID)
	return nil
}

// RunBackgroundNow 立即把一段提示词投递为后台任务。
func (s *TaskService) RunBackgroundNow(conversationID, prompt, modelRef, presetID string) (*TaskDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	t, err := s.manager.RunBackground(op.Context, conversationID, prompt, modelRef, presetID)
	if err != nil {
		return nil, err
	}
	dto := toTaskDTO(t)
	return &dto, nil
}

func toTaskDTO(t *storage.Task) TaskDTO {
	dto := TaskDTO{
		ID:             t.ID,
		ConversationID: t.ConversationID,
		Type:           t.Type,
		Status:         t.Status,
		RunID:          t.RunID,
		PresetID:       t.PresetID,
		Prompt:         t.Prompt,
		ScheduleCron:   t.ScheduleCron,
		ScheduleActive: t.ScheduleActive,
		IdleOnly:       t.IdleOnly,
		ResultSummary:  t.ResultSummary,
		CreatedAt:      t.CreatedAt.Format("2006-01-02 15:04"),
	}
	if t.NextRunAt != nil {
		v := t.NextRunAt.Format("2006-01-02 15:04")
		dto.NextRunAt = &v
	}
	if t.FinishedAt != nil {
		v := t.FinishedAt.Format("2006-01-02 15:04")
		dto.FinishedAt = &v
	}
	return dto
}

// CreateCronTask 创建 cron 定时任务。
func (s *TaskService) CreateCronTask(conversationID, prompt, cronExpr, presetID string) (*TaskDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	t, err := s.scheduler.AddCronTask(op.Context, conversationID, prompt, cronExpr, presetID)
	if err != nil {
		return nil, err
	}
	dto := toTaskDTO(t)
	return &dto, nil
}

// CreateOnceTask 创建一次性任务（runAt 为 RFC3339 时间）。
func (s *TaskService) CreateOnceTask(conversationID, prompt, runAt, presetID string) (*TaskDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	at, err := time.Parse(time.RFC3339, runAt)
	if err != nil {
		return nil, fmt.Errorf("时间格式无效，需 RFC3339: %w", err)
	}
	t, err := s.scheduler.AddOnceTask(op.Context, conversationID, prompt, at, presetID)
	if err != nil {
		return nil, err
	}
	dto := toTaskDTO(t)
	return &dto, nil
}

// CreateIdleTask 创建闲时任务。
func (s *TaskService) CreateIdleTask(conversationID, prompt, presetID string) (*TaskDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	t, err := s.scheduler.AddIdleTask(op.Context, conversationID, prompt, presetID)
	if err != nil {
		return nil, err
	}
	dto := toTaskDTO(t)
	return &dto, nil
}

// DeleteTask 删除任务并注销相应调度回调。
func (s *TaskService) DeleteTask(taskID string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	if err := s.manager.Delete(op.Context, taskID); err != nil {
		return err
	}
	s.scheduler.Remove(taskID)
	return nil
}
