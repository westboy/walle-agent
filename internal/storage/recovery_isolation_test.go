package storage

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRunRecoveryIsolatesOrphanFailures(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	otherConversation := &Conversation{Title: "冲突 Run 会话", WorkspaceMode: WorkspaceBound, WorkspacePath: t.TempDir()}
	if err := NewConversationRepo(f.db).Create(t.Context(), otherConversation); err != nil {
		t.Fatal(err)
	}
	other := &taskRepositoryFixture{db: f.db, conv: otherConversation, runs: f.runs, items: f.items, tasks: f.tasks}
	prepare := func(fixture *taskRepositoryFixture, id, content string) *PreparedRunRecord {
		input := fixture.input(content)
		input.RunID = id
		input.Source = RunSourceChat
		input.ProgressVersion = ProgressVersionOrdered
		prepared := prepareTaskTestRun(t, fixture, input)
		if err := fixture.items.CreateForExecution(t.Context(), &WorkItem{
			ConversationID: fixture.conv.ID, RunID: prepared.Run.ID, Subject: "恢复隔离", Status: WorkItemInProgress,
		}); err != nil {
			t.Fatal(err)
		}
		run, err := fixture.runs.Get(t.Context(), prepared.Run.ID)
		if err != nil {
			t.Fatal(err)
		}
		prepared.Run = run
		return prepared
	}
	good := prepare(f, "recovery-good", "可恢复")
	bad := prepare(other, "recovery-bad", "进度冲突")
	if good.Run.ConversationTaskID == "" || bad.Run.ConversationTaskID == "" {
		t.Fatalf("prepared runs missing task identity: good=%q bad=%q", good.Run.ConversationTaskID, bad.Run.ConversationTaskID)
	}
	for _, item := range []struct {
		fixture *taskRepositoryFixture
		run     *PreparedRunRecord
	}{{f, good}, {other, bad}} {
		if err := item.fixture.runs.SaveFinalization(t.Context(), FinishRunInput{
			RunID: item.run.Run.ID, ConversationID: item.fixture.conv.ID, AssistantMessageID: "missing-message",
			MessageStatus: StatusError, FailurePhase: "run_error", FailureCode: string(RunFailureInternal),
		}); err != nil {
			t.Fatal(err)
		}
	}
	messages := NewMessageRepo(f.db)
	badOwner := ProgressOwner{ConversationID: other.conv.ID, RunID: bad.Run.ID, MessageID: bad.AssistantMessage.ID}
	if _, err := messages.RegisterProgressBatch(t.Context(), badOwner, RegisterProgressBatchInput{
		BatchID: "bad-batch", Calls: []ProgressCallInput{{ID: "bad-call", Name: "shell_exec"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := messages.UpdateProgressCall(t.Context(), badOwner, ProgressCallUpdate{
		BatchID: "bad-batch", CallID: "bad-call", State: ProgressCallRunning,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.SQL.Exec(`CREATE TRIGGER inject_recovery_progress_conflict
		BEFORE UPDATE ON message_progress_calls
		WHEN EXISTS (SELECT 1 FROM message_progress_parts p JOIN message_progress m ON m.message_id=p.message_id
			WHERE p.id=OLD.batch_id AND m.run_id='recovery-bad')
		BEGIN
			UPDATE message_progress SET revision=revision+1 WHERE run_id='recovery-bad';
		END`); err != nil {
		t.Fatal(err)
	}

	n, err := f.runs.RecoverInterrupted(t.Context())
	if err == nil || !errors.Is(err, ErrProgressConflict) {
		t.Fatalf("RecoverInterrupted() error = %v, want progress conflict", err)
	}
	if n != 1 {
		t.Fatalf("recovered count = %d, want 1", n)
	}
	goodRun, err := f.runs.Get(t.Context(), good.Run.ID)
	if err != nil || goodRun.Status != RunInterrupted {
		t.Fatalf("good run = %+v, %v", goodRun, err)
	}
	badRun, err := f.runs.Get(t.Context(), bad.Run.ID)
	if err != nil || badRun.Status != RunRunning || badRun.FinishedAt != nil {
		t.Fatalf("bad run partially recovered: %+v, %v", badRun, err)
	}
	if _, err := f.runs.GetFinalization(t.Context(), f.conv.ID, good.Run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("good finalization was not removed: %v", err)
	}
	if _, err := f.runs.GetFinalization(t.Context(), other.conv.ID, bad.Run.ID); err != nil {
		t.Fatalf("bad finalization was not preserved: %v", err)
	}
	goodTask, err := f.tasks.GetByRun(t.Context(), f.conv.ID, good.Run.ID)
	if err != nil || goodTask.ActiveRunID != "" || goodTask.State != ConversationTaskReady {
		t.Fatalf("good task = %+v, %v", goodTask, err)
	}
	badTask, err := other.tasks.Get(t.Context(), other.conv.ID, bad.Run.ConversationTaskID)
	if err != nil || badTask.ActiveRunID != bad.Run.ID || badTask.State != ConversationTaskRunning {
		t.Fatalf("bad task partially recovered: %+v, %v", badTask, err)
	}
	goodMessage, err := messages.Get(t.Context(), good.AssistantMessage.ID)
	if err != nil || goodMessage.Status != StatusError {
		t.Fatalf("good message = %+v, %v", goodMessage, err)
	}
	badMessage, err := messages.Get(t.Context(), bad.AssistantMessage.ID)
	if err != nil || badMessage.Status != StatusStreaming {
		t.Fatalf("bad message partially recovered: %+v, %v", badMessage, err)
	}

	if _, err := f.db.SQL.Exec(`DROP TRIGGER inject_recovery_progress_conflict`); err != nil {
		t.Fatal(err)
	}
	if n, err := f.runs.RecoverInterrupted(t.Context()); n != 1 || err != nil {
		t.Fatalf("retry recovery = %d, %v", n, err)
	}
	badRun, err = f.runs.Get(t.Context(), bad.Run.ID)
	if err != nil || badRun.Status != RunInterrupted {
		t.Fatalf("retried bad run = %+v, %v", badRun, err)
	}
	if _, err := f.runs.GetFinalization(t.Context(), other.conv.ID, bad.Run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("retried bad finalization was not removed: %v", err)
	}
	if n, err := f.runs.RecoverInterrupted(t.Context()); n != 0 || err != nil {
		t.Fatalf("idempotent recovery = %d, %v", n, err)
	}
}

func TestRunRecoveryMaintenanceFailureDoesNotRollbackRunsOrUsage(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	prepared, err := f.runs.Prepare(t.Context(), PrepareRunInput{
		ConversationID: f.conv.ID, Content: "维护隔离", WorkspacePath: f.conv.WorkspacePath,
		WorkspaceMode: WorkspaceBound, WorkspaceIdentity: "fixture-directory",
		FullAccess: &FullAccessAuthorization{
			ID: "recovery-session", PreparationDigest: "recovery-session-prepare", SnapshotJSON: `{}`,
			SessionID: "recovery-session", ScopeDigest: "recovery-session-scope", CreateSession: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	usage := NewUsageRepo(f.db)
	if _, err := usage.BeginAttempt(t.Context(), BeginUsageAttemptInput{
		ID: "recovery-usage", LogicalRequestID: "recovery-usage-logical", RunID: prepared.Run.ID,
		ProviderID: "fixture", Model: "local", Purpose: UsagePurposeWork, StartedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.SQL.Exec(`CREATE TRIGGER inject_recovery_maintenance_failure
		BEFORE UPDATE ON full_access_sessions
		BEGIN
			SELECT RAISE(ABORT, 'injected recovery maintenance failure');
		END`); err != nil {
		t.Fatal(err)
	}

	n, err := f.runs.RecoverInterrupted(t.Context())
	if err == nil || !strings.Contains(err.Error(), "injected recovery maintenance failure") {
		t.Fatalf("RecoverInterrupted() error = %v, want maintenance failure", err)
	}
	if n != 1 {
		t.Fatalf("recovered count = %d, want 1", n)
	}
	run, err := f.runs.Get(t.Context(), prepared.Run.ID)
	if err != nil || run.Status != RunInterrupted {
		t.Fatalf("run recovery was rolled back: %+v, %v", run, err)
	}
	var state string
	if err := f.db.SQL.QueryRow(`SELECT state FROM model_usage_attempts WHERE id='recovery-usage'`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != string(UsageAttemptNotSent) {
		t.Fatalf("usage state = %q, want %q", state, UsageAttemptNotSent)
	}
	session, err := f.runs.GetFullAccessSession(t.Context(), f.conv.ID, "recovery-session")
	if err != nil || session.State != "active" {
		t.Fatalf("failed maintenance partially committed: %+v, %v", session, err)
	}
}

func TestTaskRecoveryIsolatesRecordFailuresAndRemainsIdempotent(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	otherConversation := &Conversation{Title: "冲突任务会话", WorkspaceMode: WorkspaceBound, WorkspacePath: t.TempDir()}
	if err := NewConversationRepo(f.db).Create(t.Context(), otherConversation); err != nil {
		t.Fatal(err)
	}
	other := &taskRepositoryFixture{db: f.db, conv: otherConversation, runs: f.runs, items: f.items, tasks: f.tasks}
	prepare := func(fixture *taskRepositoryFixture, id, content string) *PreparedRunRecord {
		input := fixture.input(content)
		input.RunID = id
		input.Source = RunSourceChat
		return prepareTaskTestRun(t, fixture, input)
	}
	good := prepare(f, "task-recovery-good", "可恢复任务")
	bad := prepare(other, "task-recovery-bad", "冲突任务")
	beginOperation := func(fixture *taskRepositoryFixture, run *PreparedRunRecord, key string) *TaskOperation {
		operation, err := fixture.items.BeginOperation(t.Context(), TaskOperationInput{
			ConversationID: fixture.conv.ID, RunID: run.Run.ID, OperationKey: key,
			ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec",
		})
		if err != nil {
			t.Fatal(err)
		}
		return operation
	}
	goodOperation := beginOperation(f, good, "task-recovery-good-operation")
	badOperation := beginOperation(other, bad, "task-recovery-bad-operation")
	badTaskBefore, err := other.tasks.GetByRun(t.Context(), other.conv.ID, bad.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, item := range []struct {
		runID string
		phase string
	}{{good.Run.ID, "recovery"}, {bad.Run.ID, "force-task-conflict"}} {
		if _, err := f.db.SQL.Exec(`UPDATE runs SET status=?,stop_reason=?,failure_code=?,failure_phase=?,finished_at=?,updated_at=? WHERE id=?`,
			RunInterrupted, RunStopInterrupted, string(RunFailureInterrupted), item.phase, now, now, item.runID); err != nil {
			t.Fatal(err)
		}
	}
	policy := testTaskPolicy()
	baseTerminal := policy.Terminal
	policy.Terminal = func(facts TaskTerminalFacts) TaskTerminalDecision {
		if facts.FailurePhase == "force-task-conflict" {
			return TaskTerminalDecision{}
		}
		return baseTerminal(facts)
	}
	tasks := NewConversationTaskRepo(f.db, policy)
	n, err := tasks.RecoverInterrupted(t.Context())
	if err == nil || !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("RecoverInterrupted() error = %v, want task conflict", err)
	}
	if n != 1 {
		t.Fatalf("recovered count = %d, want 1", n)
	}
	goodTask, err := f.tasks.GetByRun(t.Context(), f.conv.ID, good.Run.ID)
	if err != nil || goodTask.ActiveRunID != "" || goodTask.State != ConversationTaskReady {
		t.Fatalf("good task = %+v, %v", goodTask, err)
	}
	badTask, err := other.tasks.GetByRun(t.Context(), other.conv.ID, bad.Run.ID)
	if err != nil || badTask.ActiveRunID != bad.Run.ID || badTask.State != ConversationTaskRunning || badTask.Revision != badTaskBefore.Revision {
		t.Fatalf("bad task partially recovered: %+v, before=%+v", badTask, badTaskBefore)
	}
	goodOperations, err := f.tasks.ListOperations(t.Context(), f.conv.ID, goodOperation.TaskID)
	if err != nil || len(goodOperations) != 1 || goodOperations[0].Status != TaskOperationUnknown {
		t.Fatalf("good operations = %+v, %v", goodOperations, err)
	}
	badOperations, err := other.tasks.ListOperations(t.Context(), other.conv.ID, badOperation.TaskID)
	if err != nil || len(badOperations) != 1 || badOperations[0].Status != TaskOperationPending {
		t.Fatalf("bad operations partially recovered: %+v, %v", badOperations, err)
	}

	tasks = NewConversationTaskRepo(f.db, testTaskPolicy())
	if n, err := tasks.RecoverInterrupted(t.Context()); n != 1 || err != nil {
		t.Fatalf("retry recovery = %d, %v", n, err)
	}
	badTask, err = other.tasks.GetByRun(t.Context(), other.conv.ID, bad.Run.ID)
	if err != nil || badTask.ActiveRunID != "" || badTask.State != ConversationTaskReady {
		t.Fatalf("retried bad task = %+v, %v", badTask, err)
	}
	if n, err := tasks.RecoverInterrupted(t.Context()); n != 0 || err != nil {
		t.Fatalf("idempotent recovery = %d, %v", n, err)
	}
}

func TestRunRecoveryContinuesAfterTransientSQLiteBusyBudget(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	first := prepareTaskTestRun(t, f, f.input("锁竞争首条"))
	second := prepareTaskTestRun(t, f, f.input("锁竞争后续"))
	useTransientSQLiteErrors(t, f, 5, 3)

	n, err := f.runs.RecoverInterrupted(t.Context())
	if err == nil {
		t.Fatal("RecoverInterrupted() unexpectedly succeeded after busy budget exhausted")
	}
	if code, ok := DatabaseErrorCode(err); !ok || code&0xff != 5 {
		t.Fatalf("RecoverInterrupted() error = %v, want sqlite busy", err)
	}
	if n != 1 {
		t.Fatalf("recovered count = %d, want 1", n)
	}
	firstRun, err := f.runs.Get(t.Context(), first.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	secondRun, err := f.runs.Get(t.Context(), second.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if firstRun.Status != RunRunning || secondRun.Status != RunInterrupted {
		t.Fatalf("recovery statuses = %q / %q, want running / interrupted", firstRun.Status, secondRun.Status)
	}
}

func TestTaskRecoveryContinuesAfterTransientSQLiteBusyBudget(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	otherConversation := &Conversation{Title: "后续任务会话", WorkspaceMode: WorkspaceBound, WorkspacePath: t.TempDir()}
	if err := NewConversationRepo(f.db).Create(t.Context(), otherConversation); err != nil {
		t.Fatal(err)
	}
	other := &taskRepositoryFixture{db: f.db, conv: otherConversation, runs: f.runs, items: f.items, tasks: f.tasks}
	prepare := func(fixture *taskRepositoryFixture, id string) *PreparedRunRecord {
		input := fixture.input(id)
		input.RunID = id
		prepared := prepareTaskTestRun(t, fixture, input)
		if err := fixture.items.CreateForExecution(t.Context(), &WorkItem{
			ConversationID: fixture.conv.ID, RunID: prepared.Run.ID, Subject: "锁竞争恢复", Status: WorkItemInProgress,
		}); err != nil {
			t.Fatal(err)
		}
		return prepared
	}
	first := prepare(f, "task-busy-first")
	second := prepare(other, "task-busy-second")
	now := time.Now().UTC()
	for _, runID := range []string{first.Run.ID, second.Run.ID} {
		if _, err := f.db.SQL.Exec(`UPDATE runs SET status=?,stop_reason=?,failure_code=?,finished_at=?,updated_at=? WHERE id=?`,
			RunInterrupted, RunStopInterrupted, string(RunFailureInterrupted), now, now, runID); err != nil {
			t.Fatal(err)
		}
	}
	useTransientSQLiteErrors(t, f, 5, 3)
	other.tasks = f.tasks

	n, err := f.tasks.RecoverInterrupted(t.Context())
	if err == nil {
		t.Fatal("RecoverInterrupted() unexpectedly succeeded after busy budget exhausted")
	}
	if code, ok := DatabaseErrorCode(err); !ok || code&0xff != 5 {
		t.Fatalf("RecoverInterrupted() error = %v, want sqlite busy", err)
	}
	if n != 1 {
		t.Fatalf("recovered count = %d, want 1", n)
	}
	firstTask, err := f.tasks.GetByRun(t.Context(), f.conv.ID, first.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	secondTask, err := other.tasks.GetByRun(t.Context(), other.conv.ID, second.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if firstTask.State != ConversationTaskRunning || firstTask.ActiveRunID != first.Run.ID ||
		secondTask.State != ConversationTaskReady || secondTask.ActiveRunID != "" {
		t.Fatalf("recovery tasks = %+v / %+v", firstTask, secondTask)
	}
}
