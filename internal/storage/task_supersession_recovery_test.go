package storage

import (
	"strings"
	"testing"
)

func newSupersessionRecoveryFixture(t *testing.T, db *DB, title, runID string) (*taskRepositoryFixture, *PreparedRunRecord, *WorkItem) {
	t.Helper()
	conversation := &Conversation{Title: title, WorkspaceMode: WorkspaceBound, WorkspacePath: t.TempDir()}
	if err := NewConversationRepo(db).Create(t.Context(), conversation); err != nil {
		t.Fatal(err)
	}
	fixture := &taskRepositoryFixture{
		db: db, conv: conversation,
		runs: NewRunRepo(db, testTaskPolicy()), items: NewWorkItemRepo(db, testTaskPolicy()), tasks: NewConversationTaskRepo(db, testTaskPolicy()),
	}
	input := fixture.input(title)
	input.RunID = runID
	input.Source = RunSourceChat
	input.ProgressVersion = ProgressVersionOrdered
	prepared := prepareTaskTestRun(t, fixture, input)
	item := &WorkItem{ConversationID: conversation.ID, RunID: prepared.Run.ID, Subject: "写入目标文件", Status: WorkItemInProgress}
	if err := fixture.items.CreateForExecution(t.Context(), item); err != nil {
		t.Fatal(err)
	}
	return fixture, prepared, item
}

func createSupersessionRecoveryPair(t *testing.T, fixture *taskRepositoryFixture, run *PreparedRunRecord, item *WorkItem, reverse bool) (*TaskOperation, *TaskOperation) {
	t.Helper()
	begin := func(key string) *TaskOperation {
		t.Helper()
		operation, err := fixture.items.BeginOperation(t.Context(), TaskOperationInput{
			ConversationID: fixture.conv.ID, RunID: run.Run.ID, OperationKey: key, KeyVersion: 2,
			ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: item.ID, Scope: fixture.conv.WorkspacePath,
		})
		if err != nil {
			t.Fatal(err)
		}
		return operation
	}
	finish := func(operation *TaskOperation, status TaskOperationStatus, notStarted bool) {
		t.Helper()
		evidence := `{"path":"a.txt"}`
		if status == TaskOperationFailed {
			evidence = `{"reason":"old_text_not_found"}`
		}
		if err := fixture.items.FinishOperation(t.Context(), FinishTaskOperationInput{
			ConversationID: fixture.conv.ID, RunID: run.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
			Status: status, Evidence: evidence, NotStarted: notStarted, TargetPath: "a.txt",
		}); err != nil {
			t.Fatal(err)
		}
	}
	rejected := begin("rejected")
	replacement := begin("replacement")
	if reverse {
		finish(replacement, TaskOperationSucceeded, false)
		finish(rejected, TaskOperationFailed, true)
	} else {
		finish(rejected, TaskOperationFailed, true)
		finish(replacement, TaskOperationSucceeded, false)
	}
	return rejected, replacement
}

func TestSupersessionRecoveryPrefiltersPermanentlyInvalidCandidates(t *testing.T) {
	t.Run("success before failure is skipped without fact loading", func(t *testing.T) {
		db := newTestDB(t)
		fixture, run, item := newSupersessionRecoveryFixture(t, db, "修订顺序无效", "supersession-reverse")
		createSupersessionRecoveryPair(t, fixture, run, item, true)
		candidates, report, err := listSupersessionRecoveryCandidates(t.Context(), db.SQL)
		if err != nil {
			t.Fatal(err)
		}
		if len(candidates) != 0 || report.SupersessionCandidates != 1 || report.SupersessionEligible != 0 || report.SupersessionRevisionOrderSkip != 1 {
			t.Fatalf("candidates=%+v report=%+v", candidates, report)
		}
	})

	t.Run("missing attempt is legacy unverifiable", func(t *testing.T) {
		db := newTestDB(t)
		fixture, run, item := newSupersessionRecoveryFixture(t, db, "缺少尝试身份", "supersession-legacy")
		rejected, _ := createSupersessionRecoveryPair(t, fixture, run, item, false)
		if _, err := db.SQL.Exec(`DELETE FROM conversation_task_attempts WHERE id=?`, rejected.AttemptID); err != nil {
			t.Fatal(err)
		}
		candidates, report, err := listSupersessionRecoveryCandidates(t.Context(), db.SQL)
		if err != nil {
			t.Fatal(err)
		}
		if len(candidates) != 0 || report.SupersessionCandidates != 1 || report.SupersessionLegacyUnverifiable != 1 {
			t.Fatalf("candidates=%+v report=%+v", candidates, report)
		}
	})

	t.Run("resolution attempt falls back to operation attempt", func(t *testing.T) {
		db := newTestDB(t)
		fixture, run, item := newSupersessionRecoveryFixture(t, db, "回执尝试回退", "supersession-fallback")
		rejected, replacement := createSupersessionRecoveryPair(t, fixture, run, item, false)
		if _, err := db.SQL.Exec(`UPDATE conversation_task_operation_resolutions SET attempt_id='' WHERE operation_id IN (?,?)`, rejected.ID, replacement.ID); err != nil {
			t.Fatal(err)
		}
		candidates, report, err := listSupersessionRecoveryCandidates(t.Context(), db.SQL)
		if err != nil {
			t.Fatal(err)
		}
		if len(candidates) != 1 || candidates[0].operationID != replacement.ID || report.SupersessionEligible != 1 {
			t.Fatalf("candidates=%+v report=%+v", candidates, report)
		}
	})
}

func TestSupersessionRecoveryRejectsAttemptIdentityMismatch(t *testing.T) {
	cases := []struct {
		name           string
		wantCandidates int
		mutate         func(t *testing.T, db *DB, run *PreparedRunRecord, rejected, replacement *TaskOperation)
	}{
		{
			name: "attempt operation mismatch", wantCandidates: 1,
			mutate: func(t *testing.T, db *DB, _ *PreparedRunRecord, rejected, replacement *TaskOperation) {
				if _, err := db.SQL.Exec(`UPDATE conversation_task_attempts SET operation_id=? WHERE id=?`, replacement.ID, rejected.AttemptID); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "attempt run mismatch", wantCandidates: 1,
			mutate: func(t *testing.T, db *DB, _ *PreparedRunRecord, rejected, _ *TaskOperation) {
				if _, err := db.SQL.Exec(`UPDATE conversation_task_attempts SET run_id=? WHERE id=?`, "missing-run", rejected.AttemptID); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "workspace identity mismatch", wantCandidates: 1,
			mutate: func(t *testing.T, db *DB, run *PreparedRunRecord, _, _ *TaskOperation) {
				if _, err := db.SQL.Exec(`UPDATE runs SET workspace_identity=? WHERE id=?`, "other-workspace", run.Run.ID); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "failure scope mismatch", wantCandidates: 0,
			mutate: func(t *testing.T, db *DB, _ *PreparedRunRecord, rejected, _ *TaskOperation) {
				if _, err := db.SQL.Exec(`UPDATE conversation_task_operations SET scope=? WHERE id=?`, "/other-workspace", rejected.ID); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := newTestDB(t)
			fixture, run, item := newSupersessionRecoveryFixture(t, db, "尝试归属不匹配", "supersession-mismatch")
			rejected, replacement := createSupersessionRecoveryPair(t, fixture, run, item, false)
			tc.mutate(t, db, run, rejected, replacement)
			candidates, report, err := listSupersessionRecoveryCandidates(t.Context(), db.SQL)
			if err != nil {
				t.Fatal(err)
			}
			if len(candidates) != 0 || report.SupersessionCandidates != tc.wantCandidates {
				t.Fatalf("candidates=%+v report=%+v", candidates, report)
			}
			if tc.wantCandidates == 1 && report.SupersessionLegacyUnverifiable != 1 {
				t.Fatalf("identity mismatch was not counted as legacy_unverifiable: %+v", report)
			}
		})
	}
}

func TestSupersessionRecoveryRejectsUnverifiableSuccessAttempt(t *testing.T) {
	db := newTestDB(t)
	fixture, run, item := newSupersessionRecoveryFixture(t, db, "成功尝试不匹配", "supersession-success-mismatch")
	rejected, replacement := createSupersessionRecoveryPair(t, fixture, run, item, false)
	if _, err := db.SQL.Exec(`UPDATE conversation_task_attempts SET operation_id=? WHERE id=?`, rejected.ID, replacement.AttemptID); err != nil {
		t.Fatal(err)
	}
	candidates, report, err := listSupersessionRecoveryCandidates(t.Context(), db.SQL)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 0 || report.SupersessionCandidates != 1 || report.SupersessionSuccessUnverifiable != 1 {
		t.Fatalf("candidates=%+v report=%+v", candidates, report)
	}
}

func TestSupersessionRecoveryReportsElapsedTime(t *testing.T) {
	db := newTestDB(t)
	fixture, run, item := newSupersessionRecoveryFixture(t, db, "恢复耗时", "supersession-duration")
	createSupersessionRecoveryPair(t, fixture, run, item, false)
	report, err := fixture.tasks.RecoverInterruptedWithReport(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if report.SupersessionDuration <= 0 {
		t.Fatalf("recovery duration was not returned: %+v", report)
	}
}

func TestSupersessionRecoveryIsolatesCandidateTransactions(t *testing.T) {
	db := newTestDB(t)
	first, firstRun, firstItem := newSupersessionRecoveryFixture(t, db, "首个候选冲突", "supersession-first")
	second, secondRun, secondItem := newSupersessionRecoveryFixture(t, db, "后续候选继续", "supersession-second")
	createSupersessionRecoveryPair(t, first, firstRun, firstItem, false)
	createSupersessionRecoveryPair(t, second, secondRun, secondItem, false)
	if _, err := db.SQL.Exec(`CREATE TRIGGER reject_first_supersession
		BEFORE UPDATE OF superseded ON conversation_task_operations
		WHEN OLD.task_id=(SELECT id FROM conversation_tasks WHERE title='首个候选冲突')
		BEGIN SELECT RAISE(ABORT,'injected supersession failure'); END`); err != nil {
		t.Fatal(err)
	}
	policy := testTaskPolicy()
	policy.Settlement = func(TaskSettlementFacts) TaskSettlementDecision { return TaskSettlementDecision{Allowed: true} }
	tasks := NewConversationTaskRepo(db, policy)
	report, err := tasks.RecoverInterruptedWithReport(t.Context())
	if err == nil || !strings.Contains(err.Error(), "injected supersession failure") {
		t.Fatalf("recovery error = %v", err)
	}
	if report.SupersessionEligible != 2 || report.SupersessionFactLoads != 2 || report.SupersessionSettled != 1 || report.SupersessionErrors != 1 {
		t.Fatalf("recovery report = %+v", report)
	}
	var settled int
	if err := db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_operations WHERE superseded=1`).Scan(&settled); err != nil || settled != 1 {
		t.Fatalf("settled=%d err=%v", settled, err)
	}
	if _, err := db.SQL.Exec(`DROP TRIGGER reject_first_supersession`); err != nil {
		t.Fatal(err)
	}
	report, err = tasks.RecoverInterruptedWithReport(t.Context())
	if err != nil || report.SupersessionEligible != 1 || report.SupersessionSettled != 1 || report.SupersessionErrors != 0 {
		t.Fatalf("retry report=%+v err=%v", report, err)
	}
	if err := db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_operations WHERE superseded=1`).Scan(&settled); err != nil || settled != 2 {
		t.Fatalf("settled after retry=%d err=%v", settled, err)
	}
}

func TestTaskSettlementAttemptsQueryUsesOperationIndex(t *testing.T) {
	db := newTestDB(t)
	fixture, run, item := newSupersessionRecoveryFixture(t, db, "查询计划", "supersession-plan")
	createSupersessionRecoveryPair(t, fixture, run, item, false)
	task, err := fixture.tasks.GetByRun(t.Context(), fixture.conv.ID, run.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.SQL.Query(`EXPLAIN QUERY PLAN `+taskSettlementAttemptsQuery, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(detail)
		plan.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.String(), "idx_task_attempts_operation_created") || strings.Contains(plan.String(), "SCAN a") {
		t.Fatalf("unexpected attempts query plan:\n%s", plan.String())
	}
}
