package app

import (
	"testing"
)

// TestAcceptanceRestartDoesNotReapplyMigrations 验证脚本化验收中的二次启动：
// 同一隔离数据目录首次完成迁移后，再次装配不得重复应用迁移或修改启动恢复语义。
func TestAcceptanceRestartDoesNotReapplyMigrations(t *testing.T) {
	dataDir := t.TempDir()
	workspace := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", dataDir)
	t.Setenv("WALLE_WORKSPACE", workspace)

	first, err := New(Options{Workspace: workspace})
	if err != nil {
		t.Fatalf("first New: %v", err)
	}
	if first.db.AppliedMigrations() == 0 {
		t.Fatal("first startup did not apply migrations")
	}
	var latestVersion int
	if err := first.db.SQL.QueryRow("SELECT MAX(version) FROM schema_migrations").Scan(&latestVersion); err != nil {
		t.Fatalf("read migration version: %v", err)
	}
	if latestVersion < 45 {
		t.Fatalf("latest migration = %d, want at least 45", latestVersion)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close first app: %v", err)
	}

	second, err := New(Options{Workspace: workspace})
	if err != nil {
		t.Fatalf("second New: %v", err)
	}
	defer second.Close()
	if applied := second.db.AppliedMigrations(); applied != 0 {
		t.Fatalf("second startup applied %d migrations, want 0", applied)
	}
	if err := second.db.SQL.QueryRow("SELECT MAX(version) FROM schema_migrations").Scan(&latestVersion); err != nil {
		t.Fatalf("read migration version after restart: %v", err)
	}
	if latestVersion < 45 {
		t.Fatalf("latest migration after restart = %d, want at least 45", latestVersion)
	}
}
