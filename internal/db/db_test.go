package db

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func openTestDB(t *testing.T) *DB {
	t.Helper()
	d, err := OpenInMemory()
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	t.Cleanup(func() {
		_ = d.Close()
	})
	return d
}

func TestOpen_FileBackedPragmasAndIdempotency(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "QuickStashData", "quickstash.db")

	d, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open returned error: %v", err)
	}

	var journalMode string
	if err := d.SQL().QueryRowContext(ctx, "PRAGMA journal_mode;").Scan(&journalMode); err != nil {
		t.Fatalf("query journal_mode: %v", err)
	}
	if strings.ToLower(journalMode) != "wal" {
		t.Fatalf("journal_mode = %q, want %q", journalMode, "wal")
	}

	var fk int
	if err := d.SQL().QueryRowContext(ctx, "PRAGMA foreign_keys;").Scan(&fk); err != nil {
		t.Fatalf("query foreign_keys: %v", err)
	}
	if fk != 0 {
		t.Fatalf("foreign_keys = %d, want 0", fk)
	}

	ver, err := d.SchemaVersion(ctx)
	if err != nil {
		t.Fatalf("SchemaVersion: %v", err)
	}
	if ver != 1 {
		t.Fatalf("SchemaVersion = %d, want 1", ver)
	}

	// Insert a row and reopen to ensure migrations are idempotent and data persists across WAL checkpoint.
	_, err = d.SQL().ExecContext(ctx,
		`INSERT INTO bookmarks (url, domain, title, created_at) VALUES (?, ?, ?, ?);`,
		"https://example.com", "example.com", "Example", 100,
	)
	if err != nil {
		t.Fatalf("insert bookmark: %v", err)
	}
	if err := d.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen Open returned error: %v", err)
	}
	defer reopened.Close()

	var count int
	if err := reopened.SQL().QueryRowContext(ctx, "SELECT COUNT(*) FROM bookmarks;").Scan(&count); err != nil {
		t.Fatalf("count bookmarks: %v", err)
	}
	if count != 1 {
		t.Fatalf("bookmarks count after reopen = %d, want 1", count)
	}
}

func TestSchema_StrictModeAndConstraints(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	// Passing text into an INTEGER column must fail under STRICT.
	_, err := d.SQL().ExecContext(ctx,
		`INSERT INTO bookmarks (url, domain, title, created_at) VALUES (?, ?, ?, ?);`,
		"https://strict.test", "strict.test", "Strict", "not-an-integer",
	)
	if err == nil {
		t.Fatal("expected STRICT mode error when inserting text into INTEGER column, got nil")
	}

	// Multiple bookmarks sharing the same domain are allowed in the flat bookmarks table.
	for i := range 2 {
		if _, err := d.SQL().ExecContext(ctx,
			`INSERT INTO bookmarks (url, domain, title, created_at) VALUES (?, ?, ?, ?);`,
			"https://github.com/repo", "github.com", "Repo", 100+i,
		); err != nil {
			t.Fatalf("insert bookmark %d: %v", i, err)
		}
	}

	// domain_icons enforces case-insensitive primary key uniqueness on domain.
	if _, err := d.SQL().ExecContext(ctx,
		`INSERT INTO domain_icons (domain, icon_key) VALUES (?, ?);`,
		"github.com", "abc.png",
	); err != nil {
		t.Fatalf("insert domain_icon: %v", err)
	}
	if _, err := d.SQL().ExecContext(ctx,
		`INSERT INTO domain_icons (domain, icon_key) VALUES (?, ?);`,
		"GITHUB.COM", "def.png",
	); err == nil {
		t.Fatal("expected primary key constraint error for case-insensitive duplicate domain_icons")
	}

	// bookmark_tags enforces unique tag names.
	if _, err := d.SQL().ExecContext(ctx, `INSERT INTO bookmark_tags (name) VALUES (?);`, "go"); err != nil {
		t.Fatalf("insert tag: %v", err)
	}
	if _, err := d.SQL().ExecContext(ctx, `INSERT INTO bookmark_tags (name) VALUES (?);`, "go"); !IsUniqueErr(err) {
		t.Fatalf("duplicate bookmark_tag err = %v, want unique error", err)
	}
}

func TestWithTx_RollbackOnError(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	sentinel := errors.New("abort transaction")
	err := d.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO bookmark_tags (name) VALUES (?);`, "rollback-tag"); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("WithTx err = %v, want %v", err, sentinel)
	}

	var count int
	if err := d.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM bookmark_tags;`).Scan(&count); err != nil {
		t.Fatalf("count bookmark_tags: %v", err)
	}
	if count != 0 {
		t.Fatalf("bookmark_tags count = %d, want 0 after rollback", count)
	}
}

func TestMigrate_RejectsNewerSchemaVersion(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "future.db")

	d, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := d.SQL().ExecContext(ctx, "PRAGMA user_version = 999;"); err != nil {
		t.Fatalf("set future user_version: %v", err)
	}
	if err := d.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if _, err := Open(dbPath); err == nil {
		t.Fatal("expected error when opening database with newer schema version, got nil")
	}
}

func TestQueryHelpersAndPlaceholders(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	scanName := func(s RowScanner) (string, error) {
		var name string
		err := s.Scan(&name)
		return name, err
	}

	// Empty QueryAll must return a non-nil empty slice for safe JSON serialization.
	empty, err := QueryAll(ctx, d.SQL(), `SELECT name FROM bookmark_tags ORDER BY name ASC;`, scanName)
	if err != nil {
		t.Fatalf("QueryAll empty: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("QueryAll empty = %#v, want non-nil empty slice", empty)
	}

	// QueryOne translates sql.ErrNoRows into (zero, false, nil).
	gotName, found, err := QueryOne(ctx, d.SQL(), `SELECT name FROM bookmark_tags WHERE id = ?;`, scanName, 999)
	if err != nil || found || gotName != "" {
		t.Fatalf("QueryOne missing = (%q, %v, %v), want (\"\", false, nil)", gotName, found, err)
	}

	// WithTxResult returns the committed value and rolls back on error.
	insertedID, err := WithTxResult(ctx, d, func(tx *sql.Tx) (int64, error) {
		res, err := tx.ExecContext(ctx, `INSERT INTO bookmark_tags (name) VALUES (?);`, "alpha")
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	})
	if err != nil || insertedID <= 0 {
		t.Fatalf("WithTxResult commit = (%d, %v), want positive ID", insertedID, err)
	}

	sentinel := errors.New("abort tx result")
	abortedVal, err := WithTxResult(ctx, d, func(tx *sql.Tx) (int64, error) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO bookmark_tags (name) VALUES (?);`, "rolled_back"); err != nil {
			return 0, err
		}
		return 42, sentinel
	})
	if !errors.Is(err, sentinel) || abortedVal != 0 {
		t.Fatalf("WithTxResult rollback = (%d, %v), want (0, %v)", abortedVal, err, sentinel)
	}

	gotName, found, err = QueryOne(ctx, d.SQL(), `SELECT name FROM bookmark_tags WHERE id = ?;`, scanName, insertedID)
	if err != nil || !found || gotName != "alpha" {
		t.Fatalf("QueryOne found = (%q, %v, %v), want (\"alpha\", true, nil)", gotName, found, err)
	}

	all, err := QueryAll(ctx, d.SQL(), `SELECT name FROM bookmark_tags ORDER BY name ASC;`, scanName)
	if err != nil || !slices.Equal(all, []string{"alpha"}) {
		t.Fatalf("QueryAll = (%v, %v), want [alpha]", all, err)
	}

	// IsUniqueErr detects SQLite UNIQUE constraint violations without false positives.
	_, dupErr := d.SQL().ExecContext(ctx, `INSERT INTO bookmark_tags (name) VALUES (?);`, "alpha")
	if !IsUniqueErr(dupErr) {
		t.Fatalf("IsUniqueErr(%v) = false, want true", dupErr)
	}
	if IsUniqueErr(nil) || IsUniqueErr(errors.New("other error")) {
		t.Fatal("IsUniqueErr returned true for non-unique errors")
	}

	// Placeholders and PairPlaceholders handle zero, single, and multiple counts.
	if Placeholders(0) != "" || Placeholders(1) != "?" || Placeholders(3) != "?,?,?" {
		t.Fatalf("unexpected Placeholders output: %q %q %q", Placeholders(0), Placeholders(1), Placeholders(3))
	}
	if PairPlaceholders(0) != "" || PairPlaceholders(1) != "(?,?)" || PairPlaceholders(2) != "(?,?),(?,?)" {
		t.Fatalf("unexpected PairPlaceholders output: %q %q %q", PairPlaceholders(0), PairPlaceholders(1), PairPlaceholders(2))
	}

	// ScanScalar, ScanIDCount, and ToAnyArgs work across typed queries.
	count, found, err := QueryOne(ctx, d.SQL(), `SELECT COUNT(*) FROM bookmark_tags WHERE name IN (?);`, ScanScalar[int], ToAnyArgs([]string{"alpha"})...)
	if err != nil || !found || count != 1 {
		t.Fatalf("ScanScalar[int] = (%d, %v, %v), want (1, true, nil)", count, found, err)
	}
	idCounts, err := QueryAll(ctx, d.SQL(), `SELECT id, COUNT(*) FROM bookmark_tags GROUP BY id;`, ScanIDCount)
	if err != nil || len(idCounts) != 1 || idCounts[0].ID != insertedID || idCounts[0].Count != 1 {
		t.Fatalf("ScanIDCount = (%+v, %v), want [{ID:%d Count:1}]", idCounts, err, insertedID)
	}
}

func TestOpen_RejectsEmptyPathAndCloseIsIdempotent(t *testing.T) {
	for _, raw := range []string{"", "   "} {
		if _, err := Open(raw); err == nil {
			t.Fatalf("Open(%q) expected error, got nil", raw)
		}
	}

	dbPath := filepath.Join(t.TempDir(), "idempotent.db")
	d, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := d.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := d.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestWithTx_RollbackOnPanic(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic to propagate out of WithTx")
			}
		}()
		_ = d.WithTx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `INSERT INTO bookmark_tags (name) VALUES (?);`, "panic-tag"); err != nil {
				return err
			}
			panic("boom")
		})
	}()

	count, _, err := QueryOne(ctx, d.SQL(), `SELECT COUNT(*) FROM bookmark_tags;`, ScanScalar[int])
	if err != nil || count != 0 {
		t.Fatalf("bookmark_tags count after panic rollback = (%d, %v), want (0, nil)", count, err)
	}
}
