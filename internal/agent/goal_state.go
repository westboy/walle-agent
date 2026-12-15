package agent

import (
	"slices"
	"walle-agent/internal/storage"
)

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

// GoalActions 按当前修订给出优先操作，供界面和执行入口共同使用。
func GoalActions(goal *storage.Goal, items []storage.GoalCriterionItem) []string {
	switch goal.Status {
	case storage.GoalActive:
		return []string{"pause"}
	case storage.GoalPaused, storage.GoalBlocked:
		switch goal.StopReason {
		case "objective_required":
			return []string{"clarify"}
		case "confirmation_required", "objective_updated":
			if !hasRequiredCriterion(items) {
				return []string{"edit_criteria"}
			}
			return []string{"confirm_criteria", "edit_criteria"}
		case "unknown_effect":
			return []string{}
		}
		return []string{"resume"}
	case storage.GoalAwaitingReview:
		if goal.SchemaVersion == 2 {
			return reviewActions(items)
		}
		return []string{"confirm", "resume"}
	}
	return []string{}
}

// GoalCriterionActions 只开放领域规则允许的人工确认动作。
func GoalCriterionActions(goal *storage.Goal, items []storage.GoalCriterionItem, itemID string) []string {
	if goal == nil || goal.SchemaVersion != 2 || goal.Status != storage.GoalAwaitingReview || itemID == "" {
		return []string{}
	}
	if !slices.Contains(GoalActions(goal, items), "review") {
		return []string{}
	}
	for _, item := range items {
		if item.ID == itemID && item.Required && item.Verification == "manual" && item.Status == "unknown" {
			return []string{"confirm"}
		}
	}
	return []string{}
}

func reviewActions(items []storage.GoalCriterionItem) []string {
	if !hasRequiredCriterion(items) {
		return []string{"resume"}
	}
	manual := false
	for _, item := range items {
		if !item.Required || item.Status == "satisfied" {
			continue
		}
		if item.Status != "unknown" {
			return []string{"resume"}
		}
		manual = true
	}
	if manual {
		return []string{"review", "resume"}
	}
	return []string{"confirm", "resume"}
}

// CheckGoalResume 在恢复准入前保留原始阻断原因，防止其他检查覆盖澄清或确认要求。
func CheckGoalResume(goal *storage.Goal) error {
	if !slices.Contains(GoalActions(goal, nil), "resume") {
		return storage.ErrGoalConflict
	}
	return nil
}

func editableGoal(goal *storage.Goal, revision int64) bool {
	return goal.SchemaVersion == 2 && goal.Revision == revision && len(GoalActions(goal, nil)) > 0
}

func allowsCriteriaConfirmation(goal *storage.Goal) bool {
	return (goal.Status == storage.GoalBlocked || goal.Status == storage.GoalPaused) && goal.StopReason != "objective_required" && goal.StopReason != "unknown_effect"
}
