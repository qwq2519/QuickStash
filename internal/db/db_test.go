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
		`INSERT INTO sites (domain, url, title, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		"example.com", "https://example.com", "Example Site", 100, 100,
	)
	if err != nil {
		t.Fatalf("insert site: %v", err)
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
	if err := reopened.SQL().QueryRowContext(ctx, "SELECT COUNT(*) FROM sites;").Scan(&count); err != nil {
		t.Fatalf("count sites: %v", err)
	}
	if count != 1 {
		t.Fatalf("sites count after reopen = %d, want 1", count)
	}
}

func TestSchema_StrictModeRejectsInvalidType(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	// Passing a string into an INTEGER column must fail under STRICT.
	_, err := d.SQL().ExecContext(ctx,
		`INSERT INTO sites (domain, url, title, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		"strict.test", "https://strict.test", "Strict", "not-an-integer", 100,
	)
	if err == nil {
		t.Fatal("expected STRICT mode error when inserting text into INTEGER column, got nil")
	}
}

func TestSchema_FTSTriggersAutoSync(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	// 1. Insert site & page and verify trigram FTS5 matches both Chinese and English text.
	res, err := d.SQL().ExecContext(ctx,
		`INSERT INTO sites (domain, url, title, description, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		"memes.example.com", "https://memes.example.com", "猫咪表情包收集站", "QuickStash demo site", 100, 100,
	)
	if err != nil {
		t.Fatalf("insert site: %v", err)
	}
	siteID, _ := res.LastInsertId()

	res, err = d.SQL().ExecContext(ctx,
		`INSERT INTO pages (site_id, url, title, description, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		siteID, "https://memes.example.com/cat/1", "橘猫摊手合集", "可爱搞笑动图", 100, 100,
	)
	if err != nil {
		t.Fatalf("insert page: %v", err)
	}
	pageID, _ := res.LastInsertId()

	assertFTSMatchCount(t, d, "sites_fts", "表情包", 1)
	assertFTSMatchCount(t, d, "sites_fts", "QuickStash", 1)
	assertFTSMatchCount(t, d, "pages_fts", "橘猫摊手", 1)

	// 2. Update title and verify trigger removes old tokens and indexes new tokens.
	if _, err := d.SQL().ExecContext(ctx,
		`UPDATE sites SET title = ?, updated_at = ? WHERE id = ?`,
		"工具导航站点", 200, siteID,
	); err != nil {
		t.Fatalf("update site: %v", err)
	}
	assertFTSMatchCount(t, d, "sites_fts", "表情包", 0)
	assertFTSMatchCount(t, d, "sites_fts", "工具导航", 1)

	if _, err := d.SQL().ExecContext(ctx,
		`UPDATE pages SET description = ?, updated_at = ? WHERE id = ?`,
		"精选壁纸收藏", 200, pageID,
	); err != nil {
		t.Fatalf("update page: %v", err)
	}
	assertFTSMatchCount(t, d, "pages_fts", "可爱搞笑", 0)
	assertFTSMatchCount(t, d, "pages_fts", "精选壁纸", 1)

	// 3. Delete rows and verify triggers purge FTS entries.
	if _, err := d.SQL().ExecContext(ctx, `DELETE FROM pages WHERE id = ?`, pageID); err != nil {
		t.Fatalf("delete page: %v", err)
	}
	assertFTSMatchCount(t, d, "pages_fts", "精选壁纸", 0)

	if _, err := d.SQL().ExecContext(ctx, `DELETE FROM sites WHERE id = ?`, siteID); err != nil {
		t.Fatalf("delete site: %v", err)
	}
	assertFTSMatchCount(t, d, "sites_fts", "工具导航", 0)

	// 4. Verify manual FTS rebuild helper succeeds.
	if err := d.RebuildFTS(ctx); err != nil {
		t.Fatalf("RebuildFTS: %v", err)
	}
}

func TestWithTx_RollbackOnError(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	sentinel := errors.New("abort transaction")
	err := d.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO tags (name, created_at) VALUES (?, ?)`,
			"rollback-tag", 100,
		); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("WithTx err = %v, want %v", err, sentinel)
	}

	var count int
	if err := d.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM tags;`).Scan(&count); err != nil {
		t.Fatalf("count tags: %v", err)
	}
	if count != 0 {
		t.Fatalf("tags count = %d, want 0 after rollback", count)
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

func TestSchema_TagsCaseSensitiveUnique(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	// Different casing must coexist as separate tags.
	for _, name := range []string{"goland", "Goland"} {
		if _, err := d.SQL().ExecContext(ctx,
			`INSERT INTO tags (name, created_at) VALUES (?, ?)`,
			name, 100,
		); err != nil {
			t.Fatalf("insert tag %q: %v", name, err)
		}
	}

	// Exact duplicate must still be rejected by UNIQUE constraint.
	if _, err := d.SQL().ExecContext(ctx,
		`INSERT INTO tags (name, created_at) VALUES (?, ?)`,
		"goland", 200,
	); err == nil {
		t.Fatal("expected UNIQUE constraint error for exact duplicate tag name, got nil")
	}

	var count int
	if err := d.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM tags;`).Scan(&count); err != nil {
		t.Fatalf("count tags: %v", err)
	}
	if count != 2 {
		t.Fatalf("tags count = %d, want 2", count)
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
	empty, err := QueryAll(ctx, d.SQL(), `SELECT name FROM tags ORDER BY name ASC;`, scanName)
	if err != nil {
		t.Fatalf("QueryAll empty: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("QueryAll empty = %#v, want non-nil empty slice", empty)
	}

	// QueryOne translates sql.ErrNoRows into (zero, false, nil).
	gotName, found, err := QueryOne(ctx, d.SQL(), `SELECT name FROM tags WHERE id = ?;`, scanName, 999)
	if err != nil || found || gotName != "" {
		t.Fatalf("QueryOne missing = (%q, %v, %v), want (\"\", false, nil)", gotName, found, err)
	}

	// WithTxResult returns the committed value and rolls back on error.
	insertedID, err := WithTxResult(ctx, d, func(tx *sql.Tx) (int64, error) {
		res, err := tx.ExecContext(ctx, `INSERT INTO tags (name, created_at) VALUES (?, ?);`, "alpha", 100)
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
		if _, err := tx.ExecContext(ctx, `INSERT INTO tags (name, created_at) VALUES (?, ?);`, "rolled_back", 100); err != nil {
			return 0, err
		}
		return 42, sentinel
	})
	if !errors.Is(err, sentinel) || abortedVal != 0 {
		t.Fatalf("WithTxResult rollback = (%d, %v), want (0, %v)", abortedVal, err, sentinel)
	}

	gotName, found, err = QueryOne(ctx, d.SQL(), `SELECT name FROM tags WHERE id = ?;`, scanName, insertedID)
	if err != nil || !found || gotName != "alpha" {
		t.Fatalf("QueryOne found = (%q, %v, %v), want (\"alpha\", true, nil)", gotName, found, err)
	}

	all, err := QueryAll(ctx, d.SQL(), `SELECT name FROM tags ORDER BY name ASC;`, scanName)
	if err != nil || !slices.Equal(all, []string{"alpha"}) {
		t.Fatalf("QueryAll = (%v, %v), want [alpha]", all, err)
	}

	// IsUniqueErr detects SQLite UNIQUE constraint violations without false positives.
	_, dupErr := d.SQL().ExecContext(ctx, `INSERT INTO tags (name, created_at) VALUES (?, ?);`, "alpha", 200)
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
}

func assertFTSMatchCount(t *testing.T, d *DB, ftsTable, query string, want int) {
	t.Helper()
	var got int
	stmt := "SELECT COUNT(*) FROM " + ftsTable + " WHERE " + ftsTable + " MATCH ?;"
	if err := d.SQL().QueryRowContext(context.Background(), stmt, `"`+query+`"`).Scan(&got); err != nil {
		t.Fatalf("query %s for %q: %v", ftsTable, query, err)
	}
	if got != want {
		t.Fatalf("%s MATCH %q count = %d, want %d", ftsTable, query, got, want)
	}
}
