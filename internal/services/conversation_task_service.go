package services

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workitem"
)

// TaskProgressDTO 是任务清单的可计数进度。
type TaskProgressDTO struct {
	Total       int `json:"total"`
	Completed   int `json:"completed"`
	InProgress  int `json:"inProgress"`
	Pending     int `json:"pending"`
	NeedsReview int `json:"needsReview"`
}

// TaskAttemptDTO 是任务最近一次实际执行的持久摘要。
type TaskAttemptDTO struct {
	RunID         string `json:"runId"`
	Status        string `json:"status"`
	StopReason    string `json:"stopReason"`
	FailureCode   string `json:"failureCode"`
	FailurePhase  string `json:"failurePhase"`
	FailureReason string `json:"failureReason"`
	FinishedAt    string `json:"finishedAt,omitempty"`
}

// TaskRecoveryDTO 是领域层计算的恢复情境与允许动作。
type TaskRecoveryDTO struct {
	Kind             string   `json:"kind"`
	ReasonCode       string   `json:"reasonCode"`
	PrimaryAction    string   `json:"primaryAction"`
	SecondaryActions []string `json:"secondaryActions"`
	AllowedActions   []string `json:"allowedActions"`
}

// TaskWorkspaceChangeDTO 描述任务恢复时吸收的工作区变化。
type TaskWorkspaceChangeDTO struct {
	Kind string `json:"kind"`
	Path string `json:"path,omitempty"`
}

// TaskWorkspaceNoticeDTO 是最近一次工作区恢复的持久通知。
type TaskWorkspaceNoticeDTO struct {
	Summary      string                   `json:"summary"`
	ReconciledAt string                   `json:"reconciledAt"`
	Changes      []TaskWorkspaceChangeDTO `json:"changes"`
}

// ConversationTaskDTO 是当前会话任务及其清单的持久视图。
type ConversationTaskDTO struct {
	ID                 string                  `json:"id"`
	ConversationID     string                  `json:"conversationId"`
	Title              string                  `json:"title"`
	Objective          string                  `json:"objective"`
	CompletionCriteria string                  `json:"completionCriteria"`
	Source             string                  `json:"source"`
	Status             string                  `json:"status"`
	StopReason         string                  `json:"stopReason"`
	Revision           int64                   `json:"revision"`
	ActiveRunID        string                  `json:"activeRunId"`
	LastRunID          string                  `json:"lastRunId"`
	PlanID             string                  `json:"planId"`
	GoalID             string                  `json:"goalId"`
	CheckpointSummary  string                  `json:"checkpointSummary"`
	WorkspaceNotice    *TaskWorkspaceNoticeDTO `json:"workspaceNotice,omitempty"`
	Progress           TaskProgressDTO         `json:"progress"`
	LastAttempt        *TaskAttemptDTO         `json:"lastAttempt,omitempty"`
	Recovery           TaskRecoveryDTO         `json:"recovery"`
	WorkItems          []RunWorkItemDTO        `json:"workItems"`
	Operations         []TaskOperationDTO      `json:"operations"`
}

// TaskOperationDTO 展示用于判断续作资格的实际操作记录。
type TaskOperationDTO struct {
	ID                   string                      `json:"id"`
	RunID                string                      `json:"runId"`
	Tool                 string                      `json:"tool"`
	Status               string                      `json:"status"`
	Scope                string                      `json:"scope"`
	Evidence             string                      `json:"evidence"`
	RetryOf              string                      `json:"retryOf"`
	AcceptedFailure      bool                        `json:"acceptedFailure"`
	Superseded           bool                        `json:"superseded"`
	EvidenceStale        bool                        `json:"evidenceStale"`
	ResultSummary        string                      `json:"resultSummary,omitempty"`
	ReviewRequired       bool                        `json:"reviewRequired"`
	ReviewActions        []string                    `json:"reviewActions,omitempty"`
	ConflictVersion      string                      `json:"conflictVersion,omitempty"`
	AwaitingVerification bool                        `json:"awaitingVerification"`
	Settlement           *TaskOperationSettlementDTO `json:"settlement,omitempty"`
}

// TaskOperationSettlementDTO 仅暴露已提交替代关系的受限引用。
type TaskOperationSettlementDTO struct {
	ReasonCode                string `json:"reasonCode"`
	ReplacementOperationID    string `json:"replacementOperationId"`
	ReplacementResultRevision int64  `json:"replacementResultRevision"`
}

// TaskContinueRequest 描述用户明确选定的任务和本轮执行配置。
type TaskContinueRequest struct {
	ConversationID   string   `json:"conversationId"`
	TaskID           string   `json:"taskId"`
	ExpectedRevision int64    `json:"expectedRevision"`
	RequestID        string   `json:"requestId"`
	Content          string   `json:"content"`
	ModelRef         string   `json:"modelRef"`
	PresetID         string   `json:"presetId"`
	ReasoningEffort  string   `json:"reasoningEffort"`
	ApprovalMode     string   `json:"approvalMode"`
	AttachmentIDs    []string `json:"attachmentIds,omitempty"`
	Action           string   `json:"action,omitempty"`
}

// LegacyTaskContinueRequest 从明确选中的历史执行开始续作。
type LegacyTaskContinueRequest struct {
	ConversationID   string   `json:"conversationId"`
	RunID            string   `json:"runId"`
	ExpectedRevision int64    `json:"expectedRevision"`
	RequestID        string   `json:"requestId"`
	Content          string   `json:"content"`
	ModelRef         string   `json:"modelRef"`
	PresetID         string   `json:"presetId"`
	ReasoningEffort  string   `json:"reasoningEffort"`
	ApprovalMode     string   `json:"approvalMode"`
	AttachmentIDs    []string `json:"attachmentIds,omitempty"`
}

// TaskContinueResult 关联本轮消息，并标明幂等回读。
type TaskContinueResult struct {
	UserMessageID      string `json:"userMessageId"`
	AssistantMessageID string `json:"assistantMessageId"`
	RunID              string `json:"runId"`
	Existing           bool   `json:"existing"`
}

var (
	errTaskUnavailable = errors.New("当前实例未启用对话任务")
	errTaskSelection   = errors.New("请选择要继续的任务")
	errTaskReview      = errors.New("处理结论无效或补充说明过长")
)

// ConfigureConversationTasks 装配会话任务的查询与操作入口。
func ConfigureConversationTasks(chat *ChatService, repo *storage.ConversationTaskRepo, bus *eventbus.Bus, runRepos ...*storage.RunRepo) {
	chat.taskRepo, chat.taskBus = repo, bus
	if len(runRepos) > 0 {
		chat.runRepo = runRepos[0]
	}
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
		ReasoningEffort: input.ReasoningEffort, ApprovalMode: input.ApprovalMode, AttachmentIDs: input.AttachmentIDs,
	}, input.RunID)
}

func (s *ChatService) continueTask(input TaskContinueRequest, legacyRunID string) (*TaskContinueResult, error) {
	if input.Action != "" && input.Action != storage.TaskContinuationActionContinue && input.Action != storage.TaskContinuationActionSupplement {
		return nil, errTaskSelection
	}
	continuation, err := taskContinuation(input.TaskID, legacyRunID, input.RequestID, input.Action, input.ExpectedRevision, input.AttachmentIDs)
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
	user, assistant, done, err := s.runDesktop(context.Background(), input.ConversationID, input.Content, input.ModelRef, input.PresetID, agent.RunOptions{
		ReasoningEffort: input.ReasoningEffort, ApprovalMode: tools.PermissionMode(input.ApprovalMode), TaskContinuation: continuation,
		AttachmentIDs: append([]string(nil), input.AttachmentIDs...),
	})
	if err != nil {
		return nil, err
	}
	s.publishTaskForRun(input.ConversationID, assistant.RunID)
	return &TaskContinueResult{UserMessageID: user.ID, AssistantMessageID: assistant.ID, RunID: assistant.RunID, Existing: done == nil}, nil
}

func (s *ChatService) publishTaskForRun(conversationID, runID string) {
	if s.taskRepo == nil || runID == "" {
		return
	}
	task, err := s.taskRepo.GetByRun(context.Background(), conversationID, runID)
	if err == nil {
		s.publishTask(task)
	}
}

func taskContinuation(taskID, legacyRunID, requestID, action string, revision int64, attachmentIDs ...[]string) (*agent.RunTaskContinuation, error) {
	if (taskID == "") == (legacyRunID == "") || strings.TrimSpace(requestID) == "" || len(requestID) > 128 || revision < 0 ||
		(action != "" && action != storage.TaskContinuationActionContinue && action != storage.TaskContinuationActionSupplement) {
		return nil, errTaskSelection
	}
	var attachments []string
	if len(attachmentIDs) > 0 {
		attachments = append([]string(nil), attachmentIDs[0]...)
	}
	return &agent.RunTaskContinuation{TaskID: taskID, LegacyRunID: legacyRunID, RequestID: requestID, ExpectedRevision: revision, Action: action, AttachmentIDs: attachments}, nil
}

// ResolveTaskOperation 保存用户提交的确认结论，续作执行仍须单独发起。
func (s *ChatService) ResolveTaskOperation(conversationID, taskID, operationID string, expectedRevision int64, resolution, evidence string) (*ConversationTaskDTO, error) {
	if s.taskRepo == nil {
		return nil, errTaskUnavailable
	}
	evidence = strings.TrimSpace(evidence)
	if len([]rune(evidence)) > 500 {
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

// RetryTaskFinalization 只重试保存原 Run 的终态，不重新执行模型或工具。
func (s *ChatService) RetryTaskFinalization(conversationID, taskID string, expectedRevision int64) (*ConversationTaskDTO, error) {
	if s.taskRepo == nil {
		return nil, errTaskUnavailable
	}
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	task, err := s.engine.RetryTaskFinalization(op.Context, conversationID, taskID, expectedRevision)
	if err != nil {
		return nil, err
	}
	s.publishTask(task)
	return s.taskDTO(op.Context, task)
}

func projectConversationTaskRecovery(task *storage.ConversationTask, items []storage.WorkItem, operations []storage.TaskOperation, lastRun *storage.Run, review *storage.TaskOperationReviewDecision) workitem.RecoveryProjection {
	if review != nil && (lastRun == nil || lastRun.ID != task.LatestRunID) {
		review = nil
	}
	return workitem.ProjectRecoveryWithReview(task, items, operations, lastRun, review)
}

func (s *ChatService) taskDTO(ctx context.Context, task *storage.ConversationTask) (*ConversationTaskDTO, error) {
	view, review, err := s.taskRepo.GetViewWithReview(ctx, task.ConversationID, task.ID)
	if err != nil {
		return nil, err
	}
	task, items, operations := view.Task, view.Items, view.Operations
	dto := &ConversationTaskDTO{
		ID: task.ID, ConversationID: task.ConversationID, Title: task.Title,
		Objective: task.Objective, CompletionCriteria: task.CompletionCriteria, Source: task.Source,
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
	var lastRun *storage.Run
	if s.runRepo != nil && task.LatestRunID != "" {
		lastRun, err = s.runRepo.Get(ctx, task.LatestRunID)
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return nil, err
		}
		if errors.Is(err, storage.ErrNotFound) {
			lastRun = nil
		}
		if lastRun != nil {
			finalization, finalizationErr := s.runRepo.GetFinalization(ctx, task.ConversationID, task.LatestRunID)
			// 仅真正发生过同步失败（failure_code 非空）的暂存意图才投影 retry_finalization；
			// 正常 SaveFinalization→Finish 窗口（failure_code=''）不冒充终态保存失败。
			if finalizationErr == nil && finalization.FailureCode != "" {
				projected := *lastRun
				projected.FinalizationPending = true
				projected.FinalizationFailureCode = finalization.FailureCode
				projected.FailureCode = string(projected.FinalizationFailureCode)
				projected.FailurePhase = "run.finish"
				projected.FailureReason = "终态保存失败，等待重试同步"
				projected.StopReason = storage.RunStopTemporaryFailure
				lastRun = &projected
			} else if !errors.Is(finalizationErr, storage.ErrNotFound) {
				return nil, finalizationErr
			}
		}
	}
	if lastRun != nil {
		finishedAt := ""
		if lastRun.FinishedAt != nil {
			finishedAt = lastRun.FinishedAt.Format(time.RFC3339Nano)
		}
		dto.LastAttempt = &TaskAttemptDTO{
			RunID: lastRun.ID, Status: lastRun.Status, StopReason: string(lastRun.StopReason),
			FailureCode: lastRun.FailureCode, FailurePhase: lastRun.FailurePhase,
			FailureReason: lastRun.FailureReason, FinishedAt: finishedAt,
		}
	}
	if task.CheckpointID != "" {
		checkpoint, err := s.taskRepo.GetCheckpoint(ctx, task.ConversationID, task.ID, task.CheckpointID)
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return nil, err
		}
		if err == nil && checkpoint != nil {
			dto.CheckpointSummary = checkpoint.Summary
		}
	}
	if task.LatestRunID != "" {
		reconciliation, err := s.taskRepo.GetLatestWorkspaceReconciliationForRun(ctx, task.ConversationID, task.ID, task.LatestRunID)
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return nil, err
		}
		if err == nil {
			checkpoint, err := s.taskRepo.GetCheckpoint(ctx, task.ConversationID, task.ID, reconciliation.CheckpointID)
			if err != nil && !errors.Is(err, storage.ErrNotFound) {
				return nil, err
			}
			if checkpoint != nil {
				notice := &TaskWorkspaceNoticeDTO{Summary: checkpoint.Summary, ReconciledAt: reconciliation.CreatedAt.Format(time.RFC3339Nano), Changes: []TaskWorkspaceChangeDTO{}}
				for _, change := range reconciliation.Changes {
					notice.Changes = append(notice.Changes, TaskWorkspaceChangeDTO{Kind: change.Kind, Path: change.Path})
				}
				dto.WorkspaceNotice = notice
			}
		}
	}
	for _, item := range items {
		dto.WorkItems = append(dto.WorkItems, toRunWorkItemDTO(item))
	}
	projection := projectConversationTaskRecovery(task, items, operations, lastRun, review)
	for _, operation := range operations {
		var decisions []string
		if projection.Kind == workitem.RecoveryReviewOperations {
			decisions = workitem.OperationResolutions(operation)
		}
		scope := operation.Scope
		if operation.ToolName == "file_write" {
			scope = operation.TargetPath
		}
		var receipt tools.EffectEvidence
		resultSummary := ""
		if json.Unmarshal([]byte(operation.Evidence), &receipt) == nil {
			resultSummary = receipt.Summary
		}
		var settlement *TaskOperationSettlementDTO
		if operation.ReplacementOperationID != "" {
			settlement = &TaskOperationSettlementDTO{
				ReasonCode:                operation.SupersessionReasonCode,
				ReplacementOperationID:    operation.ReplacementOperationID,
				ReplacementResultRevision: operation.ReplacementResultRevision,
			}
		}
		dto.Operations = append(dto.Operations, TaskOperationDTO{
			ID: operation.ID, RunID: operation.RunID, Tool: operation.ToolName, Status: string(operation.Status),
			Scope: scope, Evidence: operation.Evidence, RetryOf: operation.RetryOf,
			ReviewActions: decisions, ConflictVersion: operation.ConflictVersion,
			AcceptedFailure: operation.AcceptedFailure, Superseded: operation.Superseded,
			EvidenceStale: operation.EvidenceStale, ResultSummary: resultSummary, ReviewRequired: storage.TaskOperationRequiresReview(operation),
			AwaitingVerification: workitem.IsUnsettledWriteRejection(operation), Settlement: settlement,
		})
	}
	dto.Progress = TaskProgressDTO{
		Total: projection.Progress.Total, Completed: projection.Progress.Completed,
		InProgress: projection.Progress.InProgress, Pending: projection.Progress.Pending,
		NeedsReview: projection.Progress.NeedsReview,
	}
	dto.Recovery = TaskRecoveryDTO{
		Kind: string(projection.Kind), ReasonCode: projection.ReasonCode,
		PrimaryAction:    string(projection.PrimaryAction),
		SecondaryActions: taskActionStrings(projection.SecondaryActions),
		AllowedActions:   taskActionStrings(projection.AllowedActions),
	}
	return dto, nil
}

func taskActionStrings(actions []workitem.TaskAction) []string {
	if len(actions) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(actions))
	for _, action := range actions {
		out = append(out, string(action))
	}
	return out
}

func (s *ChatService) publishTask(task *storage.ConversationTask) {
	if s.taskBus == nil || task == nil {
		return
	}
	activeRunID, activeMessageID := task.ActiveRunID, ""
	if activeRunID != "" && s.runRepo != nil {
		if run, err := s.runRepo.Get(context.Background(), activeRunID); err == nil {
			activeMessageID = run.AssistantMessageID
		}
	}
	finalizationPending := false
	if s.runRepo != nil && activeRunID != "" {
		if finalization, err := s.runRepo.GetFinalization(context.Background(), task.ConversationID, activeRunID); err == nil {
			finalizationPending = finalization.FailureCode != ""
		}
	}
	if finalizationPending {
		activeRunID, activeMessageID = "", ""
	}
	s.taskBus.Publish("chat:event", events.StreamEvent{
		Type: events.EventConversationTaskChanged, ConversationID: task.ConversationID, RunID: task.LatestRunID,
		Timestamp: time.Now().UnixMilli(), OmitDiagnostics: true,
		Payload: events.ConversationTaskChangedPayload{
			TaskID: task.ID, Revision: task.Revision, ActiveRunID: activeRunID, ActiveMessageID: activeMessageID,
			FinalizationPending: finalizationPending,
		},
	})
}
