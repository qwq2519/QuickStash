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

	// ErrNotSite indicates a site-only operation (such as favicon refresh) was invoked on a child page.
	ErrNotSite = errors.New("bookmark is not a site root")

	// ErrInvalidID indicates a bookmark ID is zero or negative.
	ErrInvalidID = errors.New("id must be positive")

	// ErrInvalidURL indicates a URL is empty, malformed, or uses a disallowed scheme.
	ErrInvalidURL = errors.New("invalid url")

	// ErrInvalidSort indicates an unsupported sort order was requested.
	ErrInvalidSort = errors.New("invalid sort order")
)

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

// PageMeta holds best-effort title and description extracted from a page's HTML <head>.
// FetchError is populated on non-fatal network/parse degradation so saving is never blocked.
type PageMeta struct {
	NormalizedURL string `json:"normalizedUrl"`
	Domain        string `json:"domain"`
	SiteURL       string `json:"siteUrl"`
	Title         string `json:"title"`
	Description   string `json:"description"`
	FetchError    string `json:"fetchError,omitempty"`
}

// FaviconResult holds the saved favicon filename (under QuickStashData/icons/) from an
// independent icon fetch. FetchError is populated on non-fatal failure.
type FaviconResult struct {
	NormalizedURL string `json:"normalizedUrl"`
	Domain        string `json:"domain"`
	FaviconKey    string `json:"faviconKey"`
	FetchError    string `json:"fetchError,omitempty"`
}

// FaviconUpdatedEvent is broadcast after a site favicon fetch completes or fails.
// On failure, FaviconKey preserves the previously stored key and Error describes the reason.
type FaviconUpdatedEvent struct {
	SiteID     int64  `json:"siteId"`
	FaviconKey string `json:"faviconKey"`
	Error      string `json:"error,omitempty"`
}

// --- Operation Inputs & Specific Results ---

// URLInspectResult previews how a raw URL normalizes, whether it represents a bare
// site root, which site root it maps to, and whether matching bookmarks already exist.
type URLInspectResult struct {
	NormalizedURL     string     `json:"normalizedUrl"`
	Domain            string     `json:"domain"`
	SiteURL           string     `json:"siteUrl"`
	IsRootURL         bool       `json:"isRootUrl"`
	HasDuplicate      bool       `json:"hasDuplicate"`
	ExistingSite      *Bookmark  `json:"existingSite,omitempty"`
	ExistingBookmarks []Bookmark `json:"existingBookmarks"`
}

// CreateBookmarkInput specifies fields for creating a bookmark (site root or child page).
// When ParentID > 0, the bookmark is attached directly under that existing site root.
// When ParentID == 0, the backend decides automatically from the normalized URL:
// a bare root URL (no path/query/fragment) creates a site root, whereas a specific page URL
// auto-attributes to (or auto-creates) its domain's site root and creates a child page.
// Site favicons are fetched automatically by the backend when a new site root is created.
type CreateBookmarkInput struct {
	ParentID    int64    `json:"parentId"`
	URL         string   `json:"url"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
}

// UpdateBookmarkInput updates a bookmark's metadata, optional parent site attribution,
// and optional direct tags. Site favicons are managed separately via RefreshSiteFavicon.
// Leave ParentID 0 to keep the existing parent; set UpdateTags to true to replace direct tags.
type UpdateBookmarkInput struct {
	ID          int64    `json:"id"`
	ParentID    int64    `json:"parentId"`
	URL         string   `json:"url"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	UpdateTags  bool     `json:"updateTags"`
	Tags        []string `json:"tags"`
}

// DeleteOptions controls optional cleanup behavior when deleting a bookmark.
type DeleteOptions struct {
	DeleteAttachments bool `json:"deleteAttachments"`
}

// ListSitesInput orders site roots (parent_id IS NULL).
type ListSitesInput struct {
	SortBy SortOrder `json:"sortBy"`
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

// MetaFetcher extracts best-effort web page metadata and favicons independently.
// MVP 1 uses a built-in lightweight Go HTTP fetcher; future milestones can swap in
// a routing fetcher that dispatches per-site external scripts (e.g. Python extractors).
type MetaFetcher interface {
	FetchPageMeta(ctx context.Context, parsed ParsedURL) (PageMeta, error)
	FetchFavicon(ctx context.Context, parsed ParsedURL) (FaviconResult, error)
}
