package attachment

import "errors"

var (
	// ErrNotFound indicates the requested attachment ID does not exist.
	ErrNotFound = errors.New("attachment not found")

	// ErrInvalidID indicates a bookmark or attachment ID is zero or negative.
	ErrInvalidID = errors.New("id must be positive")

	// ErrBookmarkNotFound indicates the target owner bookmark does not exist.
	ErrBookmarkNotFound = errors.New("parent bookmark not found")

	// ErrInvalidFile indicates a source path is empty, missing, or not a regular file.
	ErrInvalidFile = errors.New("invalid attachment source file")

	// ErrPathOutsideRoot indicates an attachment path resolves outside QuickStashData/files/.
	ErrPathOutsideRoot = errors.New("attachment path outside managed files directory")
)

// Options configures managed file directories for the attachment Service.
type Options struct {
	// DataDir is QuickStashData/. Attachment RelPath values are stored relative to it.
	DataDir string
	// FilesDir is QuickStashData/files/. Defaults to <DataDir>/files when empty.
	FilesDir string
	// TODO(config): add an optional user-configurable MaxFileBytes limit once settings support it.
}

// Attachment represents a managed pure-file attachment mounted under a bookmark.
// RelPath is always slash-separated and relative to QuickStashData/ (e.g. "files/2026/12/abc_doc.pdf").
type Attachment struct {
	ID           int64  `json:"id"`
	BookmarkID   int64  `json:"bookmarkId"`
	RelPath      string `json:"relPath"`
	OriginalName string `json:"originalName"`
	FileSize     int64  `json:"fileSize"`
	Description  string `json:"description"`
	SortOrder    int    `json:"sortOrder"`
}

// OrphanFile describes a file under QuickStashData/files/ that is no longer referenced
// by any attachment record in SQLite.
type OrphanFile struct {
	RelPath  string `json:"relPath"`
	FileSize int64  `json:"fileSize"`
	ModTime  int64  `json:"modTime"`
}

// OrphanScanResult previews unreferenced managed files on disk before user-confirmed cleanup.
type OrphanScanResult struct {
	Files      []OrphanFile `json:"files"`
	TotalBytes int64        `json:"totalBytes"`
}

// CleanOrphansResult summarizes how many unreferenced disk files were removed.
type CleanOrphansResult struct {
	RemovedFiles int   `json:"removedFiles"`
	FreedBytes   int64 `json:"freedBytes"`
}
