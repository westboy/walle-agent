// Package storage 提供 walle 的 SQLite 数据访问、迁移与数据目录执行权。
package storage

import (
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sync"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// DB 封装 SQLite 连接、迁移与数据目录执行锁。
type DB struct {
	SQL *sql.DB

	executionLock *ExecutionLock
	closeOnce     sync.Once
	closeErr      error
}

// DataDir 返回规范化后的 walle 数据目录：默认 ~/.walle，可用 WALLE_DATA_DIR 覆盖。
// 目录会按需创建，符号链接和相对路径在返回前解析。
func DataDir() (string, error) {
	var dir string
	if explicit := os.Getenv("WALLE_DATA_DIR"); explicit != "" {
		dir = explicit
	} else {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home dir: %w", err)
		}
		dir = filepath.Join(home, ".walle")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create data dir: %w", err)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve data dir: %w", err)
	}
	canonical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("resolve data dir symlinks: %w", err)
	}
	return canonical, nil
}

// Open 取得数据目录执行锁后打开数据库并执行迁移。
// 锁由 DB 持有，并在 Close 关闭 SQLite 后释放。
func Open() (*DB, error) {
	dir, err := DataDir()
	if err != nil {
		return nil, err
	}
	lock, err := AcquireExecutionLock(dir)
	if err != nil {
		return nil, err
	}
	sqlDB, err := openSQLite(dir)
	if err != nil {
		_ = lock.Release()
		return nil, err
	}
	db := &DB{SQL: sqlDB, executionLock: lock}
	if err := db.migrate(); err != nil {
		_ = sqlDB.Close()
		_ = lock.Release()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	// 草稿归属本次桌面进程。持有数据目录独占锁后，上一进程的未提交副本已不再使用。
	if _, err := sqlDB.Exec(`DELETE FROM chat_attachments WHERE message_id IS NULL`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("清理附件草稿: %w", err)
	}
	log.Printf("[storage] database ready at %s", filepath.Join(dir, "walle.db"))
	return db, nil
}

func openSQLite(dir string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	dbPath := filepath.Join(dir, "walle.db")
	// _txlock=immediate：事务以写锁开始。默认 deferred 事务「先读后写」时锁升级
	// 不触发 busy handler，并发 AppendPart 等读-改-写路径会立即 SQLITE_BUSY。
	sqlDB, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// 写连接保留有限并发，读连接使用同一连接池。
	sqlDB.SetMaxOpenConns(4)
	return sqlDB, nil
}

// DataDir 返回当前数据库持有的规范化数据目录。
func (db *DB) DataDir() string {
	if db.executionLock == nil {
		return ""
	}
	return db.executionLock.Dir()
}

// Close 先关闭 SQLite，再释放数据目录执行锁；重复调用返回同一结果。
func (db *DB) Close() error {
	db.closeOnce.Do(func() {
		if db.SQL != nil {
			db.closeErr = db.SQL.Close()
		}
		if db.executionLock != nil {
			db.closeErr = errors.Join(db.closeErr, db.executionLock.Release())
		}
	})
	return db.closeErr
}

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
