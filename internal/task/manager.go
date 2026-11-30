package task

import (
	"context"
	"fmt"
	"strings"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
)

// Notifier 系统通知回调（main.go 注入 Wails 通知能力）。
type Notifier func(title, body string)

// TaskNotify 是任务完成事件的负载。
type TaskNotify struct {
	TaskID  string `json:"taskId"`
	Type    string `json:"type"`
	Status  string `json:"status"`
	Summary string `json:"summary"`
}

// Manager 后台任务管理器：把 Agent Run 包装为可追踪的后台任务，
// 完成时落结果摘要并发系统通知。
type Manager struct {
	engine   *agent.Engine
	taskRepo *storage.TaskRepo
	convRepo *storage.ConversationRepo
	msgRepo  *storage.MessageRepo
	bus      *eventbus.Bus
	notify   Notifier
}

// NewManager 创建任务管理器。notify 为空时只发应用内事件。
func NewManager(engine *agent.Engine, taskRepo *storage.TaskRepo, convRepo *storage.ConversationRepo, msgRepo *storage.MessageRepo, bus *eventbus.Bus, notify Notifier) *Manager {
	return &Manager{engine: engine, taskRepo: taskRepo, convRepo: convRepo, msgRepo: msgRepo, bus: bus, notify: notify}
}

// RunBackground 把一次提示词投递为后台任务（不阻塞对话）。
func (m *Manager) RunBackground(ctx context.Context, conversationID, prompt, modelRef, presetID string) (*storage.Task, error) {
	if strings.TrimSpace(prompt) == "" {
		return nil, fmt.Errorf("任务提示词不能为空")
	}
	task := &storage.Task{
		Type:           storage.TaskBackground,
		Status:         storage.TaskRunning,
		ConversationID: conversationID,
		PresetID:       presetID,
		Prompt:         prompt,
	}
	if err := m.taskRepo.Create(ctx, task); err != nil {
		return nil, err
	}

	go m.runTask(task, conversationID, modelRef, presetID)
	return task, nil
}

// RunTask 执行一个已存在的任务记录（调度器触发用：不重复创建任务行）。
func (m *Manager) RunTask(task *storage.Task) {
	ctx := context.Background()
	conv, err := m.convRepoGet(ctx, task.ConversationID)
	if err != nil {
		m.taskRepo.Finish(ctx, task.ID, storage.TaskError, "目标会话不存在")
		return
	}
	m.runTask(task, task.ConversationID, conv.ModelID, task.PresetID)
}

// convRepoGet 查询目标会话（调度触发前校验）。
func (m *Manager) convRepoGet(ctx context.Context, id string) (*storage.Conversation, error) {
	return m.convRepo.Get(ctx, id)
}

// lastAssistantText 取会话最后一条助手消息的文本（任务摘要用）。
func (m *Manager) lastAssistantText(ctx context.Context, conversationID string) string {
	history, err := m.msgRepo.ListByConversation(ctx, conversationID)
	if err != nil {
		return ""
	}
	for i := len(history) - 1; i >= 0; i-- {
		msg := history[i]
		if msg.Message.Role != storage.RoleAssistant {
			continue
		}
		var sb strings.Builder
		for _, p := range msg.Parts {
			if p.Type == storage.PartText {
				sb.WriteString(p.Content)
			}
		}
		if sb.Len() > 0 {
			return sb.String()
		}
	}
	return ""
}

// runTask 执行任务并收尾（状态/摘要/通知）。
func (m *Manager) runTask(task *storage.Task, conversationID, modelRef, presetID string) {
	ctx := context.Background()
	if presetID == "" {
		presetID = task.PresetID
	}
	m.taskRepo.UpdateStatus(ctx, task.ID, storage.TaskRunning, "")

	_, _, done, err := m.engine.RunBackground(ctx, conversationID, task.Prompt, modelRef, presetID)
	if err != nil {
		m.taskRepo.Finish(ctx, task.ID, storage.TaskError, err.Error())
		m.notifyDone(task, storage.TaskError, err.Error())
		return
	}

	result := <-done
	status := storage.TaskDone
	summary := ""
	switch result.Status {
	case storage.StatusCancelled:
		status = storage.TaskCancelled
	case storage.StatusError:
		status = storage.TaskError
		summary = fmt.Sprintf("执行失败: %v", result.Err)
	}
	if summary == "" {
		summary = m.lastAssistantText(ctx, conversationID)
		if summary == "" {
			summary = "任务完成（无文本输出）"
		}
	}
	summary = truncate(summary, 500)
	m.taskRepo.Finish(ctx, task.ID, status, summary)
	m.notifyDone(task, status, summary)
}

// notifyDone 发应用内事件 + 系统通知（可被调度器复用）。
func (m *Manager) notifyDone(task *storage.Task, status, summary string) {
	m.bus.Publish("chat:event", events.StreamEvent{
		Type:      events.EventTaskNotify,
		Seq:       0,
		Payload:   TaskNotify{TaskID: task.ID, Type: task.Type, Status: status, Summary: summary},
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

// Cancel 取消任务：终止其 Run 并标记状态。
func (m *Manager) Cancel(ctx context.Context, taskID string) error {
	task, err := m.taskRepo.Get(ctx, taskID)
	if err != nil {
		return err
	}
	if task.RunID != "" {
		m.engine.Cancel(task.RunID)
	}
	if task.Status == storage.TaskRunning || task.Status == storage.TaskPending {
		return m.taskRepo.Finish(ctx, taskID, storage.TaskCancelled, "已被用户取消")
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
