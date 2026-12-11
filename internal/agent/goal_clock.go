package agent

import (
	"time"

	"walle-agent/internal/storage"
)

// GoalClock 提供可测试的目标活动时间来源。
type GoalClock interface {
	Now() time.Time
}

type systemGoalClock struct{}

func (systemGoalClock) Now() time.Time { return time.Now() }

func elapsedActive(goal *storage.Goal, now time.Time) time.Duration {
	elapsed := time.Duration(goal.ActiveDurationMs) * time.Millisecond
	if goal.SchemaVersion == 2 && goal.ActiveStartedAt != nil {
		elapsed += now.Sub(*goal.ActiveStartedAt)
	}
	if elapsed < 0 {
		return 0
	}
	return elapsed
}

func noteEvidenceProgress(progress map[string]any, snapshot EvidenceSnapshot) {
	previous, _ := progress["evidenceRevision"].(int64)
	if snapshot.Revision != previous {
		progress["evidenceRevision"] = snapshot.Revision
		progress["noProgress"] = 0
		return
	}
	progress["noProgress"] = progressInt(progress, "noProgress") + 1
}
