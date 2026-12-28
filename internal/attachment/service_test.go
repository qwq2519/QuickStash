package attachment

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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
	beforeScan, _, _ := scanDiskOrphans(ctx, dataDir, filesDir, map[string]struct{}{})
	if _, err := svc.AddFiles(ctx, siteID, []string{pdfSrc, filepath.Join(srcDir, "missing.bin")}); !errors.Is(err, ErrInvalidFile) {
		t.Fatalf("AddFiles with missing item err = %v, want ErrInvalidFile", err)
	}
	afterScan, _, _ := scanDiskOrphans(ctx, dataDir, filesDir, map[string]struct{}{})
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

func TestServiceAddFiles_ZeroByteFileAndPathGuards(t *testing.T) {
	ctx := context.Background()
	svc, database, dataDir, filesDir := newTestAttachmentEnv(t)
	siteID := seedBookmarkRow(t, database, "empty.dev", "https://empty.dev")

	emptySrc := filepath.Join(t.TempDir(), "empty.dat")
	if err := os.WriteFile(emptySrc, nil, 0o644); err != nil {
		t.Fatalf("write empty file: %v", err)
	}

	added, err := svc.AddFiles(ctx, siteID, []string{emptySrc})
	if err != nil || len(added) != 1 {
		t.Fatalf("AddFiles(0-byte) = (%+v, %v), want 1 item", added, err)
	}
	if added[0].FileSize != 0 || added[0].MimeType != "application/octet-stream" {
		t.Fatalf("0-byte attachment = %+v, want size=0 mime=application/octet-stream", added[0])
	}
	resolved, err := svc.ResolveFilePath(ctx, added[0].ID)
	if err != nil {
		t.Fatalf("ResolveFilePath(0-byte): %v", err)
	}
	info, err := os.Stat(resolved)
	if err != nil || info.Size() != 0 {
		t.Fatalf("stat 0-byte managed file = (%v, %v)", info, err)
	}

	// Verify lexical traversal and symlink escape rejections in resolveManagedPath.
	for _, bad := range []string{
		"",
		"/etc/passwd",
		"files/../config.toml",
		`files\2026\12\a.txt`,
		"files/2026/12/a.txt:stream",
		"other/2026/12/a.txt",
	} {
		if _, err := resolveManagedPath(dataDir, filesDir, bad); !errors.Is(err, ErrPathOutsideRoot) {
			t.Errorf("resolveManagedPath(%q) err = %v, want ErrPathOutsideRoot", bad, err)
		}
	}

	outsideFile := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	linkPath := filepath.Join(filesDir, "escape.txt")
	if os.Symlink(outsideFile, linkPath) == nil {
		if _, err := resolveManagedPath(dataDir, filesDir, "files/escape.txt"); !errors.Is(err, ErrPathOutsideRoot) {
			t.Fatalf("resolveManagedPath symlink escape err = %v, want ErrPathOutsideRoot", err)
		}
	}
}

func TestMaintenanceGate_ExclusionAndCancel(t *testing.T) {
	var gate maintenanceGate
	ctx := context.Background()

	// Multiple imports can hold the gate concurrently.
	if err := gate.acquireImport(ctx); err != nil {
		t.Fatalf("first acquireImport: %v", err)
	}
	if err := gate.acquireImport(ctx); err != nil {
		t.Fatalf("second acquireImport: %v", err)
	}

	// Maintenance blocks until active imports release, and honors ctx cancellation.
	cancelCtx, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	if err := gate.acquireMaintenance(cancelCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("acquireMaintenance with timeout = %v, want DeadlineExceeded", err)
	}

	// After the canceled waiter leaves, a new import must not be starved or deadlocked.
	if err := gate.acquireImport(ctx); err != nil {
		t.Fatalf("acquireImport after canceled maintenance: %v", err)
	}
	gate.releaseImport()

	// Start a real maintenance waiter, then release both active imports.
	maintAcquired := make(chan error, 1)
	go func() {
		maintAcquired <- gate.acquireMaintenance(ctx)
	}()

	gate.releaseImport()
	select {
	case err := <-maintAcquired:
		t.Fatalf("maintenance acquired while one import still active: err=%v", err)
	case <-time.After(20 * time.Millisecond):
	}

	gate.releaseImport()
	select {
	case err := <-maintAcquired:
		if err != nil {
			t.Fatalf("acquireMaintenance failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("maintenance did not acquire after all imports released")
	}

	// While maintenance is running, imports wait and honor cancellation.
	impCancelCtx, impCancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer impCancel()
	if err := gate.acquireImport(impCancelCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("acquireImport while maintenance active = %v, want DeadlineExceeded", err)
	}

	gate.releaseMaintenance()
	if err := gate.acquireImport(ctx); err != nil {
		t.Fatalf("acquireImport after releaseMaintenance: %v", err)
	}
	gate.releaseImport()
}

func TestServiceAddFilesAndCleanOrphans_ConcurrentNoDataLoss(t *testing.T) {
	ctx := context.Background()
	svc, database, _, filesDir := newTestAttachmentEnv(t)
	siteID := seedBookmarkRow(t, database, "race.dev", "https://race.dev")

	srcDir := t.TempDir()
	const importRounds = 12
	srcFiles := make([]string, importRounds)
	for i := range importRounds {
		p := filepath.Join(srcDir, fmt.Sprintf("doc-%02d.bin", i))
		payload := bytes.Repeat([]byte{byte('a' + i%26)}, 8192)
		if err := os.WriteFile(p, payload, 0o644); err != nil {
			t.Fatalf("write src %d: %v", i, err)
		}
		srcFiles[i] = p
	}

	// Seed a real orphan so CleanOrphans actually performs disk deletion concurrently.
	orphanPath := filepath.Join(filesDir, "2026", "12", "deadbeef_orphan.txt")
	if err := os.MkdirAll(filepath.Dir(orphanPath), 0o755); err != nil {
		t.Fatalf("mkdir orphan dir: %v", err)
	}
	if err := os.WriteFile(orphanPath, []byte("orphan"), 0o644); err != nil {
		t.Fatalf("write orphan: %v", err)
	}

	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		created   []Attachment
		firstErr  error
		recordErr = func(err error) {
			mu.Lock()
			if firstErr == nil {
				firstErr = err
			}
			mu.Unlock()
		}
	)

	// Concurrent importers.
	for i := range importRounds {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			atts, err := svc.AddFiles(ctx, siteID, []string{srcFiles[idx]})
			if err != nil {
				recordErr(fmt.Errorf("AddFiles %d: %w", idx, err))
				return
			}
			mu.Lock()
			created = append(created, atts...)
			mu.Unlock()
		}(i)
	}

	// Concurrent orphan cleaners and scanners.
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.ScanOrphans(ctx); err != nil {
				recordErr(fmt.Errorf("ScanOrphans: %w", err))
			}
			if _, err := svc.CleanOrphans(ctx); err != nil {
				recordErr(fmt.Errorf("CleanOrphans: %w", err))
			}
		}()
	}

	wg.Wait()
	if firstErr != nil {
		t.Fatalf("concurrent run failed: %v", firstErr)
	}
	if len(created) != importRounds {
		t.Fatalf("created %d attachments, want %d", len(created), importRounds)
	}

	// Every imported attachment must still exist on disk with intact size.
	for _, att := range created {
		resolved, err := svc.ResolveFilePath(ctx, att.ID)
		if err != nil {
			t.Fatalf("attachment id=%d (%s) lost after concurrent CleanOrphans: %v", att.ID, att.RelPath, err)
		}
		info, err := os.Stat(resolved)
		if err != nil || info.Size() != 8192 {
			t.Fatalf("attachment id=%d file corrupted: info=%v err=%v", att.ID, info, err)
		}
	}

	// Real orphan must have been cleaned and no leftover orphans should remain.
	if _, err := os.Stat(orphanPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected seeded orphan to be removed, stat err=%v", err)
	}
	report, err := svc.ScanOrphans(ctx)
	if err != nil || report.OrphanedRecords != 0 || len(report.OrphanedFiles) != 0 {
		t.Fatalf("final ScanOrphans = (%+v, %v), want completely clean", report, err)
	}
}
