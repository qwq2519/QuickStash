package attachment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"quickstash/internal/db"
)

// Service manages pure-file attachments mounted under bookmarks inside QuickStashData/files/.
// It implicitly satisfies bookmark.AttachmentHook without importing internal/bookmark.
type Service struct {
	db       *db.DB
	repo     *repo
	dataDir  string
	filesDir string
	gate     maintenanceGate
}

// NewService constructs an attachment Service backed by database and managed file directories.
func NewService(database *db.DB, opts Options) (*Service, error) {
	if database == nil {
		return nil, errors.New("attachment service requires a non-nil database")
	}
	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		return nil, errors.New("attachment service requires a non-empty DataDir")
	}
	filesDir := strings.TrimSpace(opts.FilesDir)
	if filesDir == "" {
		filesDir = filepath.Join(dataDir, "files")
	}
	return &Service{
		db:       database,
		repo:     newRepo(database),
		dataDir:  resolveExistingDir(dataDir),
		filesDir: resolveExistingDir(filesDir),
	}, nil
}

// --- CRUD & Managed File Operations ---

// ListByBookmark returns all attachments mounted under bookmarkID ordered by sort_order, id.
func (s *Service) ListByBookmark(ctx context.Context, bookmarkID int64) ([]Attachment, error) {
	if err := validatePositiveID(bookmarkID); err != nil {
		return nil, err
	}
	items, err := s.repo.listByBookmark(ctx, s.db.SQL(), bookmarkID)
	if err != nil {
		return nil, err
	}
	return nonNilAttachments(items), nil
}

// AddFiles copies localPaths into QuickStashData/files/YYYY/MM/ and records them under bookmarkID.
// Disk copies run outside SQLite transactions so the single write connection is never held during I/O;
// if any copy or DB write fails, newly copied files are rolled back from disk.
func (s *Service) AddFiles(ctx context.Context, bookmarkID int64, localPaths []string) ([]Attachment, error) {
	if err := validatePositiveID(bookmarkID); err != nil {
		return nil, err
	}
	exists, err := s.repo.bookmarkExists(ctx, s.db.SQL(), bookmarkID)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("%w: id=%d", ErrBookmarkNotFound, bookmarkID)
	}
	if len(localPaths) == 0 {
		return []Attachment{}, nil
	}

	// Hold a shared import slot across disk copy + DB commit so concurrent
	// ScanOrphans/CleanOrphans never treat in-flight files as disk orphans.
	if err := s.gate.acquireImport(ctx); err != nil {
		return nil, err
	}
	defer s.gate.releaseImport()

	nowTime := time.Now()
	copied := make([]copiedFile, 0, len(localPaths))
	rollbackDisk := func() {
		for _, f := range copied {
			removeManagedFile(s.dataDir, s.filesDir, f.relPath)
		}
	}

	for _, rawPath := range localPaths {
		if err := ctx.Err(); err != nil {
			rollbackDisk()
			return nil, err
		}
		cf, err := copyFileToManaged(ctx, rawPath, s.dataDir, s.filesDir, nowTime)
		if err != nil {
			rollbackDisk()
			return nil, err
		}
		copied = append(copied, cf)
	}

	created := make([]Attachment, 0, len(copied))
	createdAt := nowTime.Unix()
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		sortOrder, txErr := s.repo.nextSortOrder(ctx, tx, bookmarkID)
		if txErr != nil {
			return txErr
		}
		for i, cf := range copied {
			att, txErr := s.repo.create(ctx, tx, Attachment{
				BookmarkID:   bookmarkID,
				RelPath:      cf.relPath,
				OriginalName: cf.originalName,
				MimeType:     cf.mimeType,
				FileSize:     cf.fileSize,
				SortOrder:    sortOrder + i,
				CreatedAt:    createdAt,
			})
			if txErr != nil {
				return txErr
			}
			created = append(created, att)
		}
		return nil
	})
	if err != nil {
		rollbackDisk()
		return nil, err
	}
	return created, nil
}

// UpdateNote edits an attachment's user note.
func (s *Service) UpdateNote(ctx context.Context, id int64, note string) (Attachment, error) {
	if err := validatePositiveID(id); err != nil {
		return Attachment{}, err
	}
	return s.repo.updateNote(ctx, s.db.SQL(), id, strings.TrimSpace(note))
}

// Delete removes a single attachment record and optionally deletes its managed file on disk.
// Physical file deletion runs only after SQLite commits so a rollback never loses data.
func (s *Service) Delete(ctx context.Context, id int64, deleteFile bool) error {
	if err := validatePositiveID(id); err != nil {
		return err
	}

	var relPath string
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		att, txErr := s.repo.getByID(ctx, tx, id)
		if txErr != nil {
			return txErr
		}
		relPath = att.RelPath
		return s.repo.deleteByID(ctx, tx, id)
	})
	if err != nil {
		return err
	}

	if deleteFile && relPath != "" {
		removeManagedFile(s.dataDir, s.filesDir, relPath)
	}
	return nil
}

// ResolveFilePath looks up attachment id and returns its validated absolute path under files/.
// Used by API shell handlers (Open / RevealInFolder) so the frontend never passes raw OS paths.
func (s *Service) ResolveFilePath(ctx context.Context, id int64) (string, error) {
	if err := validatePositiveID(id); err != nil {
		return "", err
	}
	att, err := s.repo.getByID(ctx, s.db.SQL(), id)
	if err != nil {
		return "", err
	}
	absPath, err := resolveManagedPath(s.dataDir, s.filesDir, att.RelPath)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(absPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: managed file missing %q", ErrNotFound, att.RelPath)
		}
		return "", fmt.Errorf("stat managed attachment: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: %q is not a regular file", ErrInvalidFile, att.RelPath)
	}
	return absPath, nil
}

// --- Orphan Scan & Cleanup ---

// ScanOrphans performs a read-only audit of orphaned attachment DB rows and unreferenced
// files under QuickStashData/files/.
func (s *Service) ScanOrphans(ctx context.Context) (OrphanReport, error) {
	if err := s.gate.acquireMaintenance(ctx); err != nil {
		return OrphanReport{}, err
	}
	defer s.gate.releaseMaintenance()

	orphanedRecords, err := s.repo.countOrphanedRecords(ctx, s.db.SQL())
	if err != nil {
		return OrphanReport{}, err
	}
	activePaths, err := s.repo.listActiveRelPaths(ctx, s.db.SQL())
	if err != nil {
		return OrphanReport{}, err
	}
	orphanedFiles, totalBytes, err := scanDiskOrphans(ctx, s.dataDir, s.filesDir, activePaths)
	if err != nil {
		return OrphanReport{}, err
	}
	return OrphanReport{
		OrphanedRecords: orphanedRecords,
		OrphanedFiles:   orphanedFiles,
		TotalBytes:      totalBytes,
	}, nil
}

// CleanOrphans deletes orphaned attachment rows and unreferenced files under QuickStashData/files/.
// TODO(async-task): offload large orphan cleanup to internal/task with progress updates if needed.
func (s *Service) CleanOrphans(ctx context.Context) (CleanOrphansResult, error) {
	if err := s.gate.acquireMaintenance(ctx); err != nil {
		return CleanOrphansResult{}, err
	}
	defer s.gate.releaseMaintenance()

	var (
		removedRecords int
		activePaths    map[string]struct{}
	)
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		removedRecords, txErr = s.repo.deleteOrphanedRecords(ctx, tx)
		if txErr != nil {
			return txErr
		}
		activePaths, txErr = s.repo.listActiveRelPaths(ctx, tx)
		return txErr
	})
	if err != nil {
		return CleanOrphansResult{}, err
	}

	orphanedFiles, _, err := scanDiskOrphans(ctx, s.dataDir, s.filesDir, activePaths)
	if err != nil {
		return CleanOrphansResult{RemovedRecords: removedRecords}, err
	}

	var (
		removedFiles int
		freedBytes   int64
	)
	for _, f := range orphanedFiles {
		if err := ctx.Err(); err != nil {
			return CleanOrphansResult{
				RemovedRecords: removedRecords,
				RemovedFiles:   removedFiles,
				FreedBytes:     freedBytes,
			}, err
		}
		if ok, size := removeManagedFile(s.dataDir, s.filesDir, f.RelPath); ok {
			removedFiles++
			freedBytes += size
		}
	}

	return CleanOrphansResult{
		RemovedRecords: removedRecords,
		RemovedFiles:   removedFiles,
		FreedBytes:     freedBytes,
	}, nil
}

// --- bookmark.AttachmentHook Implementation ---

// CountByBookmarks returns attachment counts keyed by bookmark ID in flat chunked SQL queries.
func (s *Service) CountByBookmarks(ctx context.Context, bookmarkIDs []int64) (map[int64]int, error) {
	if len(bookmarkIDs) == 0 {
		return map[int64]int{}, nil
	}
	return s.repo.countByBookmarks(ctx, s.db.SQL(), bookmarkIDs)
}

// DeleteByBookmarkTx removes all attachment records owned by bookmarkID inside the caller's tx
// and returns an onCommit hook that deletes their managed disk files when deleteFiles is true.
// Caller must invoke onCommit only after tx commits.
func (s *Service) DeleteByBookmarkTx(ctx context.Context, tx *sql.Tx, bookmarkID int64, deleteFiles bool) (func(), error) {
	var relPaths []string
	if deleteFiles {
		var err error
		relPaths, err = s.repo.listRelPathsByBookmark(ctx, tx, bookmarkID)
		if err != nil {
			return nil, err
		}
	}
	if err := s.repo.deleteByBookmark(ctx, tx, bookmarkID); err != nil {
		return nil, err
	}
	if !deleteFiles || len(relPaths) == 0 {
		return nil, nil
	}
	return func() {
		for _, rel := range relPaths {
			removeManagedFile(s.dataDir, s.filesDir, rel)
		}
	}, nil
}

// --- Small Helpers ---

func validatePositiveID(id int64) error {
	if id <= 0 {
		return fmt.Errorf("%w: %d", ErrInvalidID, id)
	}
	return nil
}

func nonNilAttachments(items []Attachment) []Attachment {
	if items == nil {
		return []Attachment{}
	}
	return items
}
