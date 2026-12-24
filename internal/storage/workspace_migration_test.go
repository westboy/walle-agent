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

func applyWorkspaceIdentityMigrationForTest(t *testing.T, db *sql.DB) {
	t.Helper()
	content, err := migrationsFS.ReadFile("migrations/0050_workspace_identity.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(content)); err != nil {
		t.Fatalf("apply workspace identity migration: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO schema_migrations(version,applied_at) VALUES(50,CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceMigrationBackfillsModes(t *testing.T) {
	dir := t.TempDir()
	legacyDB, err := sql.Open("sqlite", filepath.Join(dir, "walle.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer legacyDB.Close()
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
		if version >= 16 {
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
		(id, title, model_id, system_prompt, workspace_path, preset_id, created_at, updated_at, pinned, archived, compare_group_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, 0, '')`,
		"conv-legacy", "旧会话", "p::m", "", "", "standard", now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := legacyDB.Exec(`INSERT INTO conversations
		(id, title, model_id, system_prompt, workspace_path, preset_id, created_at, updated_at, pinned, archived, compare_group_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, 0, '')`,
		"conv-bound", "显式目录", "p::m", "", filepath.Join(dir, "project"), "standard", now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := legacyDB.Exec(`INSERT INTO messages (id, conversation_id, role, status, run_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		"message-old", "conv-legacy", RoleUser, StatusDone, "", now); err != nil {
		t.Fatal(err)
	}
	if _, err := legacyDB.Exec(`INSERT INTO settings (key, value) VALUES (?, ?)`, "legacy-setting", "kept"); err != nil {
		t.Fatal(err)
	}
	if err := legacyDB.Close(); err != nil {
		t.Fatal(err)
	}

	t.Setenv("WALLE_DATA_DIR", dir)
	db, err := Open()
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer db.Close()
	for _, column := range []struct{ table, name string }{{"projects", "identity"}, {"conversations", "workspace_identity"}} {
		var count int
		if err := db.SQL.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ? AND "notnull" = 1`, column.table, column.name).Scan(&count); err != nil || count != 1 {
			t.Fatalf("migration column %s.%s = %d, %v", column.table, column.name, count, err)
		}
	}
	repo := NewConversationRepo(db)
	legacy, err := repo.Get(context.Background(), "conv-legacy")
	if err != nil {
		t.Fatal(err)
	}
	if legacy.WorkspaceMode != WorkspaceLegacy || legacy.WorkspaceIdentity != "" {
		t.Fatalf("legacy mode/identity = %q/%q", legacy.WorkspaceMode, legacy.WorkspaceIdentity)
	}
	bound, err := repo.Get(context.Background(), "conv-bound")
	if err != nil {
		t.Fatal(err)
	}
	if bound.WorkspaceMode != WorkspaceBound || bound.WorkspaceIdentity != "" {
		t.Fatalf("bound mode/identity = %q/%q", bound.WorkspaceMode, bound.WorkspaceIdentity)
	}
	if _, err := NewMessageRepo(db).Get(context.Background(), "message-old"); err != nil {
		t.Fatalf("message history lost: %v", err)
	}
	if value, err := NewSettingsRepo(db).Get(context.Background(), "legacy-setting"); err != nil || value != "kept" {
		t.Fatalf("setting = %q, err = %v", value, err)
	}
	created := &Conversation{Title: "新会话", ModelID: "p::m"}
	if err := repo.Create(context.Background(), created); err != nil {
		t.Fatal(err)
	}
	if created.WorkspaceMode != WorkspaceUnbound {
		t.Fatalf("new conversation mode = %q, want unbound", created.WorkspaceMode)
	}
}
