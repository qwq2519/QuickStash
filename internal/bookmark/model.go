package bookmark

import (
	"context"
	"database/sql"
	"errors"

	"quickstash/internal/tag"
)

var (
	// ErrNotFound indicates the requested bookmark ID does not exist.
	ErrNotFound = errors.New("bookmark not found")

	// ErrSiteAlreadyExists indicates a site root with the same normalized domain already exists.
	ErrSiteAlreadyExists = errors.New("site already exists")

	// ErrHasChildren indicates a site root cannot be deleted while it still owns child pages.
	ErrHasChildren = errors.New("bookmark still has child pages")

	// ErrInvalidParent indicates a target parent is missing, is not a site root, or forms an invalid hierarchy.
	ErrInvalidParent = errors.New("invalid parent bookmark")

	// ErrInvalidID indicates a bookmark ID is zero or negative.
	ErrInvalidID = errors.New("id must be positive")

	// ErrInvalidURL indicates a URL is empty, malformed, or uses a disallowed scheme.
	ErrInvalidURL = errors.New("invalid url")

	// ErrInvalidStatus indicates a bookmark status is not one of inbox, active, or archived.
	ErrInvalidStatus = errors.New("invalid bookmark status")

	// ErrInvalidSort indicates an unsupported sort order was requested.
	ErrInvalidSort = errors.New("invalid sort order")
)

// Status represents the triage lifecycle state of a bookmark.
type Status string

const (
	StatusInbox    Status = "inbox"
	StatusActive   Status = "active"
	StatusArchived Status = "archived"
)

// Valid reports whether s is a supported status matching the SQLite CHECK constraint.
func (s Status) Valid() bool {
	return s == StatusInbox || s == StatusActive || s == StatusArchived
}

// SortOrder controls whitelisted ORDER BY clauses for bookmark listing and search queries.
type SortOrder string

const (
	SortUpdatedDesc SortOrder = "updated_desc"
	SortCreatedDesc SortOrder = "created_desc"
	SortTitleAsc    SortOrder = "title_asc"
	SortDomainAsc   SortOrder = "domain_asc"

	// DefaultSortOrder surfaces recently captured or edited bookmarks first.
	DefaultSortOrder = SortUpdatedDesc
)

// Valid reports whether s is a supported sort order.
func (s SortOrder) Valid() bool {
	switch s {
	case SortUpdatedDesc, SortCreatedDesc, SortTitleAsc, SortDomainAsc:
		return true
	default:
		return false
	}
}

// --- Core Entity & Composed Views ---

// Bookmark represents a row in the unified bookmarks table.
// ParentID == 0 denotes a domain-level site root; ParentID > 0 points to the owning site root.
type Bookmark struct {
	ID          int64  `json:"id"`
	ParentID    int64  `json:"parentId"`
	Domain      string `json:"domain"`
	URL         string `json:"url"`
	Title       string `json:"title"`
	Description string `json:"description"`
	FaviconKey  string `json:"faviconKey"`
	Status      Status `json:"status"`
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
}

// IsSite reports whether b is a domain-level site root (parent_id IS NULL in SQLite).
func (b Bookmark) IsSite() bool {
	return b.ParentID == 0
}

// Ref returns a compact BookmarkRef suitable for embedding parent-site context inside child views.
func (b Bookmark) Ref() BookmarkRef {
	return BookmarkRef{
		ID:         b.ID,
		Domain:     b.Domain,
		URL:        b.URL,
		Title:      b.Title,
		FaviconKey: b.FaviconKey,
	}
}

// BookmarkRef is a lightweight summary of a parent site embedded in child bookmark details.
type BookmarkRef struct {
	ID         int64  `json:"id"`
	Domain     string `json:"domain"`
	URL        string `json:"url"`
	Title      string `json:"title"`
	FaviconKey string `json:"faviconKey"`
}

// BookmarkSummary pairs a bookmark with its child count and direct tags for card and list views.
type BookmarkSummary struct {
	Bookmark
	ChildCount int       `json:"childCount"`
	OwnTags    []tag.Tag `json:"ownTags"`
}

// BookmarkDetail extends BookmarkSummary with parent-site context, separately returned
// inherited tags (without cross-deduplication), and direct attachment count.
type BookmarkDetail struct {
	BookmarkSummary
	Parent          *BookmarkRef `json:"parent,omitempty"`
	InheritedTags   []tag.Tag    `json:"inheritedTags"`
	AttachmentCount int          `json:"attachmentCount"`
}

// StatusCounts summarizes bookmark counts per lifecycle status for top-bar filter badges.
type StatusCounts struct {
	Inbox    int `json:"inbox"`
	Active   int `json:"active"`
	Archived int `json:"archived"`
	Total    int `json:"total"`
}

// FetchedMeta holds best-effort web metadata extracted from a URL.
// FetchError is populated on non-fatal network/parse degradation so saving is never blocked.
type FetchedMeta struct {
	NormalizedURL string `json:"normalizedUrl"`
	Domain        string `json:"domain"`
	SiteURL       string `json:"siteUrl"`
	Title         string `json:"title"`
	Description   string `json:"description"`
	FaviconKey    string `json:"faviconKey"`
	FetchError    string `json:"fetchError,omitempty"`
}

// --- Cross-Domain Contracts ---

// TagStore defines the subset of tag.Service required by the bookmark domain.
// *tag.Service satisfies this interface implicitly without circular dependencies.
type TagStore interface {
	SetEntityTagsTx(ctx context.Context, tx *sql.Tx, entityType tag.EntityType, entityID int64, rawNames []string) ([]tag.Tag, func(), error)
	DeleteEntityTagsTx(ctx context.Context, tx *sql.Tx, entityType tag.EntityType, entityID int64) (func(), error)
	RegisterBookmark(id, parentID int64)
	UnregisterBookmark(id int64)
	GetEntityTags(entityType tag.EntityType, entityID int64) (tag.EntityTags, error)
	GetBookmarkTagsBatch(ids []int64) map[int64]tag.EntityTags
	MatchBookmarks(filter tag.Filter) tag.MatchResult
}

var _ TagStore = (*tag.Service)(nil)

// AttachmentHook is an optional seam implemented by internal/attachment once wired.
// A nil AttachmentHook is valid and treated as zero attachments with no cleanup work.
type AttachmentHook interface {
	DeleteByBookmarkTx(ctx context.Context, tx *sql.Tx, bookmarkID int64, deleteFiles bool) (onCommit func(), err error)
	CountByBookmarks(ctx context.Context, bookmarkIDs []int64) (map[int64]int, error)
}

// MetaFetcher extracts best-effort metadata and favicon for a normalized URL.
// MVP 1 uses a built-in lightweight Go HTTP fetcher; future milestones can swap in
// a routing fetcher that dispatches per-site external scripts (e.g. Python extractors).
type MetaFetcher interface {
	Fetch(ctx context.Context, parsed ParsedURL) (FetchedMeta, error)
}
