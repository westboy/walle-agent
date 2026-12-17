package workitem

import (
	"slices"
	"testing"

	"walle-agent/internal/storage"
)

func TestWriteDecisionOnlyOffersApplicableResolutions(t *testing.T) {
	task := &storage.ConversationTask{Source: storage.ConversationTaskSourceChat, State: storage.ConversationTaskReady}
	op := storage.TaskOperation{ID: "unassigned", ToolName: "file_write", Status: storage.TaskOperationFailed, NotStarted: true}
	for _, version := range []string{"", "missing", "unverified"} {
		op.ConflictVersion = version
		projection := ProjectRecovery(task, nil, []storage.TaskOperation{op}, nil)
		actions := OperationResolutions(op)
		if projection.Kind != RecoveryReviewOperations || projection.PrimaryAction != TaskActionReview ||
			!slices.Contains(actions, "accepted_failure") || slices.Contains(actions, "verified_applied") ||
			slices.Contains(actions, "retry_authorized") != (version != "unverified") {
			t.Fatalf("version=%q actions=%v projection=%+v", version, actions, projection)
		}
	}
	op.AcceptedFailure = true
	if len(OperationResolutions(op)) != 0 || ProjectRecovery(task, nil, []storage.TaskOperation{op}, nil).PrimaryAction != TaskActionContinue {
		t.Fatal("settled rejection still blocks explicit continuation")
	}
}

func TestProjectRecoveryDistinguishesContinueWorkAndFinishResult(t *testing.T) {
	items := []storage.WorkItem{
		{ID: "one", Status: storage.WorkItemCompleted},
		{ID: "two", Status: storage.WorkItemPending},
	}
	task := &storage.ConversationTask{State: storage.ConversationTaskReady, Source: storage.ConversationTaskSourceChat}
	projection := ProjectRecovery(task, items, nil, &storage.Run{FailureCode: string(storage.RunFailureIterationLimit)})
	if projection.Kind != RecoveryContinueWork || projection.PrimaryAction != TaskActionContinue || projection.Progress.Completed != 1 || projection.Progress.Pending != 1 {
		t.Fatalf("continue projection = %+v", projection)
	}

	items[1].Status = storage.WorkItemCompleted
	projection = ProjectRecovery(task, items, nil, &storage.Run{FailureCode: string(storage.RunFailureProviderTimeout)})
	if projection.Kind != RecoveryFinishResult || projection.PrimaryAction != TaskActionContinue {
		t.Fatalf("finish projection = %+v", projection)
	}
}

func TestProjectRecoveryPrioritizesConfigurationAndReview(t *testing.T) {
	task := &storage.ConversationTask{State: storage.ConversationTaskReady, Source: storage.ConversationTaskSourceChat}
	items := []storage.WorkItem{{ID: "one", Status: storage.WorkItemCompleted}}
	projection := ProjectRecovery(task, items, nil, &storage.Run{FailureCode: string(storage.RunFailureProviderAuth)})
	if projection.Kind != RecoveryFixConfiguration || projection.PrimaryAction != TaskActionOpenSettings {
		t.Fatalf("configuration projection = %+v", projection)
	}

	task.State = storage.ConversationTaskNeedsReview
	task.StopReason = storage.RunStopUnknownEffect
	projection = ProjectRecovery(task, items, []storage.TaskOperation{{Status: storage.TaskOperationUnknown, ReviewRequired: true}}, nil)
	if projection.Kind != RecoveryReviewOperations || projection.PrimaryAction != TaskActionReview {
		t.Fatalf("review projection = %+v", projection)
	}

	projection = ProjectRecovery(task, items, []storage.TaskOperation{{Status: storage.TaskOperationUnknown, ToolName: "web_fetch"}}, nil)
	if projection.Kind != RecoveryFinishResult || projection.PrimaryAction != TaskActionContinue {
		t.Fatalf("read-only unknown result must not block the task: %+v", projection)
	}

	task.StopReason = storage.RunStopScopeChanged
	projection = ProjectRecovery(task, items, nil, nil)
	if projection.Kind != RecoveryRecheckWorkspace || projection.PrimaryAction != TaskActionRecheck {
		t.Fatalf("recheck projection = %+v", projection)
	}
}

func TestProjectRecoveryDoesNotContinueSettledEmptySuccessfulTask(t *testing.T) {
	task := &storage.ConversationTask{
		ID: "task-empty", State: storage.ConversationTaskReady, Source: storage.ConversationTaskSourceChat, LatestRunID: "run-empty",
	}
	run := &storage.Run{ID: "run-empty", ConversationTaskID: task.ID, Status: storage.RunDone}
	projection := ProjectRecovery(task, nil, nil, run)
	if projection.Kind != RecoveryNone || projection.PrimaryAction != TaskActionViewRun ||
		len(projection.AllowedActions) != 1 || projection.AllowedActions[0] != TaskActionViewRun {
		t.Fatalf("settled empty task projection = %+v", projection)
	}

	projection = ProjectRecovery(task, nil, []storage.TaskOperation{{ToolName: "shell_exec", Status: storage.TaskOperationFailed}}, run)
	if projection.Kind != RecoveryNone || projection.PrimaryAction != TaskActionViewRun {
		t.Fatalf("known empty-task failure must settle without a continue decision: %+v", projection)
	}

	projection = ProjectRecovery(task, nil, []storage.TaskOperation{{ToolName: "file_write", Status: storage.TaskOperationSucceeded}}, run)
	if projection.Kind != RecoveryContinueWork || projection.PrimaryAction != TaskActionContinue {
		t.Fatalf("successful file write must remain continuable without completion evidence: %+v", projection)
	}

	projection = ProjectRecovery(task, nil, []storage.TaskOperation{{ToolName: "file_read", Status: storage.TaskOperationUnknown}}, run)
	if projection.Kind != RecoveryNone {
		t.Fatalf("read-only unknown result blocked an empty task: %+v", projection)
	}

	task.StopReason = storage.RunStopTemporaryFailure
	projection = ProjectRecovery(task, nil, nil, run)
	if projection.Kind != RecoveryContinueWork {
		t.Fatalf("explicit task stop reason was hidden: %+v", projection)
	}
}

func TestProjectRecoveryContinuesAfterKnownFailuresAndHandlesActiveTasks(t *testing.T) {
	task := &storage.ConversationTask{State: storage.ConversationTaskReady, Source: storage.ConversationTaskSourceChat}
	items := []storage.WorkItem{{ID: "one", Status: storage.WorkItemInProgress}}
	operation := storage.TaskOperation{Status: storage.TaskOperationFailed, ToolName: "shell_exec"}
	projection := ProjectRecovery(task, items, []storage.TaskOperation{operation}, nil)
	if projection.Kind != RecoveryContinueWork || projection.PrimaryAction != TaskActionContinue {
		t.Fatalf("known failure should return to the agent loop: %+v", projection)
	}

	operation.AcceptedFailure = true
	projection = ProjectRecovery(task, items, []storage.TaskOperation{operation}, nil)
	if projection.Kind != RecoveryContinueWork {
		t.Fatalf("accepted failure projection = %+v", projection)
	}

	task.ActiveRunID = "run-active"
	projection = ProjectRecovery(task, items, nil, nil)
	if projection.Kind != RecoveryActive || projection.PrimaryAction != TaskActionViewRun {
		t.Fatalf("active projection = %+v", projection)
	}
}
