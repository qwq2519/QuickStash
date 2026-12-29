package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"quickstash/internal/attachment"
	"quickstash/internal/bookmark"
	"quickstash/internal/db"
)

func TestAttachmentService_NilSafety(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		svc  *AttachmentService
	}{
		{name: "empty options", svc: NewAttachmentService(AttachmentOptions{})},
		{name: "nil receiver", svc: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := []struct {
				method string
				err    error
			}{
				{"ListByBookmark", func() error { _, err := tc.svc.ListByBookmark(ctx, 1); return err }()},
				{"AddFiles", func() error { _, err := tc.svc.AddFiles(ctx, 1, nil); return err }()},
				{"PickAndAdd", func() error { _, err := tc.svc.PickAndAdd(ctx, 1); return err }()},
				{"UpdateDescription", func() error { _, err := tc.svc.UpdateDescription(ctx, 1, "x"); return err }()},
				{"Delete", tc.svc.Delete(ctx, 1)},
				{"Open", tc.svc.Open(ctx, 1)},
				{"RevealInFolder", tc.svc.RevealInFolder(ctx, 1)},
				{"ScanOrphanFiles", func() error { _, err := tc.svc.ScanOrphanFiles(ctx); return err }()},
				{"CleanOrphanFiles", func() error { _, err := tc.svc.CleanOrphanFiles(ctx, nil); return err }()},
			}
			for _, call := range calls {
				if !errors.Is(call.err, errAttachmentServiceUnavailable) {
					t.Fatalf("%s err = %v, want %v", call.method, call.err, errAttachmentServiceUnavailable)
				}
			}
		})
	}
}

func TestAttachmentService_EndToEndWithBookmarkHookAndOrphanScan(t *testing.T) {
	ctx := context.Background()
	database, err := db.OpenInMemory()
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	defer database.Close()

	dataDir := filepath.Join(t.TempDir(), "QuickStashData")
	filesDir := filepath.Join(dataDir, "files")
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		t.Fatalf("mkdir filesDir: %v", err)
	}

	attSvc, err := attachment.NewService(database, attachment.Options{
		DataDir:  dataDir,
		FilesDir: filesDir,
	})
	if err != nil {
		t.Fatalf("attachment.NewService: %v", err)
	}
	bmSvc, err := bookmark.NewService(database, bookmark.ServiceOptions{
		Attachments: attSvc,
	})
	if err != nil {
		t.Fatalf("bookmark.NewService: %v", err)
	}

	srcFile := filepath.Join(t.TempDir(), "manual.pdf")
	if err := os.WriteFile(srcFile, []byte("%PDF-1.7 test"), 0o644); err != nil {
		t.Fatalf("write srcFile: %v", err)
	}

	var (
		pickedNext []string
		opened     []string
		revealed   []string
	)
	attAPI := NewAttachmentService(AttachmentOptions{
		Service:      attSvc,
		PickFiles:    func() ([]string, error) { return pickedNext, nil },
		OpenPath:     func(p string) error { opened = append(opened, p); return nil },
		ShowInFolder: func(p string) { revealed = append(revealed, p) },
	})
	bmAPI := NewBookmarkService(bmSvc)

	bm, err := bmAPI.Create(ctx, bookmark.CreateInput{
		URL:   "https://docs.example.com/manual",
		Title: "Docs",
	})
	if err != nil {
		t.Fatalf("Create bookmark: %v", err)
	}

	// Empty list and canceled picker marshal as non-nil JSON arrays.
	initial, err := attAPI.ListByBookmark(ctx, bm.ID)
	if err != nil || mustMarshal(t, initial) != "[]" {
		t.Fatalf("initial ListByBookmark = (%+v, %v)", initial, err)
	}
	canceled, err := attAPI.PickAndAdd(ctx, bm.ID)
	if err != nil || mustMarshal(t, canceled) != "[]" {
		t.Fatalf("canceled PickAndAdd = (%+v, %v)", canceled, err)
	}

	pickedNext = []string{srcFile}
	added, err := attAPI.PickAndAdd(ctx, bm.ID)
	if err != nil || len(added) != 1 {
		t.Fatalf("PickAndAdd = (%+v, %v)", added, err)
	}

	updated, err := attAPI.UpdateDescription(ctx, added[0].ID, "PDF spec")
	if err != nil || updated.Description != "PDF spec" {
		t.Fatalf("UpdateDescription = (%+v, %v)", updated, err)
	}

	detail, err := bmAPI.Get(ctx, bm.ID)
	if err != nil || detail.AttachmentCount != 1 {
		t.Fatalf("BookmarkItem.AttachmentCount = (%d, %v), want 1", detail.AttachmentCount, err)
	}

	if err := attAPI.Open(ctx, added[0].ID); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := attAPI.RevealInFolder(ctx, added[0].ID); err != nil {
		t.Fatalf("RevealInFolder: %v", err)
	}
	if len(opened) != 1 || len(revealed) != 1 || opened[0] != revealed[0] {
		t.Fatalf("shell hooks mismatch: opened=%v revealed=%v", opened, revealed)
	}

	// Deleting bookmark synchronously removes both attachment DB rows and managed disk copy.
	if err := bmAPI.Delete(ctx, bm.ID); err != nil {
		t.Fatalf("Delete bookmark: %v", err)
	}
	if _, err := os.Stat(opened[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected managed attachment deleted with bookmark, stat err=%v", err)
	}

	// Seed a stray disk file and verify ScanOrphanFiles + confirmed CleanOrphanFiles.
	strayPath := filepath.Join(filesDir, "2026", "12", "stray.bin")
	if err := os.MkdirAll(filepath.Dir(strayPath), 0o755); err != nil {
		t.Fatalf("mkdir stray dir: %v", err)
	}
	if err := os.WriteFile(strayPath, []byte("orphan"), 0o644); err != nil {
		t.Fatalf("write stray file: %v", err)
	}

	report, err := attAPI.ScanOrphanFiles(ctx)
	if err != nil || len(report.Files) != 1 {
		t.Fatalf("ScanOrphanFiles = (%+v, %v), want 1 orphan file", report, err)
	}
	cleaned, err := attAPI.CleanOrphanFiles(ctx, []string{report.Files[0].RelPath})
	if err != nil || cleaned.RemovedFiles != 1 {
		t.Fatalf("CleanOrphanFiles = (%+v, %v), want 1 removed file", cleaned, err)
	}
	afterReport, err := attAPI.ScanOrphanFiles(ctx)
	if err != nil || mustMarshal(t, afterReport.Files) != "[]" {
		t.Fatalf("ScanOrphanFiles after clean = (%+v, %v)", afterReport, err)
	}
}
