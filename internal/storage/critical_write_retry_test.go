package storage

import (
	"database/sql"
	"errors"
	"testing"
	"time"
)

func TestSaveFinalizationRetriesTransientSQLiteErrors(t *testing.T) {
	for _, code := range []int{5, 6} {
		t.Run(DatabaseErrorKind(code), func(t *testing.T) {
			f := newTaskRepositoryFixture(t)
			prepared := prepareTaskTestRun(t, f, f.input("终态意图锁重试"))
			attempts, _ := useTransientSQLiteErrors(t, f, code, 1)
			input := FinishRunInput{
				RunID: prepared.Run.ID, ConversationID: f.conv.ID, AssistantMessageID: prepared.AssistantMessage.ID,
				MessageStatus: StatusDone,
			}
			if err := f.runs.SaveFinalization(t.Context(), input); err != nil {
				t.Fatalf("SaveFinalization() error = %v", err)
			}
			if got := attempts.Load(); got != 2 {
				t.Fatalf("transaction attempts = %d, want 2", got)
			}
			stored, err := f.runs.GetFinalization(t.Context(), f.conv.ID, prepared.Run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.Input.AssistantMessageID != input.AssistantMessageID || stored.Input.MessageStatus != input.MessageStatus {
				t.Fatalf("stored finalization = %+v", stored)
			}
			if err := f.runs.SaveFinalization(t.Context(), input); err != nil {
				t.Fatalf("duplicate SaveFinalization() error = %v", err)
			}
			var count int
			if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM run_finalizations WHERE run_id=?`, prepared.Run.ID).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 1 {
				t.Fatalf("finalization rows = %d, want 1", count)
			}
		})
	}
}

func TestSaveFinalizationStopsAfterTransientSQLiteBusyBudget(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	prepared := prepareTaskTestRun(t, f, f.input("终态意图重试耗尽"))
	attempts, _ := useTransientSQLiteErrors(t, f, 5, 3)
	err := f.runs.SaveFinalization(t.Context(), FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: f.conv.ID, AssistantMessageID: prepared.AssistantMessage.ID,
		MessageStatus: StatusDone,
	})
	if err == nil {
		t.Fatal("SaveFinalization() unexpectedly succeeded after busy budget exhausted")
	}
	if code, ok := DatabaseErrorCode(err); !ok || code&0xff != 5 {
		t.Fatalf("SaveFinalization() error = %v, want sqlite busy", err)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("transaction attempts = %d, want 3", got)
	}
	if _, err := f.runs.GetFinalization(t.Context(), f.conv.ID, prepared.Run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("failed SaveFinalization() left a durable intent: %v", err)
	}
	run, err := f.runs.Get(t.Context(), prepared.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != RunRunning {
		t.Fatalf("run status = %q, want running", run.Status)
	}
}

func TestBeginOperationRetriesTransientSQLiteErrorsWithStableAttempt(t *testing.T) {
	for _, code := range []int{5, 6} {
		t.Run(DatabaseErrorKind(code), func(t *testing.T) {
			f := newTaskRepositoryFixture(t)
			prepared := prepareTaskTestRun(t, f, f.input("操作登记锁重试"))
			attempts, _ := useTransientSQLiteErrors(t, f, code, 1)
			operation, err := f.items.BeginOperation(t.Context(), TaskOperationInput{
				ConversationID: f.conv.ID, RunID: prepared.Run.ID, OperationKey: "critical-write",
				ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec", ToolVersion: "v1", Scope: f.conv.WorkspacePath,
			})
			if err != nil {
				t.Fatalf("BeginOperation() error = %v", err)
			}
			if got := attempts.Load(); got != 2 {
				t.Fatalf("transaction attempts = %d, want 2", got)
			}
			if operation.AttemptID == "" {
				t.Fatal("BeginOperation() returned an empty attempt ID")
			}
			operations, err := f.tasks.ListOperations(t.Context(), f.conv.ID, operation.TaskID)
			if err != nil {
				t.Fatal(err)
			}
			if len(operations) != 1 || operations[0].ID != operation.ID || operations[0].AttemptID != operation.AttemptID {
				t.Fatalf("operations = %+v", operations)
			}
			var count int
			if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_attempts WHERE operation_id=? AND id=?`, operation.ID, operation.AttemptID).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 1 {
				t.Fatalf("attempt rows = %d, want 1", count)
			}
		})
	}
}

func TestBeginOperationStopsAfterTransientSQLiteBusyBudget(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	prepared := prepareTaskTestRun(t, f, f.input("操作登记重试耗尽"))
	attempts, _ := useTransientSQLiteErrors(t, f, 5, 3)
	_, err := f.items.BeginOperation(t.Context(), TaskOperationInput{
		ConversationID: f.conv.ID, RunID: prepared.Run.ID, OperationKey: "critical-write",
		ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec", ToolVersion: "v1", Scope: f.conv.WorkspacePath,
	})
	if err == nil {
		t.Fatal("BeginOperation() unexpectedly succeeded after busy budget exhausted")
	}
	if code, ok := DatabaseErrorCode(err); !ok || code&0xff != 5 {
		t.Fatalf("BeginOperation() error = %v, want sqlite busy", err)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("transaction attempts = %d, want 3", got)
	}
	var operations, attemptsCount int
	if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_operations WHERE run_id=?`, prepared.Run.ID).Scan(&operations); err != nil {
		t.Fatal(err)
	}
	if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_attempts WHERE run_id=?`, prepared.Run.ID).Scan(&attemptsCount); err != nil {
		t.Fatal(err)
	}
	if operations != 0 || attemptsCount != 0 {
		t.Fatalf("failed BeginOperation() left rows: operations=%d attempts=%d", operations, attemptsCount)
	}
}

func TestRecordCompletionRetriesTransientSQLiteErrorsAndRemainsIdempotent(t *testing.T) {
	for _, code := range []int{5, 6} {
		t.Run(DatabaseErrorKind(code), func(t *testing.T) {
			f := newTaskRepositoryFixture(t)
			prepared := prepareTaskTestRun(t, f, f.input("完成证据锁重试"))
			input := TaskCompletionInput{
				RequestID: "completion-retry", ExpectedRevision: f.completionRevision(t, prepared.Run.ID), Summary: "已完成",
			}
			attempts, _ := useTransientSQLiteErrors(t, f, code, 1)
			completion, err := f.items.RecordCompletion(t.Context(), f.conv.ID, prepared.Run.ID, input)
			if err != nil {
				t.Fatalf("RecordCompletion() error = %v", err)
			}
			if got := attempts.Load(); got != 2 {
				t.Fatalf("transaction attempts = %d, want 2", got)
			}
			replay, err := f.items.RecordCompletion(t.Context(), f.conv.ID, prepared.Run.ID, input)
			if err != nil {
				t.Fatalf("duplicate RecordCompletion() error = %v", err)
			}
			if replay.ID != completion.ID {
				t.Fatalf("duplicate completion ID = %q, want %q", replay.ID, completion.ID)
			}

			type reply struct {
				completion *TaskCompletion
				err        error
			}
			start := make(chan struct{})
			done := make(chan reply, 2)
			for range 2 {
				go func() {
					<-start
					row, err := f.items.RecordCompletion(t.Context(), f.conv.ID, prepared.Run.ID, input)
					done <- reply{completion: row, err: err}
				}()
			}
			close(start)
			first, second := <-done, <-done
			if first.err != nil || second.err != nil || first.completion.ID != completion.ID || second.completion.ID != completion.ID {
				t.Fatalf("concurrent duplicate completion = %+v / %+v", first, second)
			}
			var count int
			if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_completions WHERE run_id=?`, prepared.Run.ID).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 1 {
				t.Fatalf("completion rows = %d, want 1", count)
			}
		})
	}
}

func TestRecordCompletionStopsAfterTransientSQLiteBusyBudget(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	prepared := prepareTaskTestRun(t, f, f.input("完成证据重试耗尽"))
	input := TaskCompletionInput{
		RequestID: "completion-retry", ExpectedRevision: f.completionRevision(t, prepared.Run.ID), Summary: "已完成",
	}
	attempts, _ := useTransientSQLiteErrors(t, f, 5, 3)
	if _, err := f.items.RecordCompletion(t.Context(), f.conv.ID, prepared.Run.ID, input); err == nil {
		t.Fatal("RecordCompletion() unexpectedly succeeded after busy budget exhausted")
	} else if code, ok := DatabaseErrorCode(err); !ok || code&0xff != 5 {
		t.Fatalf("RecordCompletion() error = %v, want sqlite busy", err)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("transaction attempts = %d, want 3", got)
	}
	var count int
	if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_completions WHERE run_id=?`, prepared.Run.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("completion rows = %d, want 0", count)
	}
	if got := f.completionRevision(t, prepared.Run.ID); got != input.ExpectedRevision {
		t.Fatalf("task revision = %d, want %d", got, input.ExpectedRevision)
	}
}

func TestUsageAttemptWritesRetryTransientSQLiteErrors(t *testing.T) {
	for _, code := range []int{5, 6} {
		t.Run(DatabaseErrorKind(code), func(t *testing.T) {
			t.Run("begin", func(t *testing.T) {
				f := newTaskRepositoryFixture(t)
				prepared := prepareTaskTestRun(t, f, f.input("计量登记锁重试"))
				attempts, _ := useTransientSQLiteErrors(t, f, code, 1)
				usage := NewUsageRepo(f.db)
				start := time.Now().UTC()
				row, err := usage.BeginAttempt(t.Context(), BeginUsageAttemptInput{
					ID: "attempt-begin", LogicalRequestID: "logical-begin", RunID: prepared.Run.ID,
					ProviderID: "p", Model: "m", Purpose: UsagePurposeWork, StartedAt: start,
				})
				if err != nil {
					t.Fatalf("BeginAttempt() error = %v", err)
				}
				if got := attempts.Load(); got != 2 || row.State != UsageAttemptPrepared {
					t.Fatalf("attempts=%d row=%+v", got, row)
				}
				var count int
				if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM model_usage_attempts WHERE id=?`, row.ID).Scan(&count); err != nil {
					t.Fatal(err)
				}
				if count != 1 {
					t.Fatalf("usage rows = %d, want 1", count)
				}
			})

			t.Run("dispatch", func(t *testing.T) {
				f := newTaskRepositoryFixture(t)
				prepared := prepareTaskTestRun(t, f, f.input("计量派发锁重试"))
				start := time.Now().UTC()
				usage := NewUsageRepo(f.db)
				started, err := usage.BeginAttempt(t.Context(), BeginUsageAttemptInput{
					ID: "attempt-dispatch", LogicalRequestID: "logical-dispatch", RunID: prepared.Run.ID,
					ProviderID: "p", Model: "m", Purpose: UsagePurposeWork, StartedAt: start,
				})
				if err != nil {
					t.Fatal(err)
				}
				attempts, _ := useTransientSQLiteErrors(t, f, code, 1)
				usage = NewUsageRepo(f.db)
				row, err := usage.MarkAttemptDispatched(t.Context(), started.ID, start)
				if err != nil {
					t.Fatalf("MarkAttemptDispatched() error = %v", err)
				}
				if got := attempts.Load(); got != 2 || row.State != UsageAttemptDispatched || row.Revision != started.Revision+1 {
					t.Fatalf("attempts=%d row=%+v started=%+v", got, row, started)
				}
				var count int
				if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM model_usage_attempts WHERE id=?`, row.ID).Scan(&count); err != nil {
					t.Fatal(err)
				}
				if count != 1 {
					t.Fatalf("usage rows = %d, want 1", count)
				}
			})

			t.Run("finish", func(t *testing.T) {
				f := newTaskRepositoryFixture(t)
				prepared := prepareTaskTestRun(t, f, f.input("计量回执锁重试"))
				start := time.Now().UTC()
				usage := NewUsageRepo(f.db)
				started, err := usage.BeginAttempt(t.Context(), BeginUsageAttemptInput{
					ID: "attempt-finish", LogicalRequestID: "logical-finish", RunID: prepared.Run.ID,
					ProviderID: "p", Model: "m", Purpose: UsagePurposeWork, StartedAt: start,
				})
				if err != nil {
					t.Fatal(err)
				}
				dispatched, err := usage.MarkAttemptDispatched(t.Context(), started.ID, start)
				if err != nil {
					t.Fatal(err)
				}
				attempts, _ := useTransientSQLiteErrors(t, f, code, 1)
				usage = NewUsageRepo(f.db)
				receipt := FinishUsageAttemptInput{
					ID: started.ID, State: UsageAttemptCompleted, FinishedAt: start.Add(time.Second),
					Tokens: UsageTokenCounts{Input: usagePtr(int64(3)), Output: usagePtr(int64(2))},
				}
				row, err := usage.FinishAttempt(t.Context(), receipt)
				if err != nil {
					t.Fatalf("FinishAttempt() error = %v", err)
				}
				if got := attempts.Load(); got != 2 || row.State != UsageAttemptCompleted || row.Revision != dispatched.Revision+1 {
					t.Fatalf("attempts=%d row=%+v dispatched=%+v", got, row, dispatched)
				}
				replay, err := usage.FinishAttempt(t.Context(), receipt)
				if err != nil {
					t.Fatalf("duplicate FinishAttempt() error = %v", err)
				}
				if !replay.Replayed || replay.Revision != row.Revision {
					t.Fatalf("duplicate receipt = %+v, want replayed revision %d", replay, row.Revision)
				}
				var count int
				if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM model_usage_attempts WHERE id=?`, row.ID).Scan(&count); err != nil {
					t.Fatal(err)
				}
				if count != 1 {
					t.Fatalf("usage rows = %d, want 1", count)
				}
			})
		})
	}
}

func TestUsageAttemptFinishStopsAfterTransientSQLiteBusyBudget(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	prepared := prepareTaskTestRun(t, f, f.input("计量回执重试耗尽"))
	start := time.Now().UTC()
	usage := NewUsageRepo(f.db)
	started, err := usage.BeginAttempt(t.Context(), BeginUsageAttemptInput{
		ID: "attempt-finish-budget", LogicalRequestID: "logical-finish-budget", RunID: prepared.Run.ID,
		ProviderID: "p", Model: "m", Purpose: UsagePurposeWork, StartedAt: start,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := usage.MarkAttemptDispatched(t.Context(), started.ID, start); err != nil {
		t.Fatal(err)
	}
	attempts, _ := useTransientSQLiteErrors(t, f, 5, 3)
	usage = NewUsageRepo(f.db)
	_, err = usage.FinishAttempt(t.Context(), FinishUsageAttemptInput{
		ID: started.ID, State: UsageAttemptCompleted, FinishedAt: start.Add(time.Second),
	})
	if err == nil {
		t.Fatal("FinishAttempt() unexpectedly succeeded after busy budget exhausted")
	}
	if code, ok := DatabaseErrorCode(err); !ok || code&0xff != 5 {
		t.Fatalf("FinishAttempt() error = %v, want sqlite busy", err)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("transaction attempts = %d, want 3", got)
	}
	var state string
	var finishedAt sql.NullTime
	if err := f.db.SQL.QueryRow(`SELECT state,finished_at FROM model_usage_attempts WHERE id=?`, started.ID).Scan(&state, &finishedAt); err != nil {
		t.Fatal(err)
	}
	if state != UsageAttemptDispatched || finishedAt.Valid {
		t.Fatalf("attempt after exhausted retry = state %q finished %v", state, finishedAt)
	}
}

func TestRetryFinalizationRejectsChangedUsageMetrics(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	prepared := prepareTaskTestRun(t, f, f.input("终态用量意图"))
	start := time.Now().UTC()
	input := FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: f.conv.ID, AssistantMessageID: prepared.AssistantMessage.ID,
		MessageStatus: StatusDone, UsageMetrics: &RunUsageMetricsInput{StartedAt: start, ElapsedMS: usagePtr(int64(1000))},
	}
	if err := f.runs.SaveFinalization(t.Context(), input); err != nil {
		t.Fatal(err)
	}
	changed := input
	changed.UsageMetrics = &RunUsageMetricsInput{StartedAt: start, ElapsedMS: usagePtr(int64(2000))}
	if _, err := f.runs.RetryFinalization(t.Context(), f.conv.ID, prepared.Run.ID, &changed); !errors.Is(err, ErrFinalizationConflict) {
		t.Fatalf("changed usage intent error = %v", err)
	}
	stored, err := f.runs.GetFinalization(t.Context(), f.conv.ID, prepared.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Input.UsageMetrics == nil || stored.Input.UsageMetrics.ElapsedMS == nil || *stored.Input.UsageMetrics.ElapsedMS != 1000 {
		t.Fatalf("stored usage intent changed: %+v", stored.Input.UsageMetrics)
	}
}

func TestRecordFinalizationFailureRequiresDurableIntent(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	prepared := prepareTaskTestRun(t, f, f.input("终态失败计数"))
	input := FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: f.conv.ID, AssistantMessageID: prepared.AssistantMessage.ID,
		MessageStatus: StatusError, FailureCode: string(RunFailureInternal),
	}
	if err := f.runs.SaveFinalization(t.Context(), input); err != nil {
		t.Fatal(err)
	}
	if err := f.runs.RecordFinalizationFailure(t.Context(), f.conv.ID, prepared.Run.ID, RunFailureTerminalPersistence); err != nil {
		t.Fatal(err)
	}
	stored, err := f.runs.GetFinalization(t.Context(), f.conv.ID, prepared.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Attempts != 1 || stored.FailureCode != RunFailureTerminalPersistence {
		t.Fatalf("recorded failure = %+v", stored)
	}
	other := prepareTaskTestRun(t, f, f.input("没有终态意图"))
	if err := f.runs.RecordFinalizationFailure(t.Context(), f.conv.ID, other.Run.ID, RunFailureTerminalPersistence); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing finalization error = %v", err)
	}
}

func TestBeginOperationReplaysCommittedAttemptAfterLostCommitResponse(t *testing.T) {
	for _, code := range []int{5, 6} {
		t.Run(DatabaseErrorKind(code), func(t *testing.T) {
			f := newTaskRepositoryFixture(t)
			prepared := prepareTaskTestRun(t, f, f.input("操作登记回包丢失"))
			commitAttempts, _ := useTransientSQLiteCommitErrors(t, f, code, 1)
			operation, err := f.items.BeginOperation(t.Context(), TaskOperationInput{
				ConversationID: f.conv.ID, RunID: prepared.Run.ID, OperationKey: "lost-commit",
				ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec", ToolVersion: "v1", Scope: f.conv.WorkspacePath,
			})
			if err != nil {
				t.Fatalf("BeginOperation() error = %v", err)
			}
			if got := commitAttempts.Load(); got != 2 {
				t.Fatalf("commit attempts = %d, want 2", got)
			}
			if operation.AttemptID == "" {
				t.Fatal("replayed operation has an empty attempt ID")
			}
			var operations, attempts int
			if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_operations WHERE run_id=?`, prepared.Run.ID).Scan(&operations); err != nil {
				t.Fatal(err)
			}
			if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_attempts WHERE run_id=?`, prepared.Run.ID).Scan(&attempts); err != nil {
				t.Fatal(err)
			}
			if operations != 1 || attempts != 1 {
				t.Fatalf("lost commit left duplicate rows: operations=%d attempts=%d", operations, attempts)
			}
		})
	}
}

func TestRecordCompletionReplaysCommittedCandidateAfterLostCommitResponse(t *testing.T) {
	for _, code := range []int{5, 6} {
		t.Run(DatabaseErrorKind(code), func(t *testing.T) {
			f := newTaskRepositoryFixture(t)
			prepared := prepareTaskTestRun(t, f, f.input("完成证据回包丢失"))
			input := TaskCompletionInput{
				RequestID: "completion-lost-commit", ExpectedRevision: f.completionRevision(t, prepared.Run.ID), Summary: "已完成",
			}
			commitAttempts, _ := useTransientSQLiteCommitErrors(t, f, code, 1)
			completion, err := f.items.RecordCompletion(t.Context(), f.conv.ID, prepared.Run.ID, input)
			if err != nil {
				t.Fatalf("RecordCompletion() error = %v", err)
			}
			if got := commitAttempts.Load(); got != 2 {
				t.Fatalf("commit attempts = %d, want 2", got)
			}
			var storedID string
			if err := f.db.SQL.QueryRow(`SELECT id FROM conversation_task_completions WHERE run_id=?`, prepared.Run.ID).Scan(&storedID); err != nil {
				t.Fatal(err)
			}
			if storedID != completion.ID {
				t.Fatalf("completion ID = %q, stored %q", completion.ID, storedID)
			}
			var count int
			if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_completions WHERE run_id=?`, prepared.Run.ID).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 1 {
				t.Fatalf("completion rows = %d, want 1", count)
			}
		})
	}
}

func TestUsageAttemptFinishReplaysCommittedReceiptAfterLostCommitResponse(t *testing.T) {
	for _, code := range []int{5, 6} {
		t.Run(DatabaseErrorKind(code), func(t *testing.T) {
			f := newTaskRepositoryFixture(t)
			prepared := prepareTaskTestRun(t, f, f.input("计量回执回包丢失"))
			start := time.Now().UTC()
			usage := NewUsageRepo(f.db)
			started, err := usage.BeginAttempt(t.Context(), BeginUsageAttemptInput{
				ID: "attempt-lost-commit", LogicalRequestID: "logical-lost-commit", RunID: prepared.Run.ID,
				ProviderID: "p", Model: "m", Purpose: UsagePurposeWork, StartedAt: start,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := usage.MarkAttemptDispatched(t.Context(), started.ID, start); err != nil {
				t.Fatal(err)
			}
			commitAttempts, _ := useTransientSQLiteCommitErrors(t, f, code, 1)
			usage = NewUsageRepo(f.db)
			receipt := FinishUsageAttemptInput{
				ID: started.ID, State: UsageAttemptCompleted, FinishedAt: start.Add(time.Second),
				Tokens: UsageTokenCounts{Input: usagePtr(int64(3)), Output: usagePtr(int64(2))},
			}
			row, err := usage.FinishAttempt(t.Context(), receipt)
			if err != nil {
				t.Fatalf("FinishAttempt() error = %v", err)
			}
			if got := commitAttempts.Load(); got != 2 || !row.Replayed || row.State != UsageAttemptCompleted {
				t.Fatalf("commit attempts=%d row=%+v", got, row)
			}
			var count int
			if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM model_usage_attempts WHERE id=?`, started.ID).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 1 {
				t.Fatalf("usage rows = %d, want 1", count)
			}
		})
	}
}

func TestRetryFinalizationAcceptsSameUsageMetricsWithMonotonicClock(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	prepared := prepareTaskTestRun(t, f, f.input("终态用量时间语义"))
	input := FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: f.conv.ID, AssistantMessageID: prepared.AssistantMessage.ID,
		MessageStatus: StatusDone, UsageMetrics: &RunUsageMetricsInput{StartedAt: time.Now(), ElapsedMS: usagePtr(int64(1000))},
	}
	if err := f.runs.SaveFinalization(t.Context(), input); err != nil {
		t.Fatal(err)
	}
	if _, err := f.runs.RetryFinalization(t.Context(), f.conv.ID, prepared.Run.ID, &input); err != nil {
		t.Fatalf("same usage metrics rejected after JSON round trip: %v", err)
	}
}

func TestBeginOperationReplaysAuthorizedRetryAfterLostCommitResponse(t *testing.T) {
	for _, code := range []int{5, 6} {
		t.Run(DatabaseErrorKind(code), func(t *testing.T) {
			f := newTaskRepositoryFixture(t)
			first := prepareTaskTestRun(t, f, f.input("写冲突授权回包丢失"))
			request := TaskOperationInput{
				ConversationID: f.conv.ID, RunID: first.Run.ID, OperationKey: "conflicted-write",
				ToolName: "file_write", ToolIdentity: "builtin:file_write", ToolVersion: "v1",
				TargetPath: "result.txt", Scope: f.conv.WorkspacePath,
			}
			failed, err := f.items.BeginOperation(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.items.FinishOperation(t.Context(), FinishTaskOperationInput{
				ConversationID: f.conv.ID, RunID: first.Run.ID, OperationID: failed.ID, AttemptID: failed.AttemptID,
				Status: TaskOperationFailed, NotStarted: true, TargetPath: request.TargetPath,
				ConflictVersion: "conflict-v1", Evidence: "写入冲突",
			}); err != nil {
				t.Fatal(err)
			}
			finishTaskTestRun(t, f, first, StatusError, RunStopWriteConflict, false)
			task, err := f.tasks.GetByRun(t.Context(), f.conv.ID, first.Run.ID)
			if err != nil {
				t.Fatal(err)
			}
			authorized, err := f.tasks.ResolveOperation(t.Context(), ResolveTaskOperationInput{
				ConversationID: f.conv.ID, TaskID: task.ID, OperationID: failed.ID,
				ExpectedRevision: task.Revision, Decision: string(TaskOperationRetryAuthorized),
			})
			if err != nil {
				t.Fatal(err)
			}
			continuation := f.input("继续")
			continuation.TaskContinuation = &TaskContinuationInput{
				TaskID: task.ID, ExpectedRevision: authorized.Revision, RequestID: "after-conflict-lost-commit",
			}
			next := prepareTaskTestRun(t, f, continuation)
			request.RunID, request.RetryOf = next.Run.ID, failed.ID
			commitAttempts, _ := useTransientSQLiteCommitErrors(t, f, code, 1)
			retry, err := f.items.BeginOperation(t.Context(), request)
			if err != nil {
				t.Fatalf("BeginOperation() error = %v", err)
			}
			if got := commitAttempts.Load(); got != 2 || retry.RetryOf != failed.ID {
				t.Fatalf("commit attempts=%d retry=%+v", got, retry)
			}
			var operations, children int
			if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_operations WHERE task_id=?`, task.ID).Scan(&operations); err != nil {
				t.Fatal(err)
			}
			if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_operations WHERE retry_of=?`, failed.ID).Scan(&children); err != nil {
				t.Fatal(err)
			}
			if operations != 2 || children != 1 {
				t.Fatalf("retry rows = operations %d children %d, want 2/1", operations, children)
			}
		})
	}
}

func TestBeginOperationReplaysLegacyKeyRetryAfterLostCommitResponse(t *testing.T) {
	for _, code := range []int{5, 6} {
		t.Run(DatabaseErrorKind(code), func(t *testing.T) {
			f := newTaskRepositoryFixture(t)
			prepared := prepareTaskTestRun(t, f, f.input("旧键局部重放回包丢失"))
			request := TaskOperationInput{
				ConversationID: f.conv.ID, RunID: prepared.Run.ID, OperationKey: "legacy-key",
				ToolName: "file_write", ToolIdentity: "builtin:file_write", ToolVersion: "v1",
				TargetPath: "result.txt", Scope: f.conv.WorkspacePath,
			}
			failed, err := f.items.BeginOperation(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.items.FinishOperation(t.Context(), FinishTaskOperationInput{
				ConversationID: f.conv.ID, RunID: prepared.Run.ID, OperationID: failed.ID, AttemptID: failed.AttemptID,
				Status: TaskOperationFailed, NotStarted: true, TargetPath: request.TargetPath, Evidence: "写入前拒绝",
			}); err != nil {
				t.Fatal(err)
			}
			request.OperationKey, request.LegacyOperationKey, request.KeyVersion = "new-key", "legacy-key", 2
			commitAttempts, _ := useTransientSQLiteCommitErrors(t, f, code, 1)
			replayed, err := f.items.BeginOperation(t.Context(), request)
			if err != nil {
				t.Fatalf("BeginOperation() error = %v", err)
			}
			if got := commitAttempts.Load(); got != 2 || replayed.ID != failed.ID || replayed.KeyVersion != 2 {
				t.Fatalf("commit attempts=%d replayed=%+v", got, replayed)
			}
			var operations, attempts int
			if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_operations WHERE run_id=?`, prepared.Run.ID).Scan(&operations); err != nil {
				t.Fatal(err)
			}
			if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_attempts WHERE run_id=?`, prepared.Run.ID).Scan(&attempts); err != nil {
				t.Fatal(err)
			}
			if operations != 1 || attempts != 2 {
				t.Fatalf("legacy retry rows = operations %d attempts %d, want 1/2", operations, attempts)
			}
		})
	}
}

func TestWrapFinalizationRecordFailurePreservesPrimaryAndDiagnostic(t *testing.T) {
	primary := errors.New("primary finish failure")
	recordErr := diagnosticCodedError(5)
	wrapped := wrapFinalizationRecordFailure(primary, recordErr)
	if !errors.Is(wrapped, primary) {
		t.Fatalf("primary failure was replaced: %v", wrapped)
	}
	if !DiagnosticErrorIs(wrapped, recordErr) {
		t.Fatalf("record failure diagnostic was lost: %v", wrapped)
	}
	if errors.Is(wrapped, recordErr) {
		t.Fatalf("record failure leaked into business classification: %v", wrapped)
	}
	if got := wrapFinalizationRecordFailure(primary, ErrNotFound); got != primary {
		t.Fatalf("missing intent should not wrap primary failure: %v", got)
	}
}

func TestBeginOperationDoesNotReplayPendingAttemptWithChangedInput(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	prepared := prepareTaskTestRun(t, f, f.input("同 Attempt 身份校验"))
	input := TaskOperationInput{
		ConversationID: f.conv.ID, RunID: prepared.Run.ID, OperationKey: "fixed-attempt",
		ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec", ToolVersion: "v1",
		Scope: f.conv.WorkspacePath, AttemptID: "fixed-attempt-id",
	}
	if _, err := f.items.BeginOperation(t.Context(), input); err != nil {
		t.Fatal(err)
	}
	changed := input
	changed.Scope = "different-scope"
	if _, err := f.items.BeginOperation(t.Context(), changed); !errors.Is(err, ErrTaskOperationDuplicate) {
		t.Fatalf("changed attempt identity error = %v", err)
	}
}
