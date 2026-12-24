package storage

import (
	"database/sql"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"
)

func TestWriteRejectionPathMigrationRepairsOnlyTrustedRelativePaths(t *testing.T) {
	dir := t.TempDir()
	legacyDB, err := sql.Open("sqlite", filepath.Join(dir, "walle.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer legacyDB.Close()
	legacyDB.SetMaxOpenConns(1)
	if _, err := legacyDB.Exec(`PRAGMA foreign_keys=OFF`); err != nil {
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
		if version >= 52 {
			continue
		}
		content, err := migrationsFS.ReadFile(entry)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := legacyDB.Exec(string(content)); err != nil {
			t.Fatalf("apply legacy migration %s: %v", entry, err)
		}
		if _, err := legacyDB.Exec(`INSERT INTO schema_migrations(version,applied_at) VALUES(?,CURRENT_TIMESTAMP)`, version); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		id         string
		evidence   string
		targetPath string
		notStarted int
		conflict   string
		workItemID any
		wantPath   string
	}{
		{id: "repair-relative", evidence: `{"path":"internal/tools/task_effect_test.go","reason":"old_text_not_found"}`, notStarted: 1, workItemID: "item", wantPath: "internal/tools/task_effect_test.go"},
		{id: "keep-absolute", evidence: `{"path":"C:\\repo\\a.txt","reason":"old_text_not_found"}`, notStarted: 1, workItemID: "item"},
		{id: "keep-parent", evidence: `{"path":"../a.txt","reason":"old_text_not_found"}`, notStarted: 1, workItemID: "item"},
		{id: "keep-conflict", evidence: `{"path":"a.txt","reason":"write_conflict"}`, notStarted: 1, conflict: "v1", workItemID: "item"},
		{id: "keep-started", evidence: `{"path":"a.txt","reason":"failed"}`, workItemID: "item"},
		{id: "keep-no-item", evidence: `{"path":"a.txt","reason":"old_text_not_found"}`, notStarted: 1},
		{id: "keep-empty-item", evidence: `{"path":"a.txt","reason":"old_text_not_found"}`, notStarted: 1, workItemID: ""},
		{id: "keep-existing", evidence: `{"path":"a.txt","reason":"old_text_not_found"}`, targetPath: "already.txt", notStarted: 1, workItemID: "item", wantPath: "already.txt"},
		{id: "keep-invalid-json", evidence: `not-json`, notStarted: 1, workItemID: "item"},
	}
	for _, tt := range tests {
		if _, err := legacyDB.Exec(`INSERT INTO conversation_task_operations
			(id,task_id,run_id,operation_key,tool_name,tool_identity,status,evidence,created_at,updated_at,not_started,target_path,scope,work_item_id,conflict_version,accepted_failure,superseded)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			tt.id, "task", "run", tt.id, "file_write", "builtin:file_write", "failed", tt.evidence, "now", "now", tt.notStarted, tt.targetPath, "/repo", tt.workItemID, tt.conflict, 0, 0); err != nil {
			t.Fatal(err)
		}
	}

	content, err := migrationsFS.ReadFile("migrations/0052_repair_full_access_write_rejection_paths.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacyDB.Exec(string(content)); err != nil {
		t.Fatalf("apply write rejection path migration: %v", err)
	}
	if _, err := legacyDB.Exec(string(content)); err != nil {
		t.Fatalf("reapply write rejection path migration: %v", err)
	}
	for _, tt := range tests {
		var got string
		if err := legacyDB.QueryRow(`SELECT target_path FROM conversation_task_operations WHERE id=?`, tt.id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != tt.wantPath {
			t.Fatalf("%s target_path = %q, want %q", tt.id, got, tt.wantPath)
		}
	}
}
