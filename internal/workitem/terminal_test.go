package workitem

import (
	"strings"
	"testing"

	"walle-agent/internal/storage"
)

func TestTaskTerminalExhaustiveCompletionWhitelist(t *testing.T) {
	whitelist := []storage.RunFailureCode{
		storage.RunFailureProviderRateLimit, storage.RunFailureProviderTimeout,
		storage.RunFailureProviderNetwork, storage.RunFailureProviderServer,
		storage.RunFailureContextWindow, storage.RunFailureContextSummary,
		storage.RunFailureIterationLimit, storage.RunFailureNoProgress,
	}
	hardBlocks := []storage.RunFailureCode{
		storage.RunFailureInternal, storage.RunFailureOperationEvidence,
		storage.RunFailureOperationEvidenceNotStarted, storage.RunFailureOperationEvidenceUnconfirmed,
		storage.RunFailureUsagePersistence, storage.RunFailureToolBatchFailed,
		storage.RunFailureProviderAuth, storage.RunFailureProviderQuota,
		storage.RunFailureInvalidRequest, storage.RunFailureModelNotFound,
		storage.RunFailureModelRouteChanged, storage.RunFailureProviderTLS,
		storage.RunFailurePlanReadOnly, storage.RunFailureContextLoadFailed, storage.RunFailureRunPrepareFailed,
	}
	base := func(code storage.RunFailureCode, status string) storage.TaskTerminalFacts {
		return storage.TaskTerminalFacts{
			TaskLinked: true, RunStatus: status, RunSource: storage.RunSourceChat,
			TaskSource: storage.ConversationTaskSourceChat, FailureCode: code,
			CompletionRecorded: true, CompletionEvidenceReady: true, CompletionEvidenceInvalid: false,
		}
	}
	for _, code := range whitelist {
		for _, status := range []string{storage.RunDone, storage.RunFailed} {
			got := DecideTaskTerminal(base(code, status))
			if got.State != storage.ConversationTaskCompleted || got.StopReason != "" {
				t.Fatalf("whitelist code %s status %s blocked valid completion: %+v", code, status, got)
			}
		}
		// 附带条件不满足时不得放行。
		notReady := base(code, storage.RunFailed)
		notReady.CompletionEvidenceReady = false
		if got := DecideTaskTerminal(notReady); got.State == storage.ConversationTaskCompleted {
			t.Fatalf("%s completed with unready evidence", code)
		}
		invalid := base(code, storage.RunFailed)
		invalid.CompletionEvidenceInvalid = true
		if got := DecideTaskTerminal(invalid); got.State == storage.ConversationTaskCompleted {
			t.Fatalf("%s completed with invalid evidence", code)
		}
		unknown := base(code, storage.RunFailed)
		unknown.UnknownEffect = true
		if got := DecideTaskTerminal(unknown); got.State != storage.ConversationTaskNeedsReview {
			t.Fatalf("%s bypassed unknown effect: %+v", code, got)
		}
		conflict := base(code, storage.RunFailed)
		conflict.StopReason = storage.RunStopWriteConflict
		if got := DecideTaskTerminal(conflict); got.State != storage.ConversationTaskNeedsReview {
			t.Fatalf("%s bypassed write conflict stop: %+v", code, got)
		}
		circuit := base(code, storage.RunFailed)
		review := storage.TaskOperationReviewDecision{CircuitBreaker: storage.RunFailureOperationFailedRepeated}
		circuit.OperationReview = &review
		if got := DecideTaskTerminal(circuit); got.State != storage.ConversationTaskReady || got.StopReason != storage.RunStopNoProgress {
			t.Fatalf("%s bypassed unresolved circuit: %+v", code, got)
		}
		for _, runStatus := range []string{storage.RunCancelled, storage.RunInterrupted, storage.RunRunning} {
			cancelled := base(code, runStatus)
			if got := DecideTaskTerminal(cancelled); got.State == storage.ConversationTaskCompleted {
				t.Fatalf("%s completed non-done/failed run status %s", code, runStatus)
			}
		}
		goal := base(code, storage.RunFailed)
		goal.TaskSource = storage.ConversationTaskSourceGoal
		if got := DecideTaskTerminal(goal); got.State == storage.ConversationTaskCompleted {
			t.Fatalf("%s completed goal task via chat whitelist", code)
		}
	}
	for _, code := range hardBlocks {
		for _, status := range []string{storage.RunDone, storage.RunFailed} {
			if got := DecideTaskTerminal(base(code, status)); got.State == storage.ConversationTaskCompleted {
				t.Fatalf("hard failure code %s (status %s) allowed completion", code, status)
			}
		}
	}
}

func TestDecideTaskTerminalMatrix(t *testing.T) {
	base := storage.TaskTerminalFacts{
		TaskLinked: true,
		RunStatus:  storage.RunFailed,
		RunSource:  storage.RunSourceChat,
		TaskSource: storage.ConversationTaskSourceChat,
		StopReason: storage.RunStopTemporaryFailure,
	}
	tests := []struct {
		name   string
		mutate func(*storage.TaskTerminalFacts)
		want   storage.TaskTerminalDecision
	}{
		{name: "失败保留续作", want: storage.TaskTerminalDecision{State: storage.ConversationTaskReady, StopReason: storage.RunStopTemporaryFailure}},
		{name: "缺少完成证据", mutate: func(f *storage.TaskTerminalFacts) {
			f.RunStatus = storage.RunDone
			f.StopReason = ""
			f.CompletionEvidenceReady = true
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskReady}},
		{name: "完成证据未通过", mutate: func(f *storage.TaskTerminalFacts) {
			f.RunStatus = storage.RunDone
			f.StopReason = ""
			f.CompletionRecorded = true
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskReady}},
		{name: "执行失败码阻止完成候选", mutate: func(f *storage.TaskTerminalFacts) {
			f.RunStatus = storage.RunDone
			f.StopReason = ""
			f.CompletionRecorded = true
			f.CompletionEvidenceReady = true
			f.FailureCode = storage.RunFailureOperationEvidence
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskReady}},
		{name: "执行失败码阻止空清单记账", mutate: func(f *storage.TaskTerminalFacts) {
			f.RunStatus = storage.RunDone
			f.StopReason = ""
			f.ChecklistEmpty = true
			f.OperationsSettled = true
			f.FailureCode = storage.RunFailureToolBatchFailed
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskReady}},
		{name: "终态复核同键熔断阻止完成", mutate: func(f *storage.TaskTerminalFacts) {
			f.RunStatus = storage.RunDone
			f.StopReason = ""
			f.CompletionRecorded = true
			f.CompletionEvidenceReady = true
			review := storage.TaskOperationReviewDecision{CircuitBreaker: storage.RunFailureOperationFailedRepeated}
			f.OperationReview = &review
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskReady, StopReason: storage.RunStopNoProgress}},
		{name: "明确完成证据", mutate: func(f *storage.TaskTerminalFacts) {
			f.RunStatus = storage.RunDone
			f.StopReason = ""
			f.CompletionRecorded = true
			f.CompletionEvidenceReady = true
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskCompleted}},
		{name: "完成证据在后续 Run 失败后仍完成", mutate: func(f *storage.TaskTerminalFacts) {
			f.CompletionRecorded = true
			f.CompletionEvidenceReady = true
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskCompleted}},
		{name: "后续失败使完成证据无效时保持待继续", mutate: func(f *storage.TaskTerminalFacts) {
			f.CompletionRecorded = true
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskReady, StopReason: storage.RunStopTemporaryFailure}},
		{name: "空清单成功且操作确定结束记账", mutate: func(f *storage.TaskTerminalFacts) {
			f.RunStatus = storage.RunDone
			f.StopReason = ""
			f.ChecklistEmpty = true
			f.OperationsSettled = true
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskEnded}},
		{name: "空清单含成功文件写入不自动结束", mutate: func(f *storage.TaskTerminalFacts) {
			f.RunStatus = storage.RunDone
			f.StopReason = ""
			f.ChecklistEmpty = true
			f.OperationsSettled = true
			f.HasSuccessfulFileWrite = true
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskReady}},
		{name: "空清单成功但有未决操作", mutate: func(f *storage.TaskTerminalFacts) {
			f.RunStatus = storage.RunDone
			f.StopReason = ""
			f.ChecklistEmpty = true
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskReady}},
		{name: "空清单显式完成优先于结束记账", mutate: func(f *storage.TaskTerminalFacts) {
			f.RunStatus = storage.RunDone
			f.StopReason = ""
			f.ChecklistEmpty = true
			f.OperationsSettled = true
			f.CompletionRecorded = true
			f.CompletionEvidenceReady = true
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskCompleted}},
		{name: "非空清单成功不推定结束", mutate: func(f *storage.TaskTerminalFacts) {
			f.RunStatus = storage.RunDone
			f.StopReason = ""
			f.OperationsSettled = true
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskReady}},
		{name: "空清单失败不自动结束", mutate: func(f *storage.TaskTerminalFacts) {
			f.ChecklistEmpty = true
			f.OperationsSettled = true
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskReady, StopReason: storage.RunStopTemporaryFailure}},
		{name: "空清单带停因不自动结束", mutate: func(f *storage.TaskTerminalFacts) {
			f.RunStatus = storage.RunDone
			f.ChecklistEmpty = true
			f.OperationsSettled = true
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskReady, StopReason: storage.RunStopTemporaryFailure}},
		{name: "其他来源不推定完成", mutate: func(f *storage.TaskTerminalFacts) {
			f.RunStatus = storage.RunDone
			f.TaskSource = storage.ConversationTaskSourcePlan
			f.StopReason = ""
			f.CompletionRecorded = true
			f.CompletionEvidenceReady = true
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskReady}},
		{name: "未知副作用", mutate: func(f *storage.TaskTerminalFacts) {
			f.UnknownEffect = true
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskNeedsReview, StopReason: storage.RunStopUnknownEffect, ClearBaseline: true}},
		{name: "目录变化优先于未知副作用", mutate: func(f *storage.TaskTerminalFacts) {
			f.StopReason = storage.RunStopScopeChanged
			f.UnknownEffect = true
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskNeedsReview, StopReason: storage.RunStopScopeChanged, ClearBaseline: true}},
		{name: "检查点不可用保留原停因与基线且不完成", mutate: func(f *storage.TaskTerminalFacts) {
			f.CheckpointUnavailable = true
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskReady, StopReason: storage.RunStopTemporaryFailure, ClearBaseline: false}},
		{name: "已完成Run终态发现目录身份变化仅任务复核", mutate: func(f *storage.TaskTerminalFacts) {
			f.RunStatus = storage.RunDone
			f.StopReason = ""
			f.CheckpointScopeChanged = true
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskNeedsReview, StopReason: storage.RunStopScopeChanged, ClearBaseline: false}},
		{name: "计划生成等待确认", mutate: func(f *storage.TaskTerminalFacts) {
			f.RunStatus = storage.RunDone
			f.RunSource = storage.RunSourcePlanGeneration
			f.TaskSource = storage.ConversationTaskSourcePlan
			f.StopReason = ""
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskAwaitingPlan}},
		{name: "非续作停因仍可收尾已关联任务", mutate: func(f *storage.TaskTerminalFacts) {
			f.StopReason = storage.RunStopBudgetExhausted
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskReady, StopReason: storage.RunStopBudgetExhausted}},
		{name: "未关联任务不为普通成功补建", mutate: func(f *storage.TaskTerminalFacts) {
			f.TaskLinked = false
			f.CanAdopt = true
			f.RunStatus = storage.RunDone
			f.StopReason = ""
		}, want: storage.TaskTerminalDecision{}},
		{name: "取消可为运行中旧执行建立任务", mutate: func(f *storage.TaskTerminalFacts) {
			f.TaskLinked = false
			f.CanAdopt = true
			f.StopReason = storage.RunStopUserCancelled
		}, want: storage.TaskTerminalDecision{State: storage.ConversationTaskReady, StopReason: storage.RunStopUserCancelled}},
		{name: "未关联任务必须有原始消息", mutate: func(f *storage.TaskTerminalFacts) {
			f.TaskLinked = false
			f.StopReason = storage.RunStopUserCancelled
		}, want: storage.TaskTerminalDecision{}},
		{name: "未关联任务不采用预算终止", mutate: func(f *storage.TaskTerminalFacts) {
			f.TaskLinked = false
			f.CanAdopt = true
			f.StopReason = storage.RunStopBudgetExhausted
		}, want: storage.TaskTerminalDecision{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			facts := base
			if tt.mutate != nil {
				tt.mutate(&facts)
			}
			if got := DecideTaskTerminal(facts); got != tt.want {
				t.Fatalf("DecideTaskTerminal(%+v) = %+v, want %+v", facts, got, tt.want)
			}
		})
	}
}

func TestDecideTaskOperationMatrix(t *testing.T) {
	tests := []struct {
		name       string
		from, to   storage.TaskOperationStatus
		resolution bool
		same       bool
		accepted   bool
		superseded bool
		unknown    bool
		notStarted bool
		conflict   string
		review     bool
		stop       storage.RunStopReason
		want       storage.TaskOperationDecision
	}{
		{name: "相同回执幂等", from: storage.TaskOperationSucceeded, to: storage.TaskOperationSucceeded, same: true, want: storage.TaskOperationDecision{Allowed: true, Idempotent: true}},
		{name: "不同回执不能覆盖", from: storage.TaskOperationSucceeded, to: storage.TaskOperationFailed},
		{name: "等待中记录成功", from: storage.TaskOperationPending, to: storage.TaskOperationSucceeded, want: storage.TaskOperationDecision{Allowed: true}},
		{name: "等待中记录失败", from: storage.TaskOperationPending, to: storage.TaskOperationFailed, want: storage.TaskOperationDecision{Allowed: true}},
		{name: "等待中记录未知", from: storage.TaskOperationPending, to: storage.TaskOperationUnknown, want: storage.TaskOperationDecision{Allowed: true}},
		{name: "写前拒绝允许同键重试", from: storage.TaskOperationFailed, to: storage.TaskOperationPending, notStarted: true, want: storage.TaskOperationDecision{Allowed: true, RetryRejected: true}},
		{name: "真实失败不能自动重试", from: storage.TaskOperationFailed, to: storage.TaskOperationPending},
		{name: "工具不能直接核验", from: storage.TaskOperationPending, to: storage.TaskOperationVerifiedApplied},
		{name: "核验已生效", from: storage.TaskOperationUnknown, to: storage.TaskOperationVerifiedApplied, resolution: true, review: true, want: storage.TaskOperationDecision{Allowed: true}},
		{name: "核验未生效", from: storage.TaskOperationUnknown, to: storage.TaskOperationVerifiedNotApplied, resolution: true, review: true, want: storage.TaskOperationDecision{Allowed: true}},
		{name: "普通未知不能人工核验", from: storage.TaskOperationUnknown, to: storage.TaskOperationVerifiedApplied, resolution: true},
		{name: "未知结果允许重试", from: storage.TaskOperationUnknown, to: storage.TaskOperationRetryAuthorized, resolution: true, review: true, want: storage.TaskOperationDecision{Allowed: true}},
		{name: "未生效允许重试", from: storage.TaskOperationVerifiedNotApplied, to: storage.TaskOperationRetryAuthorized, resolution: true, review: true, want: storage.TaskOperationDecision{Allowed: true}},
		{name: "未生效无需重做", from: storage.TaskOperationVerifiedNotApplied, to: storage.TaskOperationNoRetryRequired, resolution: true, review: true, want: storage.TaskOperationDecision{Allowed: true}},
		{name: "普通未生效不能无需重做", from: storage.TaskOperationVerifiedNotApplied, to: storage.TaskOperationNoRetryRequired, resolution: true},
		{name: "写冲突失败允许重试", from: storage.TaskOperationFailed, to: storage.TaskOperationRetryAuthorized, resolution: true, notStarted: true, conflict: "v1", want: storage.TaskOperationDecision{Allowed: true}},
		{name: "普通失败不能人工重试", from: storage.TaskOperationFailed, to: storage.TaskOperationRetryAuthorized, resolution: true},
		{name: "等待中不能直接重试", from: storage.TaskOperationPending, to: storage.TaskOperationRetryAuthorized, resolution: true},
		{name: "写冲突接受失败", from: storage.TaskOperationFailed, to: storage.TaskOperationAcceptedFailure, resolution: true, notStarted: true, conflict: "v1", want: storage.TaskOperationDecision{Allowed: true, AcceptFailure: true}},
		{name: "unverified冲突允许接受失败", from: storage.TaskOperationFailed, to: storage.TaskOperationAcceptedFailure, resolution: true, notStarted: true, conflict: "unverified", want: storage.TaskOperationDecision{Allowed: true, AcceptFailure: true}},
		{name: "unverified冲突禁止重试授权", from: storage.TaskOperationFailed, to: storage.TaskOperationRetryAuthorized, resolution: true, notStarted: true, conflict: "unverified"},
		{name: "unverified冲突禁止替代", from: storage.TaskOperationFailed, to: storage.TaskOperationSuperseded, resolution: true, notStarted: true, conflict: "unverified"},
		{name: "普通失败不能用户接受", from: storage.TaskOperationFailed, to: storage.TaskOperationAcceptedFailure, resolution: true},
		{name: "用户不能裁决技术替代", from: storage.TaskOperationFailed, to: storage.TaskOperationSuperseded, resolution: true},
		{name: "已接受失败不能重复结算", from: storage.TaskOperationFailed, to: storage.TaskOperationSuperseded, resolution: true, accepted: true},
		{name: "已替代失败不能接受", from: storage.TaskOperationFailed, to: storage.TaskOperationAcceptedFailure, resolution: true, superseded: true},
		{name: "未知结果不能接受为失败", from: storage.TaskOperationUnknown, to: storage.TaskOperationAcceptedFailure, resolution: true},
		{name: "失败不能伪装成已生效", from: storage.TaskOperationFailed, to: storage.TaskOperationVerifiedApplied, resolution: true},
		{name: "未知副作用保持待核验", from: storage.TaskOperationUnknown, to: storage.TaskOperationVerifiedApplied, resolution: true, review: true, unknown: true, want: storage.TaskOperationDecision{Allowed: true}},
		{name: "目录未复核不能恢复任务", from: storage.TaskOperationUnknown, to: storage.TaskOperationVerifiedApplied, resolution: true, review: true, stop: storage.RunStopScopeChanged, want: storage.TaskOperationDecision{Allowed: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.resolution && tt.want.Allowed && !tt.unknown && tt.stop != storage.RunStopScopeChanged {
				tt.want.ResumeTask = true
			}
			got := DecideTaskOperation(storage.TaskOperationTransition{
				From: tt.from, To: tt.to, UserResolution: tt.resolution, SameEvidence: tt.same,
				AcceptedFailure: tt.accepted, Superseded: tt.superseded, UnknownEffect: tt.unknown, NotStarted: tt.notStarted,
				ConflictVersion: tt.conflict, ReviewRequired: tt.review, TaskStopReason: tt.stop,
			})
			if got != tt.want {
				t.Fatalf("DecideTaskOperation() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// 卡片上给出的每个用户决定都必须真实可落库（DecideTaskOperation 放行），杜绝“假按钮死锁”。
func TestOperationResolutionsAreAlwaysExecutableByDecideTaskOperation(t *testing.T) {
	operations := []storage.TaskOperation{
		{ToolName: "file_write", Status: storage.TaskOperationFailed, NotStarted: true, ConflictVersion: ""},
		{ToolName: "file_write", Status: storage.TaskOperationFailed, NotStarted: true, ConflictVersion: strings.Repeat("ab", 32)},
		{ToolName: "file_write", Status: storage.TaskOperationFailed, NotStarted: true, ConflictVersion: "missing"},
		{ToolName: "file_write", Status: storage.TaskOperationFailed, NotStarted: true, ConflictVersion: "unverified"},
		{ToolName: "shell_exec", Status: storage.TaskOperationUnknown, ReviewRequired: true},
		{ToolName: "file_write", Status: storage.TaskOperationVerifiedNotApplied, ReviewRequired: true},
	}
	for _, op := range operations {
		actions := OperationResolutions(op)
		if op.Status == storage.TaskOperationFailed && op.ConflictVersion == "" && len(actions) != 0 {
			t.Fatalf("ordinary write rejection must not offer per-row conflict buttons: %v", actions)
		}
		for _, action := range actions {
			transition := storage.TaskOperationTransition{
				From: op.Status, To: storage.TaskOperationStatus(action), UserResolution: true,
				AcceptedFailure: op.AcceptedFailure, Superseded: op.Superseded,
				NotStarted: op.NotStarted, ConflictVersion: op.ConflictVersion,
				ReviewRequired: op.ReviewRequired, ToolName: op.ToolName,
			}
			decision := DecideTaskOperation(transition)
			if !decision.Allowed {
				t.Fatalf("offered resolution %q rejected by DecideTaskOperation for op %+v", action, op)
			}
		}
	}
}
