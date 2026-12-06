package services

import (
	"context"
	"errors"
	"strings"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

// ConversationTaskDTO 是当前会话任务及其清单的持久视图。
type ConversationTaskDTO struct {
	ID             string             `json:"id"`
	ConversationID string             `json:"conversationId"`
	Title          string             `json:"title"`
	Source         string             `json:"source"`
	Status         string             `json:"status"`
	StopReason     string             `json:"stopReason"`
	Revision       int64              `json:"revision"`
	ActiveRunID    string             `json:"activeRunId"`
	LastRunID      string             `json:"lastRunId"`
	PlanID         string             `json:"planId"`
	GoalID         string             `json:"goalId"`
	WorkItems      []RunWorkItemDTO   `json:"workItems"`
	Operations     []TaskOperationDTO `json:"operations"`
}

// TaskOperationDTO 展示用于判断续作资格的实际操作记录。
type TaskOperationDTO struct {
	ID       string `json:"id"`
	RunID    string `json:"runId"`
	Tool     string `json:"tool"`
	Status   string `json:"status"`
	Scope    string `json:"scope"`
	Evidence string `json:"evidence"`
	RetryOf  string `json:"retryOf"`
}

// TaskContinueRequest 描述用户明确选定的任务和本轮执行配置。
type TaskContinueRequest struct {
	ConversationID   string `json:"conversationId"`
	TaskID           string `json:"taskId"`
	ExpectedRevision int64  `json:"expectedRevision"`
	RequestID        string `json:"requestId"`
	Content          string `json:"content"`
	ModelRef         string `json:"modelRef"`
	PresetID         string `json:"presetId"`
	ReasoningEffort  string `json:"reasoningEffort"`
	ApprovalMode     string `json:"approvalMode"`
}

// LegacyTaskContinueRequest 从明确选中的历史执行开始续作。
type LegacyTaskContinueRequest struct {
	ConversationID   string `json:"conversationId"`
	RunID            string `json:"runId"`
	ExpectedRevision int64  `json:"expectedRevision"`
	RequestID        string `json:"requestId"`
	Content          string `json:"content"`
	ModelRef         string `json:"modelRef"`
	PresetID         string `json:"presetId"`
	ReasoningEffort  string `json:"reasoningEffort"`
	ApprovalMode     string `json:"approvalMode"`
}

// TaskContinueResult 关联本轮消息，并标明幂等回读。
type TaskContinueResult struct {
	UserMessageID      string `json:"userMessageId"`
	AssistantMessageID string `json:"assistantMessageId"`
	RunID              string `json:"runId"`
	Existing           bool   `json:"existing"`
}

var (
	errTaskUnavailable = errors.New("当前实例未启用会话任务")
	errTaskSelection   = errors.New("请选择要继续的任务")
	errTaskReview      = errors.New("请提供操作的核验依据或确认重做的具体操作")
)

// ConfigureConversationTasks 装配会话任务的查询与操作入口。
func ConfigureConversationTasks(chat *ChatService, repo *storage.ConversationTaskRepo, bus *eventbus.Bus) {
	chat.taskRepo, chat.taskBus = repo, bus
}

// ListConversationTasks 返回当前会话的任务、清单和操作记录。
func (s *ChatService) ListConversationTasks(conversationID string) ([]ConversationTaskDTO, error) {
	if s.taskRepo == nil {
		return nil, errTaskUnavailable
	}
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if _, err := s.convRepo.Get(op.Context, conversationID); err != nil {
		return nil, err
	}
	tasks, err := s.taskRepo.List(op.Context, conversationID)
	if err != nil {
		return nil, err
	}
	out := make([]ConversationTaskDTO, 0, len(tasks))
	for i := range tasks {
		dto, err := s.taskDTO(op.Context, &tasks[i])
		if err != nil {
			return nil, err
		}
		out = append(out, *dto)
	}
	return out, nil
}

// ContinueTask 启动原会话任务的下一次执行。
func (s *ChatService) ContinueTask(input TaskContinueRequest) (*TaskContinueResult, error) {
	return s.continueTask(input, "")
}

// ContinueLegacyTask 仅从用户选中的历史执行建立可续作任务。
func (s *ChatService) ContinueLegacyTask(input LegacyTaskContinueRequest) (*TaskContinueResult, error) {
	return s.continueTask(TaskContinueRequest{
		ConversationID: input.ConversationID, RequestID: input.RequestID, ExpectedRevision: input.ExpectedRevision,
		Content: input.Content, ModelRef: input.ModelRef, PresetID: input.PresetID,
		ReasoningEffort: input.ReasoningEffort, ApprovalMode: input.ApprovalMode,
	}, input.RunID)
}

func (s *ChatService) continueTask(input TaskContinueRequest, legacyRunID string) (*TaskContinueResult, error) {
	continuation, err := taskContinuation(input.TaskID, legacyRunID, input.RequestID, input.ExpectedRevision)
	if err != nil {
		return nil, err
	}
	if s.taskRepo == nil {
		return nil, errTaskUnavailable
	}
	if strings.TrimSpace(input.Content) == "" {
		return nil, errEmptyContent
	}
	if err := s.requireNoActivePlan(context.Background(), input.ConversationID); err != nil {
		return nil, err
	}
	if continuation.TaskID != "" {
		task, err := s.taskRepo.Get(context.Background(), input.ConversationID, continuation.TaskID)
		if err != nil {
			return nil, err
		}
		if task.Source == storage.ConversationTaskSourcePlan || task.Source == storage.ConversationTaskSourceGoal {
			return nil, errors.New("请从原计划或目标入口继续")
		}
	}
	user, assistant, done, err := s.engine.RunWithOptions(context.Background(), input.ConversationID, input.Content, input.ModelRef, input.PresetID, agent.RunOptions{
		ReasoningEffort: input.ReasoningEffort, ApprovalMode: tools.PermissionMode(input.ApprovalMode), TaskContinuation: continuation,
	})
	if err != nil {
		return nil, err
	}
	return &TaskContinueResult{UserMessageID: user.ID, AssistantMessageID: assistant.ID, RunID: assistant.RunID, Existing: done == nil}, nil
}

func taskContinuation(taskID, legacyRunID, requestID string, revision int64) (*agent.RunTaskContinuation, error) {
	if (taskID == "") == (legacyRunID == "") || strings.TrimSpace(requestID) == "" || len(requestID) > 128 || revision < 0 {
		return nil, errTaskSelection
	}
	return &agent.RunTaskContinuation{TaskID: taskID, LegacyRunID: legacyRunID, RequestID: requestID, ExpectedRevision: revision}, nil
}

// ResolveTaskOperation 保存用户提交的核验结论，续作执行仍须单独发起。
func (s *ChatService) ResolveTaskOperation(conversationID, taskID, operationID string, expectedRevision int64, resolution, evidence string) (*ConversationTaskDTO, error) {
	if s.taskRepo == nil {
		return nil, errTaskUnavailable
	}
	evidence = strings.TrimSpace(evidence)
	if evidence == "" || len([]rune(evidence)) > 500 {
		return nil, errTaskReview
	}
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	task, err := s.taskRepo.ResolveOperation(op.Context, storage.ResolveTaskOperationInput{
		ConversationID: conversationID, TaskID: taskID, OperationID: operationID,
		Decision: resolution, Evidence: evidence, ExpectedRevision: expectedRevision,
	})
	if err != nil {
		return nil, err
	}
	s.publishTask(task)
	return s.taskDTO(op.Context, task)
}

// EndTask 结束整件会话任务，同时保留已有执行记录。
func (s *ChatService) EndTask(conversationID, taskID string, expectedRevision int64) (*ConversationTaskDTO, error) {
	if s.taskRepo == nil {
		return nil, errTaskUnavailable
	}
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	task, err := s.taskRepo.End(op.Context, conversationID, taskID, expectedRevision)
	if err != nil {
		return nil, err
	}
	s.publishTask(task)
	return s.taskDTO(op.Context, task)
}

// RecheckTaskWorkspace 复核任务依赖的原工作区及已保存结果。
func (s *ChatService) RecheckTaskWorkspace(conversationID, taskID string, expectedRevision int64) (*ConversationTaskDTO, error) {
	if s.taskRepo == nil {
		return nil, errTaskUnavailable
	}
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	task, err := s.engine.RecheckTaskWorkspace(op.Context, conversationID, taskID, expectedRevision)
	if err != nil {
		return nil, err
	}
	s.publishTask(task)
	return s.taskDTO(op.Context, task)
}

func (s *ChatService) taskDTO(ctx context.Context, task *storage.ConversationTask) (*ConversationTaskDTO, error) {
	view, err := s.taskRepo.GetView(ctx, task.ConversationID, task.ID)
	if err != nil {
		return nil, err
	}
	task, items, operations := view.Task, view.Items, view.Operations
	dto := &ConversationTaskDTO{
		ID: task.ID, ConversationID: task.ConversationID, Title: task.Title, Source: task.Source,
		Status: string(task.State), StopReason: string(task.StopReason), Revision: task.Revision,
		ActiveRunID: task.ActiveRunID, LastRunID: task.LatestRunID,
		WorkItems: make([]RunWorkItemDTO, 0, len(items)), Operations: make([]TaskOperationDTO, 0, len(operations)),
	}
	switch task.Source {
	case storage.ConversationTaskSourcePlan:
		dto.PlanID = task.SourceID
	case storage.ConversationTaskSourceGoal:
		dto.GoalID = task.SourceID
	}
	for _, item := range items {
		dto.WorkItems = append(dto.WorkItems, toRunWorkItemDTO(item))
	}
	for _, operation := range operations {
		dto.Operations = append(dto.Operations, TaskOperationDTO{
			ID: operation.ID, RunID: operation.RunID, Tool: operation.ToolName, Status: string(operation.Status),
			Scope: operation.Scope, Evidence: operation.Evidence, RetryOf: operation.RetryOf,
		})
	}
	return dto, nil
}

func (s *ChatService) publishTask(task *storage.ConversationTask) {
	if s.taskBus != nil {
		s.taskBus.Publish("chat:event", events.StreamEvent{
			Type: events.EventConversationTaskChanged, ConversationID: task.ConversationID, RunID: task.LatestRunID,
			Timestamp: time.Now().UnixMilli(), OmitDiagnostics: true,
			Payload: events.ConversationTaskChangedPayload{TaskID: task.ID, Revision: task.Revision},
		})
	}
}
