package workitem

import "walle-agent/internal/storage"

// TaskOperationSegmentFact 是段间进展判定所需的最小操作事实。
type TaskOperationSegmentFact struct {
	Status          storage.TaskOperationStatus
	AcceptedFailure bool
	Superseded      bool
}

// TaskSegmentFacts 是单 Run 两个段之间的持久任务快照。
type TaskSegmentFacts struct {
	TaskID           string
	Revision         int64
	ChecklistCreated bool
	Items            map[string]string
	Operations       map[string]TaskOperationSegmentFact
}

// TaskSegmentProgressTracker 跨段保留清单是否已经出现过，防止删除重建被再次当作首次建清单。
type TaskSegmentProgressTracker struct {
	checklistSeen bool
	initialized   bool
}

// NewTaskSegmentProgressTracker 创建单 Run 的段间进展跟踪器。
func NewTaskSegmentProgressTracker() *TaskSegmentProgressTracker {
	return &TaskSegmentProgressTracker{}
}

// CaptureTaskSegmentFacts 从恢复视图提取段间进展判定所需的稳定事实。
func CaptureTaskSegmentFacts(facts *storage.TaskResumeFacts) TaskSegmentFacts {
	if facts == nil || facts.Task == nil {
		return TaskSegmentFacts{}
	}
	snapshot := TaskSegmentFacts{
		TaskID: facts.Task.ID, Revision: facts.Task.Revision, ChecklistCreated: facts.ChecklistCreated,
		Items: make(map[string]string, len(facts.Items)), Operations: make(map[string]TaskOperationSegmentFact, len(facts.Operations)),
	}
	for _, item := range facts.Items {
		snapshot.Items[item.ID] = item.Status
	}
	for _, operation := range facts.Operations {
		snapshot.Operations[operation.ID] = TaskOperationSegmentFact{
			Status: operation.Status, AcceptedFailure: operation.AcceptedFailure, Superseded: operation.Superseded,
		}
	}
	return snapshot
}

// Advanced 只承认可核实的状态推进，不把重复批次或新增待办当作进展。
func (t *TaskSegmentProgressTracker) Advanced(before, after TaskSegmentFacts) bool {
	if t == nil {
		return false
	}
	if !t.initialized {
		t.checklistSeen = before.ChecklistCreated || len(before.Items) > 0
		t.initialized = true
	}
	if !t.checklistSeen && len(after.Items) > 0 {
		t.checklistSeen = true
		return true
	}
	for id, status := range after.Items {
		previous, existed := before.Items[id]
		if !existed || previous == status {
			continue
		}
		if status == storage.WorkItemInProgress || status == storage.WorkItemCompleted {
			return true
		}
	}
	for id, current := range after.Operations {
		previous, existed := before.Operations[id]
		if existed && previous.Status == current.Status && previous.AcceptedFailure == current.AcceptedFailure && previous.Superseded == current.Superseded {
			continue
		}
		if current.AcceptedFailure || current.Superseded {
			return true
		}
		switch current.Status {
		case storage.TaskOperationSucceeded, storage.TaskOperationVerifiedApplied:
			return true
		}
	}
	return false
}
