package storage

import (
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// DB 封装 SQLite 连接与迁移。
type DB struct {
	SQL *sql.DB
}

// DataDir 返回 walle 数据目录：默认 ~/.walle，可用 WALLE_DATA_DIR 覆盖。
func DataDir() (string, error) {
	if dir := os.Getenv("WALLE_DATA_DIR"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	return filepath.Join(home, ".walle"), nil
}

// Open 打开（必要时创建）数据库并执行迁移。
func Open() (*DB, error) {
	dir, err := DataDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}

	dbPath := filepath.Join(dir, "walle.db")
	// _txlock=immediate：事务以写锁开始。默认 deferred 事务「先读后写」时锁升级
	// 不触发 busy handler，并发 AppendPart 等读-改-写路径会立即 SQLITE_BUSY
	// （并行子智能体/后台任务并发写消息片的场景）。
	sqlDB, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// 单写连接串行化写操作；读连接保留默认池。
	sqlDB.SetMaxOpenConns(4)

	db := &DB{SQL: sqlDB}
	if err := db.migrate(); err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	log.Printf("[storage] database ready at %s", dbPath)
	return db, nil
}

func (db *DB) Close() error { return db.SQL.Close() }

// migrate 按版本号顺序执行未应用的迁移脚本。
func (db *DB) migrate() error {
	if _, err := db.SQL.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at DATETIME NOT NULL
	)`); err != nil {
		return err
	}

	entries, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		var version int
		if _, err := fmt.Sscanf(filepath.Base(entry), "%d_", &version); err != nil {
			return fmt.Errorf("bad migration name %s: %w", entry, err)
		}
		var applied int
		if err := db.SQL.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, version).Scan(&applied); err != nil {
			return err
		}
		if applied > 0 {
			continue
		}
		content, err := migrationsFS.ReadFile(entry)
		if err != nil {
			return err
		}
		tx, err := db.SQL.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(string(content)); err != nil {
			tx.Rollback()
			return fmt.Errorf("apply %s: %w", entry, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (?, CURRENT_TIMESTAMP)`, version); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		log.Printf("[storage] applied migration %s", entry)
	}
	return nil
}
