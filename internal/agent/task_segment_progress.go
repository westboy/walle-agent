package agent

import (
	"walle-agent/internal/storage"
	"walle-agent/internal/workitem"
)

type taskOperationSegmentFact = workitem.TaskOperationSegmentFact
type taskSegmentFacts = workitem.TaskSegmentFacts

// taskSegmentProgressTracker 保留包内零值可用的测试与装配形态，规则由 workitem 统一持有。
type taskSegmentProgressTracker struct {
	tracker *workitem.TaskSegmentProgressTracker
}

func captureTaskSegmentFacts(facts *storage.TaskResumeFacts) taskSegmentFacts {
	return workitem.CaptureTaskSegmentFacts(facts)
}

func (t *taskSegmentProgressTracker) advanced(before, after taskSegmentFacts) bool {
	if t.tracker == nil {
		t.tracker = workitem.NewTaskSegmentProgressTracker()
	}
	return t.tracker.Advanced(before, after)
}
