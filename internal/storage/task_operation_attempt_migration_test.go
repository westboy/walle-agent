package storage

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

func TestTaskOperationAttemptMigrationRepairsLegacyUniqueIndex(t *testing.T) {
	dir := t.TempDir()
	legacyDB, err := sql.Open("sqlite", filepath.Join(dir, "walle.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacyDB.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at DATETIME NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	entries, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		var version int
		if _, err := fmt.Sscanf(filepath.Base(entry), "%d_", &version); err != nil {
			t.Fatal(err)
		}
		if version >= 42 {
			continue
		}
		content, err := migrationsFS.ReadFile(entry)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := legacyDB.Exec(string(content)); err != nil {
			t.Fatalf("apply legacy migration %s: %v", entry, err)
		}
		if _, err := legacyDB.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (?, CURRENT_TIMESTAMP)`, version); err != nil {
			t.Fatal(err)
		}
	}
	// 模拟旧库已经登记 0039，但仍保留 0019 的唯一索引。
	if _, err := legacyDB.Exec(`DROP INDEX idx_task_original_operation;
		CREATE UNIQUE INDEX idx_task_original_operation ON conversation_task_operations(task_id, operation_key) WHERE retry_of IS NULL`); err != nil {
		t.Fatal(err)
	}
	if err := legacyDB.Close(); err != nil {
		t.Fatal(err)
	}

	t.Setenv("WALLE_DATA_DIR", dir)
	db, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var indexSQL string
	if err := db.SQL.QueryRow(`SELECT sql FROM sqlite_master WHERE type='index' AND name='idx_task_original_operation'`).Scan(&indexSQL); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToUpper(indexSQL), "UNIQUE") {
		t.Fatalf("legacy unique operation index survived migration: %s", indexSQL)
	}

	conversation := &Conversation{Title: "操作键迁移回归", WorkspaceMode: WorkspaceBound, WorkspacePath: t.TempDir()}
	if err := NewConversationRepo(db).Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	fixture := &taskRepositoryFixture{
		db: db, conv: conversation,
		runs: NewRunRepo(db, testTaskPolicy()), items: NewWorkItemRepo(db, testTaskPolicy()), tasks: NewConversationTaskRepo(db, testTaskPolicy()),
	}
	run := prepareTaskTestRun(t, fixture, fixture.input("同键新尝试"))
	input := TaskOperationInput{
		ConversationID: conversation.ID, RunID: run.Run.ID, OperationKey: "same-command",
		ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec",
	}
	first, err := fixture.items.BeginOperation(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.items.FinishOperation(t.Context(), FinishTaskOperationInput{
		ConversationID: conversation.ID, RunID: run.Run.ID, OperationID: first.ID, AttemptID: first.AttemptID,
		Status: TaskOperationSucceeded, Evidence: "首次执行成功",
	}); err != nil {
		t.Fatal(err)
	}
	second, err := fixture.items.BeginOperation(t.Context(), input)
	if err != nil {
		t.Fatalf("settled operation key blocked a new attempt after migration: %v", err)
	}
	if second.ID == first.ID {
		t.Fatal("new model-driven attempt reused the settled operation row")
	}
	operations, err := fixture.tasks.ListOperations(t.Context(), conversation.ID, first.TaskID)
	if err != nil || len(operations) != 2 {
		t.Fatalf("operation history = %+v, err = %v", operations, err)
	}
}
