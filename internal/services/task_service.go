package services

import (
	"context"
	"fmt"
	"time"

	"walle-agent/internal/storage"
	"walle-agent/internal/task"
)

// TaskDTO 返回给前端的任务信息。
type TaskDTO struct {
	ID             string  `json:"id"`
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
}

// NewTaskService 创建 TaskService。
func NewTaskService(manager *task.Manager, scheduler *task.Scheduler, taskRepo *storage.TaskRepo) *TaskService {
	return &TaskService{manager: manager, scheduler: scheduler, taskRepo: taskRepo}
}

// ListTasks 返回任务列表；typeFilter 为空返回全部。
func (s *TaskService) ListTasks(typeFilter string) ([]TaskDTO, error) {
	tasks, err := s.taskRepo.List(context.Background(), typeFilter)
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
	if err := s.manager.Cancel(context.Background(), taskID); err != nil {
		return err
	}
	s.scheduler.Remove(taskID)
	return nil
}

// RunBackgroundNow 立即把一段提示词投递为后台任务。
func (s *TaskService) RunBackgroundNow(conversationID, prompt, modelRef, presetID string) (*TaskDTO, error) {
	t, err := s.manager.RunBackground(context.Background(), conversationID, prompt, modelRef, presetID)
	if err != nil {
		return nil, err
	}
	dto := toTaskDTO(t)
	return &dto, nil
}

func toTaskDTO(t *storage.Task) TaskDTO {
	dto := TaskDTO{
		ID:             t.ID,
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
	t, err := s.scheduler.AddCronTask(context.Background(), conversationID, prompt, cronExpr, presetID)
	if err != nil {
		return nil, err
	}
	dto := toTaskDTO(t)
	return &dto, nil
}

// CreateOnceTask 创建一次性任务（runAt 为 RFC3339 时间）。
func (s *TaskService) CreateOnceTask(conversationID, prompt, runAt, presetID string) (*TaskDTO, error) {
	at, err := time.Parse(time.RFC3339, runAt)
	if err != nil {
		return nil, fmt.Errorf("时间格式无效，需 RFC3339: %w", err)
	}
	t, err := s.scheduler.AddOnceTask(context.Background(), conversationID, prompt, at, presetID)
	if err != nil {
		return nil, err
	}
	dto := toTaskDTO(t)
	return &dto, nil
}

// CreateIdleTask 创建闲时任务。
func (s *TaskService) CreateIdleTask(conversationID, prompt, presetID string) (*TaskDTO, error) {
	t, err := s.scheduler.AddIdleTask(context.Background(), conversationID, prompt, presetID)
	if err != nil {
		return nil, err
	}
	dto := toTaskDTO(t)
	return &dto, nil
}

// DeleteTask 删除任务并注销相应调度回调。
func (s *TaskService) DeleteTask(taskID string) error {
	if err := s.manager.Delete(context.Background(), taskID); err != nil {
		return err
	}
	s.scheduler.Remove(taskID)
	return nil
}
