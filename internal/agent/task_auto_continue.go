package agent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
	"walle-agent/internal/workitem"
)

func taskBudgetDeadlineActive(options RunOptions, ctx context.Context) bool {
	return (options.tokenBudget != nil || !options.taskDeadline.IsZero()) && errors.Is(ctx.Err(), context.DeadlineExceeded)
}

func (e *Engine) prepareTaskAutoContinuation(ctx context.Context, current *PreparedRun) (*PreparedRun, error) {
	if e.taskRepo == nil || e.runRepo == nil {
		return nil, nil
	}
	run, err := e.runRepo.Get(ctx, current.RunID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	task, err := e.taskRepo.GetByRun(ctx, current.Conversation.ID, current.RunID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	var items []storage.WorkItem
	var operations []storage.TaskOperation
	if task.State == storage.ConversationTaskReady {
		view, err := e.taskRepo.GetView(ctx, task.ConversationID, task.ID)
		if err != nil {
			return nil, err
		}
		items = view.Items
		operations = view.Operations
		if workitem.ProjectRecovery(view.Task, items, view.Operations, run).Kind == workitem.RecoveryReviewOperations {
			e.publishConversationTask(view.Task, "", "")
			return nil, nil
		}
	}
	usage, err := e.taskRepo.BudgetUsage(ctx, task.ConversationID, task.ID)
	if err != nil {
		return nil, err
	}
	decision := workitem.TaskAutoContinueDecision(task, run, items, operations, usage)
	if decision.BudgetExhausted {
		ended, endErr := e.taskRepo.EndWithReason(ctx, task.ConversationID, task.ID, task.Revision, storage.RunStopBudgetExhausted)
		if endErr == nil {
			e.publishConversationTask(ended, "", "")
		}
		return nil, endErr
	}
	if !decision.Continue {
		e.publishConversationTask(task, "", "")
		return nil, nil
	}
	if e.lifecycle != nil && e.lifecycle.State() != lifecycle.StateRunning {
		e.publishConversationTask(task, "", "")
		return nil, nil
	}
	if current.Options.ValidateWorkspace != nil {
		if err := current.Options.ValidateWorkspace(ctx); err != nil {
			reviewed, markErr := e.taskRepo.MarkScopeChanged(ctx, task.ConversationID, task.ID, task.Revision)
			if markErr == nil {
				e.publishConversationTask(reviewed, "", "")
			}
			return nil, err
		}
	}

	nextOptions := current.Options
	// 续作是新一轮，不继承用户仅为上一轮选中的附件或临时端点信息。
	nextOptions.AttachmentIDs = nil
	nextOptions.attachment = nil
	nextOptions.AllowTitleSummary = false
	nextOptions.TaskContinuation = &RunTaskContinuation{
		TaskID: task.ID, RequestID: fmt.Sprintf("auto:%s:%s", task.ID, current.RunID), ExpectedRevision: task.Revision,
	}
	nextOptions.TaskAutoContinue = true
	nextOptions.Source = storage.RunSourceChat
	nextOptions.fullAccess = nil
	nextOptions.tokenBudget = nil
	nextOptions.taskDeadline = time.Now().Add(decision.RemainingTime)
	nextOptions.GoalID, nextOptions.ScheduleTaskID = "", ""
	nextOptions.PlanID, nextOptions.PlanVersion, nextOptions.PlanMode = "", 0, false

	next, err := e.prepareRun(ctx, newRunID(), current.Conversation, "继续", current.ModelRef, current.ProviderID, current.ModelID, current.Preset, nextOptions)
	if err != nil {
		e.publishConversationTask(task, "", "")
		return nil, err
	}
	if next.replayed {
		return nil, nil
	}
	nextTask, err := e.taskRepo.GetByRun(ctx, next.Conversation.ID, next.RunID)
	if err != nil {
		return nil, err
	}
	e.publishConversationTask(nextTask, next.RunID, next.AssistantMessage.ID)
	return next, nil
}

func (e *Engine) publishTaskSnapshot(conversationID, runID string) {
	if e.taskRepo == nil {
		return
	}
	task, err := e.taskRepo.GetByRun(context.Background(), conversationID, runID)
	if err == nil {
		e.publishConversationTask(task, "", "")
	}
}

func (e *Engine) publishConversationTask(task *storage.ConversationTask, runID, messageID string) {
	if e.bus == nil || task == nil {
		return
	}
	if runID == "" {
		runID = task.ActiveRunID
	}
	if messageID == "" && runID != "" && e.runRepo != nil {
		if run, err := e.runRepo.Get(context.Background(), runID); err == nil {
			messageID = run.AssistantMessageID
		}
	}
	finalizationPending := false
	if e.runRepo != nil && runID != "" {
		_, err := e.runRepo.GetFinalization(context.Background(), task.ConversationID, runID)
		finalizationPending = err == nil
	}
	payloadRunID, payloadMessageID := runID, messageID
	if finalizationPending {
		payloadRunID, payloadMessageID = "", ""
	}
	e.bus.Publish("chat:event", events.StreamEvent{
		ConversationID: task.ConversationID, RunID: task.LatestRunID, Type: events.EventConversationTaskChanged,
		Timestamp: time.Now().UnixMilli(), OmitDiagnostics: true,
		Payload: events.ConversationTaskChangedPayload{
			TaskID: task.ID, Revision: task.Revision, ActiveRunID: payloadRunID, ActiveMessageID: payloadMessageID,
			FinalizationPending: finalizationPending,
		},
	})
}
