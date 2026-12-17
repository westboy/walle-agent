package storage

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"
	"time"
)

func TestTaskOperationReviewRequirementIsExplicit(t *testing.T) {
	if !TaskOperationRequiresReview(TaskOperation{ToolName: "shell_exec", Status: TaskOperationUnknown, ReviewRequired: true}) {
		t.Fatal("explicit high-risk Shell uncertainty must require review")
	}
	if TaskOperationRequiresReview(TaskOperation{ToolName: "shell_exec", Status: TaskOperationUnknown}) {
		t.Fatal("ordinary Shell uncertainty must not require task review")
	}
	if TaskOperationRequiresReview(TaskOperation{ToolName: "file_write", Status: TaskOperationUnknown}) {
		t.Fatal("review requirement must come from the operation boundary, not the tool name")
	}
}

func TestTaskOperationReviewRequirementPersists(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("记录核验要求"))
	for _, tc := range []struct {
		name        string
		review      bool
		unknownTool string
	}{
		{name: "ordinary shell", review: false, unknownTool: "shell_exec"},
		{name: "explicit review shell", review: true, unknownTool: "shell_exec"},
		{name: "external effect", review: true, unknownTool: "mcp__external"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			operation, err := f.items.BeginOperation(context.Background(), TaskOperationInput{
				ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: tc.name,
				ToolName: tc.unknownTool, ToolIdentity: "test:" + tc.unknownTool, ReviewRequired: tc.review,
			})
			if err != nil {
				t.Fatal(err)
			}
			view, err := f.tasks.GetView(context.Background(), f.conv.ID, operation.TaskID)
			if err != nil {
				t.Fatal(err)
			}
			for _, stored := range view.Operations {
				if stored.ID == operation.ID {
					if stored.ReviewRequired != tc.review {
						t.Fatalf("stored review requirement = %v, want %v", stored.ReviewRequired, tc.review)
					}
					return
				}
			}
			t.Fatal("operation was not persisted")
		})
	}
}

func TestTaskOperationReviewMigrationPreservesLegacyBoundaries(t *testing.T) {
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
		if version >= 39 {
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
	now := time.Now().UTC()
	if _, err := legacyDB.Exec(`INSERT INTO conversations
		(id,title,model_id,system_prompt,workspace_path,workspace_mode,preset_id,created_at,updated_at,pinned,archived,compare_group_id)
		VALUES ('conversation','旧会话','p::m','','','bound','standard',?,?,0,0,'')`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := legacyDB.Exec(`INSERT INTO conversation_tasks
		(id,conversation_id,original_message_id,original_run_id,title,objective,source,source_id,state,latest_run_id,created_at,updated_at)
		VALUES ('task','conversation','message','run','旧任务','旧任务','chat','run','needs_review','run',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	for _, operation := range []struct{ id, tool, evidence string }{
		{"ordinary", "shell_exec", `{"summary":"普通超时"}`},
		{"extension", "mcp__deploy", `{"summary":"部署未知"}`},
	} {
		if _, err := legacyDB.Exec(`INSERT INTO conversation_task_operations
			(id,task_id,run_id,operation_key,tool_name,tool_identity,attempt_id,status,evidence,created_at,updated_at)
			VALUES (?,'task','run',?,?,'identity',?,'unknown',?,?,?)`, operation.id, operation.id, operation.tool, operation.id, operation.evidence, now, now); err != nil {
			t.Fatal(err)
		}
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
	rows, err := db.SQL.Query(`SELECT id,review_required,evidence FROM conversation_task_operations ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, evidence string
		var review bool
		if err := rows.Scan(&id, &review, &evidence); err != nil {
			t.Fatal(err)
		}
		if (id == "extension") != review || evidence == "" {
			t.Fatalf("migrated operation = %q, review = %v, evidence = %q", id, review, evidence)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.Exec(`INSERT INTO conversation_task_operations
		(id,task_id,run_id,operation_key,tool_name,tool_identity,attempt_id,status,created_at,updated_at)
		VALUES ('second-attempt','task','run','ordinary','shell_exec','identity','second-attempt','succeeded',?,?)`, now, now); err != nil {
		t.Fatalf("settled operation key prevented a new attempt: %v", err)
	}
}
