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
		`INSERT INTO bookmarks (url, domain, title, description, created_at) VALUES (?, ?, ?, '', 100);`,
		url, domain, domain,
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
	bookmarkID := seedBookmarkRow(t, database, "example.com", "https://example.com")

	// Empty list returns non-nil empty slice.
	empty, err := svc.ListByBookmark(ctx, bookmarkID)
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

	added, err := svc.AddFiles(ctx, bookmarkID, []string{pdfSrc, txtSrc})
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

	// UpdateDescription updates cleanly and skips DB write when unchanged.
	updated, err := svc.UpdateDescription(ctx, added[0].ID, "  important spec  ")
	if err != nil || updated.Description != "important spec" {
		t.Fatalf("UpdateDescription = (%+v, %v)", updated, err)
	}
	same, err := svc.UpdateDescription(ctx, added[0].ID, "important spec")
	if err != nil || same.Description != "important spec" {
		t.Fatalf("UpdateDescription no-op = (%+v, %v)", same, err)
	}

	// Delete removes both DB row and managed disk copy.
	if err := svc.Delete(ctx, added[0].ID); err != nil {
		t.Fatalf("Delete #0: %v", err)
	}
	if _, err := os.Stat(resolved0); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected managed file #0 to be removed, stat err=%v", err)
	}

	resolved1, err := svc.ResolveFilePath(ctx, added[1].ID)
	if err != nil {
		t.Fatalf("ResolveFilePath #1: %v", err)
	}
	if err := svc.Delete(ctx, added[1].ID); err != nil {
		t.Fatalf("Delete #1: %v", err)
	}
	if _, err := os.Stat(resolved1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected managed file #1 to be removed, stat err=%v", err)
	}

	listAfter, err := svc.ListByBookmark(ctx, bookmarkID)
	if err != nil || len(listAfter) != 0 {
		t.Fatalf("ListByBookmark after deletes = (%+v, %v), want empty", listAfter, err)
	}

	// Invalid source in a batch rolls back already-copied files in that batch.
	beforeScan, _, _ := scanDiskOrphans(ctx, dataDir, filesDir, map[string]struct{}{})
	if _, err := svc.AddFiles(ctx, bookmarkID, []string{pdfSrc, filepath.Join(srcDir, "missing.bin")}); !errors.Is(err, ErrInvalidFile) {
		t.Fatalf("AddFiles with missing item err = %v, want ErrInvalidFile", err)
	}
	afterScan, _, _ := scanDiskOrphans(ctx, dataDir, filesDir, map[string]struct{}{})
	if len(afterScan) != len(beforeScan) {
		t.Fatalf("failed AddFiles leaked disk files: before=%d after=%d", len(beforeScan), len(afterScan))
	}
}

func TestServiceBookmarkHookAndConfirmedOrphanCleanup(t *testing.T) {
	ctx := context.Background()
	svc, database, dataDir, filesDir := newTestAttachmentEnv(t)
	bmA := seedBookmarkRow(t, database, "a.dev", "https://a.dev")
	bmB := seedBookmarkRow(t, database, "b.dev", "https://b.dev")

	srcDir := t.TempDir()
	fA := filepath.Join(srcDir, "a.txt")
	fB := filepath.Join(srcDir, "b.txt")
	_ = os.WriteFile(fA, []byte("aaaa"), 0o644)
	_ = os.WriteFile(fB, []byte("bbbbbb"), 0o644)

	attsA, err := svc.AddFiles(ctx, bmA, []string{fA})
	if err != nil {
		t.Fatalf("AddFiles bmA: %v", err)
	}
	attsB, err := svc.AddFiles(ctx, bmB, []string{fB})
	if err != nil {
		t.Fatalf("AddFiles bmB: %v", err)
	}

	counts, err := svc.CountByBookmarks(ctx, []int64{bmA, bmB, 9999})
	if err != nil || counts[bmA] != 1 || counts[bmB] != 1 || counts[9999] != 0 {
		t.Fatalf("CountByBookmarks = (%+v, %v)", counts, err)
	}

	// DeleteByBookmarkTx removes DB rows and deletes disk file after commit.
	pathA, err := svc.ResolveFilePath(ctx, attsA[0].ID)
	if err != nil {
		t.Fatalf("ResolveFilePath A: %v", err)
	}
	var onCommit func()
	err = database.WithTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		onCommit, txErr = svc.DeleteByBookmarkTx(ctx, tx, bmA)
		if txErr != nil {
			return txErr
		}
		_, txErr = tx.ExecContext(ctx, `DELETE FROM bookmarks WHERE id = ?;`, bmA)
		return txErr
	})
	if err != nil {
		t.Fatalf("tx delete bmA: %v", err)
	}
	if _, err := os.Stat(pathA); err != nil {
		t.Fatalf("file A deleted before onCommit: %v", err)
	}
	if onCommit != nil {
		onCommit()
	}
	if _, err := os.Stat(pathA); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file A should be deleted after onCommit, err=%v", err)
	}

	// Seed two stray files on disk (simulating a crash after DB commit or leftover temp file).
	orphan1 := filepath.Join(filesDir, "2026", "12", "stray1.txt")
	orphan2 := filepath.Join(filesDir, "2026", "12", "att-stale.tmp")
	if err := os.MkdirAll(filepath.Dir(orphan1), 0o755); err != nil {
		t.Fatalf("mkdir orphan dir: %v", err)
	}
	_ = os.WriteFile(orphan1, []byte("123456"), 0o644)
	_ = os.WriteFile(orphan2, []byte("1234"), 0o644)

	scanRes, err := svc.ScanOrphanFiles(ctx)
	if err != nil {
		t.Fatalf("ScanOrphanFiles: %v", err)
	}
	if len(scanRes.Files) != 2 || scanRes.TotalBytes != 10 {
		t.Fatalf("ScanOrphanFiles = %+v, want 2 files / 10 bytes", scanRes)
	}

	// CleanOrphanFiles only removes confirmed unreferenced paths and protects active files.
	confirmPaths := []string{
		attsB[0].RelPath, // active: must be ignored
		scanRes.Files[0].RelPath,
		scanRes.Files[1].RelPath,
		scanRes.Files[0].RelPath, // duplicate: ignored
		"../outside.txt",         // invalid: ignored
	}
	cleaned, err := svc.CleanOrphanFiles(ctx, confirmPaths)
	if err != nil {
		t.Fatalf("CleanOrphanFiles: %v", err)
	}
	if cleaned.RemovedFiles != 2 || cleaned.FreedBytes != 10 {
		t.Fatalf("CleanOrphanFiles = %+v, want 2 files / 10 bytes", cleaned)
	}

	// Active attachment B must remain intact on disk.
	if _, err := svc.ResolveFilePath(ctx, attsB[0].ID); err != nil {
		t.Fatalf("active attachment B was harmed by CleanOrphanFiles: %v", err)
	}

	// Subsequent scan returns non-nil empty list.
	afterScan, err := svc.ScanOrphanFiles(ctx)
	if err != nil || afterScan.Files == nil || len(afterScan.Files) != 0 || afterScan.TotalBytes != 0 {
		t.Fatalf("ScanOrphanFiles after clean = (%+v, %v), want empty", afterScan, err)
	}
	if _, err := os.Stat(dataDir); err != nil {
		t.Fatalf("dataDir must still exist: %v", err)
	}
}

func TestServiceAddFiles_ZeroByteFileAndPathGuards(t *testing.T) {
	ctx := context.Background()
	svc, database, dataDir, filesDir := newTestAttachmentEnv(t)
	bookmarkID := seedBookmarkRow(t, database, "empty.dev", "https://empty.dev")

	emptySrc := filepath.Join(t.TempDir(), "empty.dat")
	if err := os.WriteFile(emptySrc, nil, 0o644); err != nil {
		t.Fatalf("write empty file: %v", err)
	}

	added, err := svc.AddFiles(ctx, bookmarkID, []string{emptySrc})
	if err != nil || len(added) != 1 || added[0].FileSize != 0 {
		t.Fatalf("AddFiles(0-byte) = (%+v, %v), want 1 zero-byte item", added, err)
	}
	resolved, err := svc.ResolveFilePath(ctx, added[0].ID)
	if err != nil {
		t.Fatalf("ResolveFilePath(0-byte): %v", err)
	}
	info, err := os.Stat(resolved)
	if err != nil || info.Size() != 0 {
		t.Fatalf("stat 0-byte managed file = (%v, %v)", info, err)
	}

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

	if err := gate.acquireImport(ctx); err != nil {
		t.Fatalf("first acquireImport: %v", err)
	}
	if err := gate.acquireImport(ctx); err != nil {
		t.Fatalf("second acquireImport: %v", err)
	}

	cancelCtx, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	if err := gate.acquireMaintenance(cancelCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("acquireMaintenance with timeout = %v, want DeadlineExceeded", err)
	}

	if err := gate.acquireImport(ctx); err != nil {
		t.Fatalf("acquireImport after canceled maintenance: %v", err)
	}
	gate.releaseImport()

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

func TestServiceAddFilesAndCleanOrphanFiles_ConcurrentNoDataLoss(t *testing.T) {
	ctx := context.Background()
	svc, database, _, filesDir := newTestAttachmentEnv(t)
	bookmarkID := seedBookmarkRow(t, database, "race.dev", "https://race.dev")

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

	orphanRel := "files/2026/12/deadbeef_orphan.txt"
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

	for i := range importRounds {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			atts, err := svc.AddFiles(ctx, bookmarkID, []string{srcFiles[idx]})
			if err != nil {
				recordErr(fmt.Errorf("AddFiles %d: %w", idx, err))
				return
			}
			mu.Lock()
			created = append(created, atts...)
			mu.Unlock()
		}(i)
	}

	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			scan, err := svc.ScanOrphanFiles(ctx)
			if err != nil {
				recordErr(fmt.Errorf("ScanOrphanFiles: %w", err))
				return
			}
			rels := make([]string, len(scan.Files))
			for i, f := range scan.Files {
				rels[i] = f.RelPath
			}
			if _, err := svc.CleanOrphanFiles(ctx, rels); err != nil {
				recordErr(fmt.Errorf("CleanOrphanFiles: %w", err))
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

	for _, att := range created {
		resolved, err := svc.ResolveFilePath(ctx, att.ID)
		if err != nil {
			t.Fatalf("attachment id=%d (%s) lost after concurrent cleanup: %v", att.ID, att.RelPath, err)
		}
		info, err := os.Stat(resolved)
		if err != nil || info.Size() != 8192 {
			t.Fatalf("attachment id=%d file corrupted: info=%v err=%v", att.ID, info, err)
		}
	}

	// Ensure seeded orphan is gone (clean it if concurrent scans raced ahead of deletion).
	_, _ = svc.CleanOrphanFiles(ctx, []string{orphanRel})
	if _, err := os.Stat(orphanPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected seeded orphan to be removed, stat err=%v", err)
	}
	report, err := svc.ScanOrphanFiles(ctx)
	if err != nil || len(report.Files) != 0 {
		t.Fatalf("final ScanOrphanFiles = (%+v, %v), want completely clean", report, err)
	}
}
