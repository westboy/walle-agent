// Package services 提供 Wails 服务编排与 DTO 转换，领域状态规则由对应领域包负责。
package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"walle-agent/internal/storage"
)

// GetCompanionSnapshot 从会话任务与 Run 的持久记录投影伙伴摘要，不读取消息正文或工具原始参数。
//
//wails:ignore
func (s *ChatService) GetCompanionSnapshot(conversationID string) (CompanionSnapshotDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return CompanionSnapshotDTO{}, err
	}
	defer op.Done()
	conversationID = strings.TrimSpace(conversationID)
	snapshot := CompanionSnapshotDTO{Status: "idle", ConversationID: conversationID}
	if conversationID == "" {
		return snapshot, nil
	}
	conversation, err := s.convRepo.Get(op.Context, conversationID)
	if err != nil {
		return CompanionSnapshotDTO{}, err
	}

	var tasks []storage.ConversationTask
	if s.taskRepo != nil {
		tasks, err = s.taskRepo.List(op.Context, conversationID)
		if err != nil {
			return CompanionSnapshotDTO{}, err
		}
	}
	var runs []storage.Run
	if s.runRepo != nil {
		runs, err = s.runRepo.ListByConversation(op.Context, conversationID)
		if err != nil {
			return CompanionSnapshotDTO{}, err
		}
	}
	runsByID := make(map[string]*storage.Run, len(runs))
	for i := range runs {
		runsByID[runs[i].ID] = &runs[i]
	}

	selectedIndex := -1
	selectedRank := -1
	for i := range tasks {
		run := companionRunForTask(&tasks[i], runsByID)
		rank := companionTaskRank(&tasks[i], run)
		if rank > selectedRank || rank == selectedRank && selectedIndex >= 0 && tasks[i].UpdatedAt.After(tasks[selectedIndex].UpdatedAt) {
			selectedIndex, selectedRank = i, rank
		}
	}

	var task *ConversationTaskDTO
	var run *storage.Run
	if selectedIndex >= 0 {
		selected := &tasks[selectedIndex]
		run = companionRunForTask(selected, runsByID)
		task, err = s.taskDTO(op.Context, selected)
		if err != nil {
			return CompanionSnapshotDTO{}, err
		}
		snapshot.TaskID = task.ID
		snapshot.Revision = task.Revision
		snapshot.UpdatedAt = tasks[selectedIndex].UpdatedAt.Format(time.RFC3339Nano)
		snapshot.Title = truncateCompanionText(task.Title, 40)
		snapshot.NeedsReview = task.Status == string(storage.ConversationTaskNeedsReview)
		if task.LastAttempt != nil && run == nil {
			run = &storage.Run{ID: task.LastAttempt.RunID, Status: task.LastAttempt.Status, FailureCode: task.LastAttempt.FailureCode}
		}
	} else if len(runs) > 0 {
		run = &runs[0]
		snapshot.UpdatedAt = run.UpdatedAt.Format(time.RFC3339Nano)
		snapshot.Title = truncateCompanionText(conversation.Title, 40)
	}
	if run != nil {
		snapshot.RunID = run.ID
		startedAt := run.ClaimedAt
		if startedAt == nil {
			startedAt = &run.CreatedAt
		}
		if startedAt != nil {
			snapshot.StartedAt = startedAt.Format(time.RFC3339Nano)
		}
		if run.Status == storage.RunFailed {
			snapshot.FailureCode = run.FailureCode
		}
	} else if task != nil {
		snapshot.RunID = task.ActiveRunID
		if snapshot.RunID == "" {
			snapshot.RunID = task.LastRunID
		}
	}
	if snapshot.Title == "" {
		snapshot.Title = "当前对话"
	}

	snapshot.Status = companionSnapshotStatus(task, run)
	if snapshot.Status == "waiting" {
		snapshot.Waiting = true
		if task != nil {
			snapshot.WaitingSince = tasks[selectedIndex].UpdatedAt.Format(time.RFC3339Nano)
		}
	}
	if snapshot.NeedsReview && snapshot.FailureCode == "" && task != nil {
		snapshot.FailureCode = task.StopReason
	}
	if s.runRepo != nil && run != nil && run.ID != "" {
		finalization, finalizationErr := s.runRepo.GetFinalization(op.Context, conversationID, run.ID)
		if finalizationErr == nil && finalization.FailureCode != "" {
			snapshot.Status = "error"
			snapshot.FailureCode = string(finalization.FailureCode)
		} else if finalizationErr != nil && !errors.Is(finalizationErr, storage.ErrNotFound) {
			return CompanionSnapshotDTO{}, finalizationErr
		}
	}
	snapshot.Step = companionSnapshotStep(task, snapshot.Status)
	taskID := ""
	if task != nil {
		taskID = task.ID
	}
	snapshot.ConsecutiveFailures = companionConsecutiveFailures(runs, taskID)
	return snapshot, nil
}

func companionRunForTask(task *storage.ConversationTask, runs map[string]*storage.Run) *storage.Run {
	if task == nil {
		return nil
	}
	if task.ActiveRunID != "" {
		if run := runs[task.ActiveRunID]; run != nil {
			return run
		}
	}
	if task.LatestRunID != "" {
		return runs[task.LatestRunID]
	}
	return nil
}

func companionTaskRank(task *storage.ConversationTask, run *storage.Run) int {
	status := companionSnapshotStatus(&ConversationTaskDTO{Status: string(task.State), ActiveRunID: task.ActiveRunID}, run)
	switch status {
	case "waiting":
		return 6
	case "error":
		return 5
	case "working", "thinking":
		return 4
	case "done":
		return 2
	default:
		return 1
	}
}

func companionSnapshotStatus(task *ConversationTaskDTO, run *storage.Run) string {
	if task != nil {
		switch task.Status {
		case string(storage.ConversationTaskWaitingApproval), string(storage.ConversationTaskAwaitingPlan), string(storage.ConversationTaskAwaitingAcceptance):
			return "waiting"
		}
		if task.Status == string(storage.ConversationTaskNeedsReview) {
			return "error"
		}
	}
	if run != nil && run.Status == storage.RunFailed {
		return "error"
	}
	if task != nil && (task.ActiveRunID != "" || task.Status == string(storage.ConversationTaskPending) || task.Status == string(storage.ConversationTaskRunning)) {
		return "thinking"
	}
	if run != nil && (run.Status == storage.RunPending || run.Status == storage.RunRunning) {
		return "thinking"
	}
	if task != nil && task.Status == string(storage.ConversationTaskCompleted) {
		return "done"
	}
	if run != nil && run.Status == storage.RunDone {
		return "done"
	}
	return "idle"
}

func companionSnapshotStep(task *ConversationTaskDTO, status string) string {
	switch status {
	case "waiting":
		return "等待你确认"
	case "error":
		return "查看失败原因"
	case "done":
		return "任务已结束"
	case "idle":
		return ""
	}
	if task != nil {
		total := len(task.WorkItems)
		completed := 0
		for index, item := range task.WorkItems {
			if item.Status == storage.WorkItemCompleted {
				completed++
				continue
			}
			if item.Status == storage.WorkItemInProgress {
				return fmt.Sprintf("正在处理第 %d/%d 项", index+1, total)
			}
		}
		if total > 0 && completed > 0 {
			return fmt.Sprintf("已完成 %d/%d 项", completed, total)
		}
	}
	return "正在处理任务"
}

func companionConsecutiveFailures(runs []storage.Run, taskID string) int {
	count := 0
	for _, run := range runs {
		if taskID != "" && run.ConversationTaskID != taskID {
			continue
		}
		if run.Status != storage.RunFailed {
			break
		}
		count++
		if count >= 2 {
			break
		}
	}
	return count
}

func truncateCompanionText(value string, limit int) string {
	value = strings.TrimSpace(value)
	if limit <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}
