package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"

	"modernc.org/sqlite"
)

type transientSQLiteErrorConnector struct {
	driver.Connector
	failures       *atomic.Int32
	attempts       *atomic.Int32
	commitFailures *atomic.Int32
	commitAttempts *atomic.Int32
	code           int
}

func (c *transientSQLiteErrorConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &transientSQLiteErrorConn{Conn: conn, connector: c}, nil
}

type transientSQLiteErrorConn struct {
	driver.Conn
	connector *transientSQLiteErrorConnector
}

func (c *transientSQLiteErrorConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	c.connector.attempts.Add(1)
	if c.connector.failures.Add(-1) >= 0 {
		return nil, diagnosticCodedError(c.connector.code)
	}
	beginTx, ok := c.Conn.(driver.ConnBeginTx)
	if !ok {
		return nil, errors.New("wrapped sqlite connection does not support BeginTx")
	}
	tx, err := beginTx.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &transientSQLiteErrorTx{Tx: tx, connector: c.connector}, nil
}

type transientSQLiteErrorTx struct {
	driver.Tx
	connector *transientSQLiteErrorConnector
}

func (t *transientSQLiteErrorTx) Commit() error {
	err := t.Tx.Commit()
	if err != nil || t.connector.commitFailures == nil {
		return err
	}
	t.connector.commitAttempts.Add(1)
	if t.connector.commitFailures.Add(-1) >= 0 {
		return diagnosticCodedError(t.connector.code)
	}
	return nil
}

func (c *transientSQLiteErrorConn) Unwrap() driver.Conn { return c.Conn }

func useTransientSQLiteErrors(t *testing.T, f *taskRepositoryFixture, code int, failures int32) (*atomic.Int32, *atomic.Int32) {
	t.Helper()
	return useTransientSQLiteFaults(t, f, code, failures, 0)
}

func useTransientSQLiteCommitErrors(t *testing.T, f *taskRepositoryFixture, code int, failures int32) (*atomic.Int32, *atomic.Int32) {
	t.Helper()
	return useTransientSQLiteFaults(t, f, code, 0, failures)
}

func useTransientSQLiteFaults(t *testing.T, f *taskRepositoryFixture, code int, beginFailures, commitFailures int32) (*atomic.Int32, *atomic.Int32) {
	t.Helper()
	dsn := filepath.Join(f.db.DataDir(), "walle.db") + "?_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_txlock=immediate"
	base, err := sqlite.NewConnector(dsn)
	if err != nil {
		t.Fatal(err)
	}
	attempts := &atomic.Int32{}
	remaining := &atomic.Int32{}
	remaining.Store(beginFailures)
	commitAttempts := &atomic.Int32{}
	commitRemaining := &atomic.Int32{}
	commitRemaining.Store(commitFailures)
	connector := &transientSQLiteErrorConnector{Connector: base, failures: remaining, attempts: attempts, code: code}
	if commitFailures > 0 {
		connector.commitFailures = commitRemaining
		connector.commitAttempts = commitAttempts
	}
	retryDB := sql.OpenDB(connector)
	retryDB.SetMaxOpenConns(1)
	previous := f.db.SQL
	f.db.SQL = retryDB
	if err := previous.Close(); err != nil {
		t.Fatal(err)
	}
	f.runs = NewRunRepo(f.db, testTaskPolicy())
	f.items = NewWorkItemRepo(f.db, testTaskPolicy())
	f.tasks = NewConversationTaskRepo(f.db, testTaskPolicy())
	if commitFailures > 0 {
		return commitAttempts, commitRemaining
	}
	return attempts, remaining
}

func beginRetryTestOperation(t *testing.T, f *taskRepositoryFixture) (*PreparedRunRecord, *TaskOperation) {
	t.Helper()
	run := prepareTaskTestRun(t, f, f.input("验证操作回执重试"))
	operation, err := f.items.BeginOperation(t.Context(), TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "retry-receipt",
		ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec",
	})
	if err != nil {
		t.Fatal(err)
	}
	return run, operation
}

func TestFinishOperationRetriesTransientSQLiteBusy(t *testing.T) {
	for _, code := range []int{5, 6} {
		t.Run(DatabaseErrorKind(code), func(t *testing.T) {
			f := newTaskRepositoryFixture(t)
			run, operation := beginRetryTestOperation(t, f)
			attempts, _ := useTransientSQLiteErrors(t, f, code, 1)
			var committed int64
			err := f.items.FinishOperation(t.Context(), FinishTaskOperationInput{
				ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
				Status: TaskOperationSucceeded, Evidence: "same trusted receipt", CommittedRevision: &committed,
			})
			if err != nil {
				t.Fatalf("FinishOperation() error = %v", err)
			}
			if got := attempts.Load(); got != 2 {
				t.Fatalf("transaction attempts = %d, want 2", got)
			}
			operations, err := f.tasks.ListOperations(t.Context(), f.conv.ID, operation.TaskID)
			if err != nil {
				t.Fatal(err)
			}
			if len(operations) != 1 || operations[0].Status != TaskOperationSucceeded || operations[0].Evidence != "same trusted receipt" {
				t.Fatalf("operations = %+v", operations)
			}
			if committed == 0 || operations[0].ResultRevision != committed {
				t.Fatalf("committed revision = %d, operation = %+v", committed, operations[0])
			}
			var resolutions int
			if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_operation_resolutions WHERE operation_id=?`, operation.ID).Scan(&resolutions); err != nil {
				t.Fatal(err)
			}
			if resolutions != 1 {
				t.Fatalf("resolution rows = %d, want 1", resolutions)
			}
			if err := f.items.FinishOperation(t.Context(), FinishTaskOperationInput{
				ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
				Status: TaskOperationSucceeded, Evidence: "same trusted receipt", CommittedRevision: &committed,
			}); err != nil {
				t.Fatalf("duplicate FinishOperation() error = %v", err)
			}
			if got := attempts.Load(); got != 3 {
				t.Fatalf("transaction attempts after duplicate receipt = %d, want 3", got)
			}
			if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_operation_resolutions WHERE operation_id=?`, operation.ID).Scan(&resolutions); err != nil {
				t.Fatal(err)
			}
			if resolutions != 1 {
				t.Fatalf("resolution rows after duplicate receipt = %d, want 1", resolutions)
			}
		})
	}
}

func TestFinishOperationStopsAfterTransientSQLiteBusyBudget(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	run, operation := beginRetryTestOperation(t, f)
	attempts, _ := useTransientSQLiteErrors(t, f, 5, 3)
	err := f.items.FinishOperation(t.Context(), FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
		Status: TaskOperationSucceeded, Evidence: "same trusted receipt",
	})
	if err == nil {
		t.Fatal("FinishOperation() unexpectedly succeeded after busy budget exhausted")
	}
	if code, ok := DatabaseErrorCode(err); !ok || code&0xff != 5 {
		t.Fatalf("FinishOperation() error = %v, want sqlite busy", err)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("transaction attempts = %d, want 3", got)
	}
	operations, err := f.tasks.ListOperations(t.Context(), f.conv.ID, operation.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if len(operations) != 1 || operations[0].Status != TaskOperationPending {
		t.Fatalf("operations after exhausted retry = %+v", operations)
	}
}

func TestFinishOperationDoesNotRetryNonTransientSQLiteErrors(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	run, operation := beginRetryTestOperation(t, f)
	attempts, _ := useTransientSQLiteErrors(t, f, 19, 1)
	err := f.items.FinishOperation(t.Context(), FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
		Status: TaskOperationSucceeded, Evidence: "same trusted receipt",
	})
	if err == nil {
		t.Fatal("FinishOperation() unexpectedly succeeded")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("transaction attempts = %d, want 1", got)
	}
}
