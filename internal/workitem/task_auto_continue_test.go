package workitem

import (
	"testing"

	"walle-agent/internal/storage"
)

func TestTaskSegmentProgressUsesDurableChanges(t *testing.T) {
	tracker := NewTaskSegmentProgressTracker()
	empty := TaskSegmentFacts{}
	one := TaskSegmentFacts{Items: map[string]string{"item-1": storage.WorkItemPending}}
	if !tracker.Advanced(empty, one) {
		t.Fatal("首次建立清单必须是可核实进展")
	}
	two := TaskSegmentFacts{Items: map[string]string{"item-1": storage.WorkItemPending, "item-2": storage.WorkItemPending}}
	if tracker.Advanced(one, two) {
		t.Fatal("只新增待办不得反复触发自动推进")
	}
	inProgress := TaskSegmentFacts{Items: map[string]string{"item-1": storage.WorkItemInProgress, "item-2": storage.WorkItemPending}}
	if !tracker.Advanced(two, inProgress) || tracker.Advanced(inProgress, inProgress) {
		t.Fatal("工作项状态推进判定不正确")
	}
	accepted := TaskSegmentFacts{Items: inProgress.Items, Operations: map[string]TaskOperationSegmentFact{
		"op-1": {Status: storage.TaskOperationFailed, AcceptedFailure: true},
	}}
	if !tracker.Advanced(inProgress, accepted) || tracker.Advanced(accepted, accepted) {
		t.Fatal("接受失败必须只计一次进展")
	}
}

func TestTaskSegmentProgressDoesNotResetAfterChecklistRebuild(t *testing.T) {
	tracker := NewTaskSegmentProgressTracker()
	one := TaskSegmentFacts{Items: map[string]string{"item-1": storage.WorkItemPending}}
	if !tracker.Advanced(TaskSegmentFacts{}, one) {
		t.Fatal("首次建项未记为进展")
	}
	rebuilt := TaskSegmentFacts{Items: map[string]string{"item-2": storage.WorkItemPending}}
	if tracker.Advanced(TaskSegmentFacts{}, rebuilt) {
		t.Fatal("删除重建不得重置首次建项资格")
	}
}

func TestTaskSegmentProgressDoesNotRecountExistingChecklist(t *testing.T) {
	tracker := NewTaskSegmentProgressTracker()
	existing := TaskSegmentFacts{
		ChecklistCreated: true,
		Items:            map[string]string{"item-1": storage.WorkItemPending},
	}
	if tracker.Advanced(existing, existing) {
		t.Fatal("existing checklist must not be recounted as first creation")
	}
	rebuilt := TaskSegmentFacts{
		ChecklistCreated: true,
		Items:            map[string]string{"item-2": storage.WorkItemPending},
	}
	if tracker.Advanced(TaskSegmentFacts{ChecklistCreated: true}, rebuilt) {
		t.Fatal("durable checklist history must survive delete and rebuild")
	}
}

func TestTaskSegmentProgressRequiresSuccessfulOrSettledOperation(t *testing.T) {
	tracker := NewTaskSegmentProgressTracker()
	before := TaskSegmentFacts{Items: map[string]string{"item-1": storage.WorkItemInProgress}}
	if !tracker.Advanced(TaskSegmentFacts{}, before) {
		t.Fatal("首次清单未记为进展")
	}
	for _, status := range []storage.TaskOperationStatus{storage.TaskOperationFailed, storage.TaskOperationUnknown, storage.TaskOperationPending} {
		after := TaskSegmentFacts{Items: before.Items, Operations: map[string]TaskOperationSegmentFact{
			"op-1": {Status: status},
		}}
		if tracker.Advanced(before, after) {
			t.Fatalf("未推进的 %s 不得触发自动推进", status)
		}
	}
	success := TaskSegmentFacts{Items: before.Items, Operations: map[string]TaskOperationSegmentFact{
		"op-1": {Status: storage.TaskOperationSucceeded},
	}}
	if !tracker.Advanced(before, success) {
		t.Fatal("真实成功结果必须记为进展")
	}
}
