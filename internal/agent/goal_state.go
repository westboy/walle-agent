package agent

import "walle-agent/internal/storage"

// GoalTransitionAllowed 返回 Goal 状态机是否允许指定转换。
func GoalTransitionAllowed(from, to string) bool {
	switch from {
	case storage.GoalActive:
		return to == storage.GoalPaused || to == storage.GoalBlocked || to == storage.GoalAwaitingReview || to == storage.GoalFailed || to == storage.GoalCancelled
	case storage.GoalPaused:
		return to == storage.GoalActive || to == storage.GoalBlocked || to == storage.GoalCancelled
	case storage.GoalBlocked:
		return to == storage.GoalActive || to == storage.GoalCancelled
	case storage.GoalAwaitingReview:
		return to == storage.GoalCompleted || to == storage.GoalActive || to == storage.GoalBlocked || to == storage.GoalCancelled
	default:
		return false
	}
}
