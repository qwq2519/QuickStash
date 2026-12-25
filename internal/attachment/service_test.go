package attachment

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"quickstash/internal/db"
)

func newTestAttachmentEnv(t *testing.T) (*Service, *db.DB, string, string) {
	t.Helper()
	database, err := db.OpenInMemory()
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	dataDir := filepath.Join(t.TempDir(), "QuickStashData")
	filesDir := filepath.Join(dataDir, "files")
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		t.Fatalf("mkdir filesDir: %v", err)
	}

	svc, err := NewService(database, Options{
		DataDir:  dataDir,
		FilesDir: filesDir,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return svc, database, dataDir, filesDir
}

func seedBookmarkRow(t *testing.T, database *db.DB, domain, url string) int64 {
	t.Helper()
	res, err := database.SQL().Exec(
		`INSERT INTO bookmarks (parent_id, domain, url, title, description, favicon_key, created_at, updated_at) VALUES (NULL, ?, ?, ?, '', '', 100, 100);`,
		domain, url, domain,
	)
	if err != nil {
		t.Fatalf("seed bookmark: %v", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("LastInsertId: %v", err)
	}
	return id
}

func TestServiceAddListUpdateResolveAndDelete(t *testing.T) {
	ctx := context.Background()
	svc, database, dataDir, filesDir := newTestAttachmentEnv(t)
	siteID := seedBookmarkRow(t, database, "example.com", "https://example.com")

	// Empty list returns non-nil empty slice.
	empty, err := svc.ListByBookmark(ctx, siteID)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("initial ListByBookmark = (%#v, %v), want non-nil empty", empty, err)
	}
	// Missing bookmark rejects AddFiles.
	if _, err := svc.AddFiles(ctx, 99999, []string{"/tmp/x"}); !errors.Is(err, ErrBookmarkNotFound) {
		t.Fatalf("AddFiles missing bookmark err = %v, want ErrBookmarkNotFound", err)
	}

	srcDir := t.TempDir()
	pdfBytes := []byte("%PDF-1.7 sample content")
	pdfSrc := filepath.Join(srcDir, "Go: Guide <v1>.pdf")
	if err := os.WriteFile(pdfSrc, pdfBytes, 0o644); err != nil {
		t.Fatalf("write pdfSrc: %v", err)
	}
	txtBytes := []byte("plain notes")
	txtSrc := filepath.Join(srcDir, "notes.txt")
	if err := os.WriteFile(txtSrc, txtBytes, 0o644); err != nil {
		t.Fatalf("write txtSrc: %v", err)
	}

	added, err := svc.AddFiles(ctx, siteID, []string{pdfSrc, txtSrc})
	if err != nil || len(added) != 2 {
		t.Fatalf("AddFiles = (%+v, %v), want 2", added, err)
	}
	if added[0].OriginalName != "Go: Guide <v1>.pdf" || !strings.HasPrefix(added[0].RelPath, "files/") || !strings.HasSuffix(added[0].RelPath, ".pdf") {
		t.Fatalf("unexpected first attachment: %+v", added[0])
	}
	if strings.ContainsAny(filepath.Base(added[0].RelPath), `:<>`) {
		t.Fatalf("sanitized filename still contains unsafe chars: %q", added[0].RelPath)
	}
	if added[0].FileSize != int64(len(pdfBytes)) || added[0].SortOrder != 0 || added[1].SortOrder != 1 {
		t.Fatalf("size/sortOrder mismatch: %+v", added)
	}

	// Verify copied bytes match source and ResolveFilePath returns valid absolute path inside filesDir.
	resolved0, err := svc.ResolveFilePath(ctx, added[0].ID)
	if err != nil {
		t.Fatalf("ResolveFilePath: %v", err)
	}
	diskBytes, err := os.ReadFile(resolved0)
	if err != nil || !bytes.Equal(diskBytes, pdfBytes) {
		t.Fatalf("copied file mismatch: err=%v got=%q", err, diskBytes)
	}

	// UpdateNote updates note cleanly.
	updated, err := svc.UpdateNote(ctx, added[0].ID, "  important spec  ")
	if err != nil || updated.Note != "important spec" {
		t.Fatalf("UpdateNote = (%+v, %v)", updated, err)
	}

	// Delete with deleteFile=true removes both row and disk file.
	if err := svc.Delete(ctx, added[0].ID, true); err != nil {
		t.Fatalf("Delete(deleteFile=true): %v", err)
	}
	if _, err := os.Stat(resolved0); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected managed file to be removed, stat err=%v", err)
	}

	// Delete with deleteFile=false removes DB row but keeps disk file on disk.
	resolved1, err := svc.ResolveFilePath(ctx, added[1].ID)
	if err != nil {
		t.Fatalf("ResolveFilePath #2: %v", err)
	}
	if err := svc.Delete(ctx, added[1].ID, false); err != nil {
		t.Fatalf("Delete(deleteFile=false): %v", err)
	}
	if _, err := os.Stat(resolved1); err != nil {
		t.Fatalf("expected managed file to remain when deleteFile=false, stat err=%v", err)
	}
	listAfter, err := svc.ListByBookmark(ctx, siteID)
	if err != nil || len(listAfter) != 0 {
		t.Fatalf("ListByBookmark after deletes = (%+v, %v), want empty", listAfter, err)
	}

	// Invalid source in a batch rolls back already-copied files in that batch.
	beforeScan, _, _ := scanDiskOrphans(dataDir, filesDir, map[string]struct{}{})
	if _, err := svc.AddFiles(ctx, siteID, []string{pdfSrc, filepath.Join(srcDir, "missing.bin")}); !errors.Is(err, ErrInvalidFile) {
		t.Fatalf("AddFiles with missing item err = %v, want ErrInvalidFile", err)
	}
	afterScan, _, _ := scanDiskOrphans(dataDir, filesDir, map[string]struct{}{})
	if len(afterScan) != len(beforeScan) {
		t.Fatalf("failed AddFiles leaked disk files: before=%d after=%d", len(beforeScan), len(afterScan))
	}
}

func TestServiceBookmarkHookAndOrphanCleanup(t *testing.T) {
	ctx := context.Background()
	svc, database, dataDir, filesDir := newTestAttachmentEnv(t)
	siteA := seedBookmarkRow(t, database, "a.dev", "https://a.dev")
	siteB := seedBookmarkRow(t, database, "b.dev", "https://b.dev")

	srcDir := t.TempDir()
	fA := filepath.Join(srcDir, "a.txt")
	fB := filepath.Join(srcDir, "b.txt")
	_ = os.WriteFile(fA, []byte("aaaa"), 0o644)
	_ = os.WriteFile(fB, []byte("bbbbbb"), 0o644)

	attsA, err := svc.AddFiles(ctx, siteA, []string{fA})
	if err != nil {
		t.Fatalf("AddFiles siteA: %v", err)
	}
	attsB, err := svc.AddFiles(ctx, siteB, []string{fB})
	if err != nil {
		t.Fatalf("AddFiles siteB: %v", err)
	}

	// CountByBookmarks matches hook contract.
	counts, err := svc.CountByBookmarks(ctx, []int64{siteA, siteB, 9999})
	if err != nil || counts[siteA] != 1 || counts[siteB] != 1 || counts[9999] != 0 {
		t.Fatalf("CountByBookmarks = (%+v, %v)", counts, err)
	}

	// 1. DeleteByBookmarkTx with deleteFiles=true removes DB rows + disk file after commit.
	pathA, err := svc.ResolveFilePath(ctx, attsA[0].ID)
	if err != nil {
		t.Fatalf("ResolveFilePath A: %v", err)
	}
	var onCommit func()
	err = database.WithTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		onCommit, txErr = svc.DeleteByBookmarkTx(ctx, tx, siteA, true)
		if txErr != nil {
			return txErr
		}
		_, txErr = tx.ExecContext(ctx, `DELETE FROM bookmarks WHERE id = ?;`, siteA)
		return txErr
	})
	if err != nil {
		t.Fatalf("tx delete siteA: %v", err)
	}
	// Disk file must still exist before onCommit runs.
	if _, err := os.Stat(pathA); err != nil {
		t.Fatalf("file A deleted before onCommit: %v", err)
	}
	if onCommit != nil {
		onCommit()
	}
	if _, err := os.Stat(pathA); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file A should be deleted after onCommit, err=%v", err)
	}

	// 2. DeleteByBookmarkTx with deleteFiles=false deletes DB rows but keeps file B as a disk orphan.
	pathB, err := svc.ResolveFilePath(ctx, attsB[0].ID)
	if err != nil {
		t.Fatalf("ResolveFilePath B: %v", err)
	}
	err = database.WithTx(ctx, func(tx *sql.Tx) error {
		hook, txErr := svc.DeleteByBookmarkTx(ctx, tx, siteB, false)
		if txErr != nil || hook != nil {
			return txErr
		}
		_, txErr = tx.ExecContext(ctx, `DELETE FROM bookmarks WHERE id = ?;`, siteB)
		return txErr
	})
	if err != nil {
		t.Fatalf("tx delete siteB: %v", err)
	}
	if _, err := os.Stat(pathB); err != nil {
		t.Fatalf("file B should remain on disk when deleteFiles=false: %v", err)
	}

	// 3. Inject an orphaned DB row (nonexistent bookmark_id) and a leftover .tmp file.
	if _, err := database.SQL().Exec(
		`INSERT INTO attachments (bookmark_id, rel_path, original_name, mime_type, file_size, note, sort_order, created_at) VALUES (88888, 'files/2026/12/ghost.txt', 'ghost.txt', 'text/plain', 0, '', 0, 100);`,
	); err != nil {
		t.Fatalf("seed orphan row: %v", err)
	}
	tmpLeftover := filepath.Join(filesDir, "2026", "12", "att-stale.tmp")
	if err := os.MkdirAll(filepath.Dir(tmpLeftover), 0o755); err != nil {
		t.Fatalf("mkdir tmp dir: %v", err)
	}
	if err := os.WriteFile(tmpLeftover, []byte("1234"), 0o644); err != nil {
		t.Fatalf("write tmp leftover: %v", err)
	}

	// ScanOrphans finds 1 orphaned DB record and 2 unreferenced disk files (file B + stale tmp).
	report, err := svc.ScanOrphans(ctx)
	if err != nil {
		t.Fatalf("ScanOrphans: %v", err)
	}
	if report.OrphanedRecords != 1 || len(report.OrphanedFiles) != 2 || report.TotalBytes != 10 {
		t.Fatalf("ScanOrphans = %+v, want 1 record, 2 files, 10 bytes", report)
	}

	// CleanOrphans removes both the orphan record and the 2 disk files.
	cleaned, err := svc.CleanOrphans(ctx)
	if err != nil {
		t.Fatalf("CleanOrphans: %v", err)
	}
	if cleaned.RemovedRecords != 1 || cleaned.RemovedFiles != 2 || cleaned.FreedBytes != 10 {
		t.Fatalf("CleanOrphans = %+v, want 1/2/10", cleaned)
	}

	// Second scan is completely clean.
	afterReport, err := svc.ScanOrphans(ctx)
	if err != nil || afterReport.OrphanedRecords != 0 || afterReport.OrphanedFiles == nil || len(afterReport.OrphanedFiles) != 0 {
		t.Fatalf("ScanOrphans after clean = (%+v, %v), want 0/[]", afterReport, err)
	}
	if _, err := os.Stat(dataDir); err != nil {
		t.Fatalf("dataDir must still exist: %v", err)
	}
}
