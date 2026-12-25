package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"quickstash/internal/attachment"
)

var (
	errAttachmentServiceUnavailable = errors.New("attachment service is not initialized")
	errAttachmentDialogUnavailable  = errors.New("attachment file picker is not initialized")
	errAttachmentShellUnavailable   = errors.New("attachment shell opener is not initialized")
)

// AttachmentOptions configures runtime dependencies injected into AttachmentService.
// Zero values are permitted so `mygo generate` can inspect method signatures safely.
type AttachmentOptions struct {
	Service      *attachment.Service
	PickFiles    func() ([]string, error)
	OpenPath     func(string) error
	ShowInFolder func(string)
}

// AttachmentService exposes managed pure-file attachment CRUD, OS file opening/picking,
// and orphan cleanup to the frontend via MyGo RPC bindings. It is a thin adapter with
// no business logic.
type AttachmentService struct {
	svc          *attachment.Service
	pickFiles    func() ([]string, error)
	openPath     func(string) error
	showInFolder func(string)
}

// NewAttachmentService creates a MyGo-bindable AttachmentService from injected dependencies.
func NewAttachmentService(opts AttachmentOptions) *AttachmentService {
	return &AttachmentService{
		svc:          opts.Service,
		pickFiles:    opts.PickFiles,
		openPath:     opts.OpenPath,
		showInFolder: opts.ShowInFolder,
	}
}

// ListByBookmark returns all attachments mounted under bookmarkID ordered by sortOrder, id.
func (a *AttachmentService) ListByBookmark(ctx context.Context, bookmarkID int64) ([]attachment.Attachment, error) {
	if a == nil || a.svc == nil {
		return nil, errAttachmentServiceUnavailable
	}
	items, err := a.svc.ListByBookmark(ctx, bookmarkID)
	if err != nil {
		logUnexpectedAttachmentErr("list by bookmark", err, "bookmark_id", bookmarkID)
		return nil, err
	}
	return items, nil
}

// AddFiles copies localPaths into QuickStashData/files/YYYY/MM/ and attaches them to bookmarkID.
func (a *AttachmentService) AddFiles(ctx context.Context, bookmarkID int64, localPaths []string) ([]attachment.Attachment, error) {
	if a == nil || a.svc == nil {
		return nil, errAttachmentServiceUnavailable
	}
	items, err := a.svc.AddFiles(ctx, bookmarkID, localPaths)
	if err != nil {
		logUnexpectedAttachmentErr("add files", err, "bookmark_id", bookmarkID, "count", len(localPaths))
		return nil, err
	}
	return items, nil
}

// PickAndAdd opens the native OS multi-file picker and mounts any chosen files under bookmarkID.
// Canceling the dialog returns an empty slice with a nil error.
func (a *AttachmentService) PickAndAdd(ctx context.Context, bookmarkID int64) ([]attachment.Attachment, error) {
	if a == nil || a.svc == nil {
		return nil, errAttachmentServiceUnavailable
	}
	if a.pickFiles == nil {
		return nil, errAttachmentDialogUnavailable
	}
	if bookmarkID <= 0 {
		return nil, fmt.Errorf("%w: %d", attachment.ErrInvalidID, bookmarkID)
	}

	paths, err := a.pickFiles()
	if err != nil {
		slog.Error("attachment file picker failed", "bookmark_id", bookmarkID, "err", err)
		return nil, fmt.Errorf("open attachment picker: %w", err)
	}
	if len(paths) == 0 {
		return []attachment.Attachment{}, nil
	}
	return a.AddFiles(ctx, bookmarkID, paths)
}

// UpdateNote edits an attachment's user note.
func (a *AttachmentService) UpdateNote(ctx context.Context, id int64, note string) (attachment.Attachment, error) {
	if a == nil || a.svc == nil {
		return attachment.Attachment{}, errAttachmentServiceUnavailable
	}
	updated, err := a.svc.UpdateNote(ctx, id, note)
	if err != nil {
		logUnexpectedAttachmentErr("update note", err, "id", id)
		return attachment.Attachment{}, err
	}
	return updated, nil
}

// Delete removes an attachment record and optionally deletes its managed file on disk.
func (a *AttachmentService) Delete(ctx context.Context, id int64, deleteFile bool) error {
	if a == nil || a.svc == nil {
		return errAttachmentServiceUnavailable
	}
	if err := a.svc.Delete(ctx, id, deleteFile); err != nil {
		logUnexpectedAttachmentErr("delete attachment", err, "id", id, "delete_file", deleteFile)
		return err
	}
	return nil
}

// Open resolves attachment id within QuickStashData/files/ and opens it with the OS default app.
func (a *AttachmentService) Open(ctx context.Context, id int64) error {
	if a == nil || a.svc == nil {
		return errAttachmentServiceUnavailable
	}
	if a.openPath == nil {
		return errAttachmentShellUnavailable
	}
	absPath, err := a.svc.ResolveFilePath(ctx, id)
	if err != nil {
		logUnexpectedAttachmentErr("resolve attachment for open", err, "id", id)
		return err
	}
	if err := a.openPath(absPath); err != nil {
		slog.Error("attachment open path failed", "id", id, "err", err)
		return fmt.Errorf("open attachment: %w", err)
	}
	return nil
}

// RevealInFolder resolves attachment id within QuickStashData/files/ and highlights it in the OS file manager.
func (a *AttachmentService) RevealInFolder(ctx context.Context, id int64) error {
	if a == nil || a.svc == nil {
		return errAttachmentServiceUnavailable
	}
	if a.showInFolder == nil {
		return errAttachmentShellUnavailable
	}
	absPath, err := a.svc.ResolveFilePath(ctx, id)
	if err != nil {
		logUnexpectedAttachmentErr("resolve attachment for reveal", err, "id", id)
		return err
	}
	a.showInFolder(absPath)
	return nil
}

// ScanOrphans audits orphaned attachment database records and unreferenced files under files/.
func (a *AttachmentService) ScanOrphans(ctx context.Context) (attachment.OrphanReport, error) {
	if a == nil || a.svc == nil {
		return attachment.OrphanReport{}, errAttachmentServiceUnavailable
	}
	report, err := a.svc.ScanOrphans(ctx)
	if err != nil {
		slog.Error("attachment scan orphans failed", "err", err)
		return attachment.OrphanReport{}, err
	}
	return report, nil
}

// CleanOrphans deletes orphaned attachment records and unreferenced files under files/.
func (a *AttachmentService) CleanOrphans(ctx context.Context) (attachment.CleanOrphansResult, error) {
	if a == nil || a.svc == nil {
		return attachment.CleanOrphansResult{}, errAttachmentServiceUnavailable
	}
	res, err := a.svc.CleanOrphans(ctx)
	if err != nil {
		slog.Error("attachment clean orphans failed", "err", err)
		return attachment.CleanOrphansResult{}, err
	}
	return res, nil
}

func logUnexpectedAttachmentErr(op string, err error, attrs ...any) {
	if errors.Is(err, attachment.ErrNotFound) ||
		errors.Is(err, attachment.ErrInvalidID) ||
		errors.Is(err, attachment.ErrBookmarkNotFound) ||
		errors.Is(err, attachment.ErrInvalidFile) ||
		errors.Is(err, attachment.ErrPathOutsideRoot) {
		return
	}
	args := append([]any{"op", op, "err", err}, attrs...)
	slog.Error("attachment api failure", args...)
}
