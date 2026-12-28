package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

// DB wraps a pure-Go SQLite database configured for portable single-file use
// and low SSD write amplification.
type DB struct {
	sqlDB     *sql.DB
	path      string
	isMemory  bool
	closeOnce sync.Once
	closeErr  error
}

// Open opens (or creates) the SQLite database at path, applies runtime PRAGMAs,
// and runs pending schema migrations.
func Open(path string) (*DB, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, errors.New("database path cannot be empty")
	}

	absPath, err := filepath.Abs(trimmed)
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}

	return openSQLite(absPath, false)
}

// OpenInMemory opens an isolated in-memory SQLite database with the full schema applied.
// Intended for fast, deterministic unit tests.
func OpenInMemory() (*DB, error) {
	return openSQLite(":memory:", true)
}

func openSQLite(dsn string, isMemory bool) (*DB, error) {
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", dsn, err)
	}

	// Single open connection serializes writes cleanly (preventing SQLITE_BUSY under
	// concurrent background fetches) and guarantees session PRAGMAs and :memory: state persist.
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)

	d := &DB{
		sqlDB:    sqlDB,
		path:     dsn,
		isMemory: isMemory,
	}

	ctx := context.Background()
	if err := d.configurePragmas(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	if err := d.migrate(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return d, nil
}

func (d *DB) configurePragmas(ctx context.Context) error {
	pragmas := []string{
		"PRAGMA foreign_keys = OFF;",
		"PRAGMA busy_timeout = 5000;",
		"PRAGMA synchronous = NORMAL;",
		"PRAGMA temp_store = MEMORY;",
		"PRAGMA cache_size = -16000;",
	}
	if !d.isMemory {
		pragmas = append([]string{"PRAGMA journal_mode = WAL;"}, pragmas...)
	}

	for _, stmt := range pragmas {
		if _, err := d.sqlDB.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply %q: %w", stmt, err)
		}
	}
	return nil
}

// SQL returns the underlying standard-library *sql.DB handle.
func (d *DB) SQL() *sql.DB {
	return d.sqlDB
}

// Path returns the resolved database path (or ":memory:" for in-memory instances).
func (d *DB) Path() string {
	return d.path
}

// WithTx executes fn inside a single SQLite transaction, rolling back automatically
// if fn returns an error or panics.
func (d *DB) WithTx(ctx context.Context, fn func(tx *sql.Tx) error) (err error) {
	tx, err := d.sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	if err = fn(tx); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

// SchemaVersion reads SQLite's PRAGMA user_version.
func (d *DB) SchemaVersion(ctx context.Context) (int, error) {
	var version int
	if err := d.sqlDB.QueryRowContext(ctx, "PRAGMA user_version;").Scan(&version); err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	return version, nil
}

// RebuildFTS rebuilds all FTS5 virtual indexes from their external content tables.
// Useful as a maintenance fallback if an index ever needs manual repair.
func (d *DB) RebuildFTS(ctx context.Context) error {
	return d.WithTx(ctx, func(tx *sql.Tx) error {
		stmts := []string{
			"INSERT INTO bookmarks_fts(bookmarks_fts) VALUES('rebuild');",
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("rebuild fts (%s): %w", stmt, err)
			}
		}
		return nil
	})
}

// Close flushes WAL pages back into the main database file (for portable copying)
// and closes the underlying SQLite connection. Safe to call multiple times.
func (d *DB) Close() error {
	if d == nil || d.sqlDB == nil {
		return nil
	}

	d.closeOnce.Do(func() {
		var checkpointErr error
		if !d.isMemory {
			var busy, logFrames, checkpointed int
			if err := d.sqlDB.QueryRow("PRAGMA wal_checkpoint(TRUNCATE);").Scan(&busy, &logFrames, &checkpointed); err != nil {
				checkpointErr = fmt.Errorf("wal checkpoint on close: %w", err)
			} else if busy != 0 {
				slog.Warn("sqlite wal checkpoint blocked on close",
					"path", d.path,
					"busy", busy,
					"logFrames", logFrames,
					"checkpointed", checkpointed,
				)
			}
		}
		closeErr := d.sqlDB.Close()
		d.closeErr = errors.Join(checkpointErr, closeErr)
	})
	return d.closeErr
}
