// Package task 管理后台任务及周期、闲时和一次性调度。
package task

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"

	"go.uber.org/zap"
)

// Notifier 系统通知回调（main.go 注入 Wails 通知能力）。
type Notifier func(title, body string)

// TaskNotify 是任务完成事件的负载。
type TaskNotify struct {
	TaskID         string `json:"taskId"`
	ConversationID string `json:"conversationId"`
	RunID          string `json:"runId"`
	Type           string `json:"type"`
	Status         string `json:"status"`
	Summary        string `json:"summary"`
}

type scheduleTrigger struct {
	at   time.Time
	next *time.Time
}

// Manager 后台任务管理器：把 Agent Run 包装为可追踪的后台任务，
// 完成时落结果摘要并发系统通知。
type Manager struct {
	logger    *zap.Logger
	engine    *agent.Engine
	taskRepo  *storage.TaskRepo
	convRepo  *storage.ConversationRepo
	msgRepo   *storage.MessageRepo
	bus       *eventbus.Bus
	notify    Notifier
	lifecycle *lifecycle.Manager
	startMu   sync.Mutex // 使任务认领、Run 关联与取消/删除在同一进程中有序。
}

// NewManager 创建任务管理器。notify 为空时只发应用内事件。
func NewManager(engine *agent.Engine, taskRepo *storage.TaskRepo, convRepo *storage.ConversationRepo, msgRepo *storage.MessageRepo, bus *eventbus.Bus, logger *zap.Logger, notify Notifier, managers ...*lifecycle.Manager) *Manager {
	var manager *lifecycle.Manager
	if len(managers) > 0 {
		manager = managers[0]
	}
	return &Manager{logger: logger, engine: engine, taskRepo: taskRepo, convRepo: convRepo, msgRepo: msgRepo, bus: bus, notify: notify, lifecycle: manager}
}

func (m *Manager) begin(ctx context.Context) (*lifecycle.Operation, error) {
	if m.lifecycle == nil {
		return &lifecycle.Operation{Context: ctx, FinishContext: context.WithoutCancel(ctx)}, nil
	}
	return m.lifecycle.Begin(ctx)
}

// RunBackground 把一次提示词投递为后台任务（不阻塞对话）。
func (m *Manager) RunBackground(ctx context.Context, conversationID, prompt, modelRef, presetID string) (*storage.Task, error) {
	if strings.TrimSpace(prompt) == "" {
		return nil, fmt.Errorf("任务提示词不能为空")
	}
	op, err := m.begin(ctx)
	if err != nil {
		return nil, err
	}
	ctx = op.Context
	task := &storage.Task{
		Type:           storage.TaskBackground,
		Status:         storage.TaskRunning,
		ConversationID: conversationID,
		PresetID:       presetID,
		Prompt:         prompt,
	}
	if err := m.taskRepo.Create(ctx, task); err != nil {
		op.Done()
		return nil, err
	}

	go func() {
		defer op.Done()
		m.runTaskWithOperation(op, task.ID, modelRef, nil)
	}()
	return task, nil
}

// assistantText 只提取本次 Run 的消息，读取失败不会被当成无文本输出。
func (m *Manager) assistantText(ctx context.Context, messageID string) (string, error) {
	parts, err := m.msgRepo.ListParts(ctx, messageID)
	if err != nil {
		return "", fmt.Errorf("读取任务结果: %w", err)
	}
	var text strings.Builder
	for _, part := range parts {
		if part.Type == storage.PartText {
			text.WriteString(part.Content)
		}
	}
	return text.String(), nil
}

func (m *Manager) startRun(ctx context.Context, id, modelRef string, trigger *scheduleTrigger) (*storage.Task, *storage.Message, <-chan agent.RunResult, error) {
	m.startMu.Lock()
	defer m.startMu.Unlock()

	var task *storage.Task
	var err error
	if trigger != nil {
		task, err = m.taskRepo.ClaimScheduled(ctx, id, trigger.at, trigger.next)
	} else {
		task, err = m.taskRepo.Get(ctx, id)
	}
	if err != nil {
		return nil, nil, nil, err
	}
	if task.Status != storage.TaskRunning || task.RunID != "" {
		return nil, nil, nil, storage.ErrNotFound
	}
	if trigger != nil {
		conv, err := m.convRepo.Get(ctx, task.ConversationID)
		if err != nil {
			return task, nil, nil, fmt.Errorf("load scheduled conversation: %w", err)
		}
		modelRef = conv.ModelID
	}

	_, assistant, done, err := m.engine.RunBackgroundWithOptions(ctx, task.ConversationID, task.Prompt, modelRef, task.PresetID, agent.RunOptions{ScheduleTaskID: task.ID})
	if err != nil {
		return task, nil, nil, err
	}
	if err := m.taskRepo.AttachRun(context.WithoutCancel(ctx), task.ID, assistant.RunID); err != nil {
		m.engine.Cancel(assistant.RunID)
		return task, nil, nil, err
	}
	task.RunID = assistant.RunID
	return task, assistant, done, nil
}

// runTask 独立于界面请求等待结果，周期调度停止时以中断状态收尾。
func (m *Manager) runTask(ctx context.Context, id, modelRef string, trigger *scheduleTrigger) {
	op, err := m.begin(ctx)
	if err != nil {
		if !errors.Is(err, lifecycle.ErrStopping) {
			m.logger.Warn("task.start_failed", zap.String("task_id", id), zap.String("error_type", fmt.Sprintf("%T", err)))
		}
		return
	}
	defer op.Done()
	m.runTaskWithOperation(op, id, modelRef, trigger)
}

func (m *Manager) runTaskWithOperation(op *lifecycle.Operation, id, modelRef string, trigger *scheduleTrigger) {
	ctx := op.Context
	task, assistant, done, err := m.startRun(ctx, id, modelRef, trigger)
	finishCtx := op.FinishContext
	if err != nil {
		if task != nil {
			summary := "任务无法启动，请检查目标对话和模型配置"
			m.complete(finishCtx, task, storage.TaskError, summary)
		} else if !errors.Is(err, storage.ErrNotFound) && !errors.Is(err, context.Canceled) {
			m.logger.Warn("task.claim_failed", zap.String("task_id", id), zap.String("error_type", fmt.Sprintf("%T", err)))
		}
		return
	}

	var result agent.RunResult
	interrupted := false
	select {
	case result = <-done:
	case <-ctx.Done():
		interrupted = true
		m.engine.Cancel(assistant.RunID)
		result = <-done
	}

	status := storage.TaskDone
	summary := "任务完成（无文本输出）"
	if interrupted {
		status = storage.TaskError
		summary = "应用关闭，任务执行中断"
	} else {
		switch result.Status {
		case storage.StatusCancelled:
			status = storage.TaskCancelled
			summary = "任务执行已取消"
		case storage.StatusError:
			status = storage.TaskError
			summary = "任务执行失败，请查看对话中的错误信息"
		default:
			output, err := m.assistantText(finishCtx, assistant.ID)
			if err != nil {
				status = storage.TaskError
				summary = "任务结果读取失败，请打开任务来源查看详情。"
				if m.logger != nil {
					m.logger.Warn("task.result_read_failed", zap.String("task_id", task.ID), zap.String("run_id", task.RunID),
						zap.String("error", storage.DiagnosticErrorText(err)), zap.String("error_type", fmt.Sprintf("%T", err)))
				}
			} else if output != "" {
				summary = output
			}
		}
	}
	m.complete(finishCtx, task, status, truncate(summary, 500))
}

func (m *Manager) complete(ctx context.Context, task *storage.Task, status, summary string) {
	updated, err := m.taskRepo.CompleteRun(ctx, task.ID, task.RunID, status, summary)
	if err != nil {
		m.logger.Error("task.finalize_failed", zap.String("task_id", task.ID), zap.String("run_id", task.RunID), zap.String("error_type", fmt.Sprintf("%T", err)))
		return
	}
	if updated {
		m.notifyDone(task, status, summary)
	}
}

// notifyDone 发应用内事件 + 系统通知（可被调度器复用）。
func (m *Manager) notifyDone(task *storage.Task, status, summary string) {
	m.bus.Publish("chat:event", events.StreamEvent{
		ConversationID: task.ConversationID,
		RunID:          task.RunID,
		Type:           events.EventTaskNotify,
		Seq:            0,
		Payload: TaskNotify{
			TaskID: task.ID, ConversationID: task.ConversationID, RunID: task.RunID,
			Type: task.Type, Status: status, Summary: summary,
		},
		Timestamp: time.Now().UnixMilli(),
	})
	if m.notify != nil {
		title := "walle 任务完成"
		if status != storage.TaskDone {
			title = "walle 任务" + statusLabel(status)
		}
		m.notify(title, truncate(summary, 120))
	}
}

// Cancel 禁用调度并终止已认领的任务，避免与下一轮启动交错。
func (m *Manager) Cancel(ctx context.Context, taskID string) error {
	m.startMu.Lock()
	task, err := m.taskRepo.Cancel(ctx, taskID)
	if err == nil && task.Status == storage.TaskCancelled && task.RunID != "" {
		m.engine.Cancel(task.RunID)
	}
	m.startMu.Unlock()
	if errors.Is(err, storage.ErrNotFound) {
		_, err := m.taskRepo.Get(ctx, taskID) // 已结束的单次任务取消保持幂等。
		return err
	}
	if err != nil {
		return err
	}
	if task.Status == storage.TaskCancelled {
		m.notifyDone(task, task.Status, task.ResultSummary)
	}
	return nil
}

// Delete 删除任务并停止已经启动的 Run，使已登记的调度回调无法再次认领。
func (m *Manager) Delete(ctx context.Context, taskID string) error {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	task, err := m.taskRepo.Delete(ctx, taskID)
	if err != nil {
		return err
	}
	if task.Status == storage.TaskRunning && task.RunID != "" {
		m.engine.Cancel(task.RunID)
	}
	return nil
}

func statusLabel(status string) string {
	switch status {
	case storage.TaskError:
		return "失败"
	case storage.TaskCancelled:
		return "已取消"
	default:
		return "完成"
	}
}

func truncate(s string, n int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= n {
		return string(runes)
	}
	return string(runes[:n]) + "…"
}
