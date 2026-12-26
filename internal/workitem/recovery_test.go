package workitem

import (
	"slices"
	"strings"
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
		switch version {
		case "":
			// 非冲突写前拒绝是已知未执行审计事实：恢复按真实停因/ReasonCode 走 continue_work，不再劫持为 verify_write。
			if projection.Kind != RecoveryContinueWork || projection.PrimaryAction != TaskActionContinue || len(actions) != 0 || !IsUnsettledWriteRejection(op) {
				t.Fatalf("ordinary rejection actions=%v projection=%+v", actions, projection)
			}
		case "unverified":
			if projection.Kind != RecoveryReviewOperations || !slices.Equal(actions, []string{"accepted_failure"}) {
				t.Fatalf("unverified conflict actions=%v projection=%+v", actions, projection)
			}
		default:
			if projection.Kind != RecoveryReviewOperations || !slices.Contains(actions, "accepted_failure") || !slices.Contains(actions, "retry_authorized") {
				t.Fatalf("verified conflict actions=%v projection=%+v", actions, projection)
			}
		}
		if slices.Contains(actions, "verified_applied") {
			t.Fatalf("write rejection offered verification: %v", actions)
		}
	}
	op.AcceptedFailure = true
	if IsUnsettledWriteRejection(op) || len(OperationResolutions(op)) != 0 || ProjectRecovery(task, nil, []storage.TaskOperation{op}, nil).PrimaryAction != TaskActionContinue {
		t.Fatal("settled rejection still blocks explicit continuation")
	}
}

func TestProjectRecoveryPrioritizesConflictOverOrdinaryRejection(t *testing.T) {
	task := &storage.ConversationTask{Source: storage.ConversationTaskSourceChat, State: storage.ConversationTaskReady}
	operations := []storage.TaskOperation{
		{ID: "ordinary", ToolName: "file_write", Status: storage.TaskOperationFailed, NotStarted: true},
		{ID: "conflict", ToolName: "file_write", Status: storage.TaskOperationFailed, NotStarted: true, ConflictVersion: strings.Repeat("a", 64)},
	}
	projection := ProjectRecovery(task, nil, operations, nil)
	if projection.Kind != RecoveryReviewOperations || projection.ReasonCode != string(storage.RunFailureWriteConflict) {
		t.Fatalf("conflict projection = %+v", projection)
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
	if projection.Kind != RecoveryContinueWork || projection.PrimaryAction != TaskActionContinue {
		t.Fatalf("known empty-task failure must remain recoverable: %+v", projection)
	}

	projection = ProjectRecovery(task, nil, []storage.TaskOperation{{ToolName: "file_write", Status: storage.TaskOperationSucceeded}}, run)
	if projection.Kind != RecoveryFinishResult || projection.PrimaryAction != TaskActionContinue {
		t.Fatalf("successful file write without completion evidence must remain finalizable: %+v", projection)
	}

	projection = ProjectRecovery(task, nil, []storage.TaskOperation{{ToolName: "file_read", Status: storage.TaskOperationUnknown}}, run)
	if projection.Kind != RecoveryNone {
		t.Fatalf("read-only unknown result blocked an empty task: %+v", projection)
	}

	task.StopReason = storage.RunStopTemporaryFailure
	projection = ProjectRecovery(task, nil, []storage.TaskOperation{{ToolName: "file_write", Status: storage.TaskOperationSucceeded}}, run)
	if projection.Kind != RecoveryContinueWork {
		t.Fatalf("explicit task stop reason was hidden: %+v", projection)
	}
}

func TestProjectRecoveryDoesNotFinishFileDeliveryWhenWorkItemsRemain(t *testing.T) {
	task := &storage.ConversationTask{
		ID: "task-open", State: storage.ConversationTaskReady, Source: storage.ConversationTaskSourceChat, LatestRunID: "run-open",
	}
	run := &storage.Run{ID: "run-open", ConversationTaskID: task.ID, Status: storage.RunDone}
	items := []storage.WorkItem{{ID: "one", Status: storage.WorkItemPending}}
	operations := []storage.TaskOperation{{ToolName: "file_write", Status: storage.TaskOperationSucceeded}}
	projection := ProjectRecovery(task, items, operations, run)
	if projection.Kind != RecoveryContinueWork || projection.PrimaryAction != TaskActionContinue {
		t.Fatalf("pending work must remain continuable after a file write: %+v", projection)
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

func TestProjectRecoveryTreatsToolFailureAsContinueWork(t *testing.T) {
	task := &storage.ConversationTask{State: storage.ConversationTaskReady, Source: storage.ConversationTaskSourceChat}
	projection := ProjectRecovery(task, []storage.WorkItem{{ID: "one", Status: storage.WorkItemPending}}, nil,
		&storage.Run{FailureCode: string(storage.RunFailureToolFailed)})
	if projection.Kind != RecoveryContinueWork || projection.PrimaryAction != TaskActionContinue ||
		projection.ReasonCode != string(storage.RunFailureToolFailed) ||
		!slices.Equal(projection.AllowedActions, []TaskAction{TaskActionContinue, TaskActionSupplement, TaskActionViewRun, TaskActionEnd}) {
		t.Fatalf("tool failure projection = %+v", projection)
	}
}

func TestProjectRecoveryInternalFailureRequiresInspectionInsteadOfRetry(t *testing.T) {
	task := &storage.ConversationTask{State: storage.ConversationTaskReady, Source: storage.ConversationTaskSourceChat}
	items := []storage.WorkItem{{ID: "one", Status: storage.WorkItemInProgress}}
	projection := ProjectRecovery(task, items, nil, &storage.Run{FailureCode: string(storage.RunFailureInternal)})
	if projection.Kind != RecoveryInspectFailure || projection.PrimaryAction != TaskActionViewRun ||
		!slices.Equal(projection.AllowedActions, []TaskAction{TaskActionViewRun, TaskActionSupplement, TaskActionEnd}) {
		t.Fatalf("internal failure projection = %+v", projection)
	}

	items[0].Status = storage.WorkItemCompleted
	projection = ProjectRecovery(task, items, nil, &storage.Run{FailureCode: string(storage.RunFailureInternal)})
	if projection.Kind != RecoveryInspectFailure || projection.PrimaryAction != TaskActionViewRun {
		t.Fatalf("completed checklist must not hide internal failure: %+v", projection)
	}
}

func TestProjectRecoveryModelRouteChangedOffersContinueAndSettings(t *testing.T) {
	task := &storage.ConversationTask{State: storage.ConversationTaskReady, Source: storage.ConversationTaskSourceChat}
	items := []storage.WorkItem{{ID: "one", Status: storage.WorkItemPending}}
	projection := ProjectRecovery(task, items, nil, &storage.Run{FailureCode: string(storage.RunFailureModelRouteChanged)})
	if projection.Kind != RecoveryContinueWork || projection.PrimaryAction != TaskActionContinue ||
		projection.ReasonCode != string(storage.RunFailureModelRouteChanged) ||
		!slices.Equal(projection.AllowedActions, []TaskAction{TaskActionContinue, TaskActionOpenSettings, TaskActionSupplement, TaskActionViewRun, TaskActionEnd}) {
		t.Fatalf("model route changed projection = %+v", projection)
	}
}

func TestProjectRecoveryUsagePersistenceFailureRequiresInspectionInsteadOfRetry(t *testing.T) {
	task := &storage.ConversationTask{State: storage.ConversationTaskReady, Source: storage.ConversationTaskSourceChat}
	items := []storage.WorkItem{{ID: "one", Status: storage.WorkItemPending}}
	projection := ProjectRecovery(task, items, nil, &storage.Run{FailureCode: string(storage.RunFailureUsagePersistence)})
	if projection.Kind != RecoveryInspectFailure || projection.PrimaryAction != TaskActionViewRun ||
		!slices.Equal(projection.AllowedActions, []TaskAction{TaskActionViewRun, TaskActionSupplement, TaskActionEnd}) {
		t.Fatalf("usage persistence projection = %+v", projection)
	}
}

func TestProjectRecoveryToolBatchFailureRequiresInspectionInsteadOfRetry(t *testing.T) {
	task := &storage.ConversationTask{State: storage.ConversationTaskReady, Source: storage.ConversationTaskSourceChat}
	items := []storage.WorkItem{{ID: "one", Status: storage.WorkItemPending}}
	projection := ProjectRecovery(task, items, nil, &storage.Run{FailureCode: string(storage.RunFailureToolBatchFailed)})
	if projection.Kind != RecoveryInspectFailure || projection.PrimaryAction != TaskActionViewRun ||
		!slices.Equal(projection.AllowedActions, []TaskAction{TaskActionViewRun, TaskActionSupplement, TaskActionEnd}) {
		t.Fatalf("tool batch failure projection = %+v", projection)
	}
}

func TestProjectRecoveryOperationEvidenceFailureRequiresInspectionInsteadOfRetry(t *testing.T) {
	task := &storage.ConversationTask{State: storage.ConversationTaskReady, Source: storage.ConversationTaskSourceChat}
	items := []storage.WorkItem{{ID: "one", Status: storage.WorkItemPending}}
	projection := ProjectRecovery(task, items, nil, &storage.Run{FailureCode: string(storage.RunFailureOperationEvidence)})
	if projection.Kind != RecoveryInspectFailure || projection.PrimaryAction != TaskActionViewRun ||
		!slices.Equal(projection.AllowedActions, []TaskAction{TaskActionViewRun, TaskActionSupplement, TaskActionEnd}) {
		t.Fatalf("operation evidence projection = %+v", projection)
	}
}

func TestProjectRecoveryOffersConfigurationRepairForUnavailableCapabilities(t *testing.T) {
	items := []storage.WorkItem{{ID: "one", Status: storage.WorkItemPending}}
	task := &storage.ConversationTask{State: storage.ConversationTaskReady, Source: storage.ConversationTaskSourceChat}

	task.StopReason = storage.RunStopWorkspaceUnbound
	var projection RecoveryProjection = ProjectRecovery(task, items, nil, nil)
	if projection.Kind != RecoveryBindWorkspace || projection.PrimaryAction != TaskActionBindWorkspace ||
		!slices.Equal(projection.AllowedActions, []TaskAction{TaskActionBindWorkspace, TaskActionSupplement, TaskActionViewRun, TaskActionEnd}) {
		t.Fatalf("workspace projection = %+v", projection)
	}

	task.StopReason = storage.RunStopCapabilityUnavailable
	projection = ProjectRecovery(task, items, nil, nil)
	if projection.Kind != RecoveryFixConfiguration || projection.PrimaryAction != TaskActionOpenSettings ||
		!slices.Equal(projection.AllowedActions, []TaskAction{TaskActionOpenSettings, TaskActionSupplement, TaskActionViewRun, TaskActionEnd}) {
		t.Fatalf("capability projection = %+v", projection)
	}

	task.State = storage.ConversationTaskCompleted
	projection = ProjectRecovery(task, items, nil, nil)
	if projection.Kind != RecoveryNone || projection.PrimaryAction != TaskActionViewRun {
		t.Fatalf("completed task must not offer capability repair: %+v", projection)
	}
}

func TestVerifiedNotAppliedOffersRetryOrNoRetryRequired(t *testing.T) {
	op := storage.TaskOperation{Status: storage.TaskOperationVerifiedNotApplied, ReviewRequired: true}
	actions := OperationResolutions(op)
	if !slices.Contains(actions, string(storage.TaskOperationRetryAuthorized)) ||
		!slices.Contains(actions, string(storage.TaskOperationNoRetryRequired)) {
		t.Fatalf("actions = %v", actions)
	}
}

func TestProjectRecoveryPrioritizesWriteConflictOverCircuit(t *testing.T) {
	task := &storage.ConversationTask{State: storage.ConversationTaskReady, Source: storage.ConversationTaskSourceChat}
	operations := []storage.TaskOperation{{
		ID: "conflict-op", ToolName: "file_write", Status: storage.TaskOperationFailed,
		NotStarted: true, ConflictVersion: "conflict-version",
	}}
	review := &storage.TaskOperationReviewDecision{
		CircuitBreaker: storage.RunFailureOperationFailedRepeated, AllowSupplement: true,
	}
	projection := ProjectRecoveryWithReview(task, nil, operations, nil, review)
	if projection.Kind != RecoveryReviewOperations || projection.PrimaryAction != TaskActionReview ||
		projection.ReasonCode != string(storage.RunFailureWriteConflict) || !slices.Contains(projection.AllowedActions, TaskActionReview) {
		t.Fatalf("write conflict projection hidden by circuit: %+v", projection)
	}
}

func TestProjectRecoveryNonCircuitInspectFailureKeepsSystemActions(t *testing.T) {
	task := &storage.ConversationTask{
		State: storage.ConversationTaskReady, Source: storage.ConversationTaskSourceChat,
		StopReason: storage.RunStopTemporaryFailure,
	}
	for _, code := range []storage.RunFailureCode{
		storage.RunFailureInternal, storage.RunFailureUsagePersistence,
		storage.RunFailureOperationEvidence, storage.RunFailureToolBatchFailed,
	} {
		projection := ProjectRecovery(task, nil, nil, &storage.Run{FailureCode: string(code), Status: storage.RunFailed})
		if projection.Kind != RecoveryInspectFailure || projection.ReasonCode != string(code) {
			t.Fatalf("system failure %s projection = %+v", code, projection)
		}
		for _, action := range projection.AllowedActions {
			if action == TaskActionContinue {
				t.Fatalf("inspect_failure %s offered continue: %+v", code, projection)
			}
		}
	}
}

func TestProjectRecoveryUsesSharedCircuitBreakerDecision(t *testing.T) {
	task := &storage.ConversationTask{State: storage.ConversationTaskReady, Source: storage.ConversationTaskSourceChat}
	op := storage.TaskOperation{ToolName: "file_write", Status: storage.TaskOperationFailed, NotStarted: true}
	review := storage.TaskOperationReviewDecision{
		CircuitBreaker: storage.RunFailureWriteRejectedRepeated, AllowSupplement: true,
	}
	projection := ProjectRecoveryWithReview(task, nil, []storage.TaskOperation{op}, nil, &review)
	if projection.Kind != RecoveryInspectFailure || projection.ReasonCode != string(storage.RunFailureWriteRejectedRepeated) ||
		!slices.Equal(projection.AllowedActions, []TaskAction{TaskActionViewRun, TaskActionSupplement, TaskActionEnd}) {
		t.Fatalf("projection = %+v", projection)
	}
}

func TestProjectTaskRecoveryGeneralCircuitAllowsExplicitSupplement(t *testing.T) {
	task := storage.ConversationTask{
		ID:        "task-1",
		ProjectID: "project-1",
		State:     storage.ConversationTaskNeedsReview,
		Source:    storage.ConversationTaskSourceChat,
	}
	operations := []storage.TaskOperation{
		{
			ID:       "operation-1",
			ToolName: "shell",
			Status:   storage.TaskOperationFailed,
			Evidence: "exit status 1",
		},
	}
	review := &storage.TaskOperationReviewDecision{
		CircuitBreaker:  storage.RunFailureOperationFailedRepeated,
		AllowSupplement: true,
	}

	got := ProjectRecoveryWithReview(&task, nil, operations, nil, review)

	for _, action := range []TaskAction{TaskActionViewRun, TaskActionSupplement, TaskActionEnd} {
		if !slices.Contains(got.AllowedActions, action) {
			t.Fatalf("allowed actions = %v, want %v", got.AllowedActions, action)
		}
	}
}

func TestProjectRecoveryNewFailureCodeKinds(t *testing.T) {
	task := &storage.ConversationTask{State: storage.ConversationTaskReady, Source: storage.ConversationTaskSourceChat}
	items := []storage.WorkItem{{ID: "one", Status: storage.WorkItemPending}}

	for _, code := range []storage.RunFailureCode{storage.RunFailureProviderTLS} {
		projection := ProjectRecovery(task, items, nil, &storage.Run{FailureCode: string(code), Status: storage.RunFailed})
		if projection.Kind != RecoveryFixConfiguration || projection.PrimaryAction != TaskActionOpenSettings ||
			projection.ReasonCode != string(code) ||
			!slices.Equal(projection.AllowedActions, []TaskAction{TaskActionOpenSettings, TaskActionViewRun, TaskActionEnd}) {
			t.Fatalf("fix_configuration code %s projection = %+v", code, projection)
		}
	}

	for _, code := range []storage.RunFailureCode{
		storage.RunFailureOperationEvidenceNotStarted, storage.RunFailureOperationEvidenceUnconfirmed,
	} {
		projection := ProjectRecovery(task, items, nil, &storage.Run{FailureCode: string(code), Status: storage.RunFailed})
		if projection.Kind != RecoveryInspectFailure || projection.PrimaryAction != TaskActionViewRun ||
			projection.ReasonCode != string(code) ||
			!slices.Equal(projection.AllowedActions, []TaskAction{TaskActionViewRun, TaskActionSupplement, TaskActionEnd}) {
			t.Fatalf("inspect_failure code %s projection = %+v", code, projection)
		}
		// 已发生写入/结果未确认且存在可能副作用的操作时，不提供补充信息盲目推进。
		sideEffectOps := []storage.TaskOperation{{ToolName: "file_write", Status: storage.TaskOperationFailed}}
		projection = ProjectRecovery(task, items, sideEffectOps, &storage.Run{FailureCode: string(code), Status: storage.RunFailed})
		if projection.Kind != RecoveryInspectFailure || slices.Contains(projection.AllowedActions, TaskActionContinue) ||
			slices.Contains(projection.AllowedActions, TaskActionSupplement) {
			t.Fatalf("side-effect inspect_failure %s projection = %+v", code, projection)
		}
	}

	for _, code := range []storage.RunFailureCode{
		storage.RunFailurePlanReadOnly, storage.RunFailureContextLoadFailed, storage.RunFailureRunPrepareFailed,
	} {
		projection := ProjectRecovery(task, items, nil, &storage.Run{FailureCode: string(code), Status: storage.RunFailed})
		if projection.Kind != RecoveryContinueWork || projection.PrimaryAction != TaskActionContinue ||
			projection.ReasonCode != string(code) ||
			!slices.Equal(projection.AllowedActions, []TaskAction{TaskActionContinue, TaskActionSupplement, TaskActionViewRun, TaskActionEnd}) {
			t.Fatalf("continue_work code %s projection = %+v", code, projection)
		}
	}
}
