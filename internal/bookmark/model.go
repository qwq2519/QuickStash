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

	// ErrInvalidID indicates a bookmark ID is zero or negative.
	ErrInvalidID = errors.New("id must be positive")

	// ErrInvalidURL indicates a URL is empty, malformed, or uses a disallowed scheme.
	ErrInvalidURL = errors.New("invalid url")

	// ErrInvalidDomain indicates a domain string is empty or malformed.
	ErrInvalidDomain = errors.New("invalid domain")

	// ErrInvalidSort indicates an unsupported sort order was requested.
	ErrInvalidSort = errors.New("invalid sort order")
)

// SortOrder controls whitelisted ORDER BY clauses for bookmark listing.
type SortOrder string

const (
	SortCreatedDesc SortOrder = "created_desc"
	SortTitleAsc    SortOrder = "title_asc"
	SortDomainAsc   SortOrder = "domain_asc"

	// DefaultSortOrder surfaces recently captured bookmarks first.
	DefaultSortOrder = SortCreatedDesc
)

// Valid reports whether s is a supported sort order.
func (s SortOrder) Valid() bool {
	switch s {
	case SortCreatedDesc, SortTitleAsc, SortDomainAsc:
		return true
	default:
		return false
	}
}

// --- Core Entities & Views ---

// Bookmark represents a flat row in the bookmarks table.
type Bookmark struct {
	ID          int64  `json:"id"`
	URL         string `json:"url"`
	Domain      string `json:"domain"`
	Title       string `json:"title"`
	Description string `json:"description"`
	CreatedAt   int64  `json:"createdAt"`
}

// BookmarkItem hydrates a Bookmark with its shared domain icon key, direct tags,
// and managed attachment count for list and inspector views.
type BookmarkItem struct {
	Bookmark
	DomainIconKey   string    `json:"domainIconKey"`
	Tags            []tag.Tag `json:"tags"`
	AttachmentCount int       `json:"attachmentCount"`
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

// FaviconResult holds the saved icon filename (under QuickStashData/icons/) from an
// independent icon fetch. FetchError is populated on non-fatal failure.
type FaviconResult struct {
	NormalizedURL string `json:"normalizedUrl"`
	Domain        string `json:"domain"`
	FaviconKey    string `json:"faviconKey"`
	FetchError    string `json:"fetchError,omitempty"`
}

// DomainIconUpdatedEvent is broadcast after a domain icon fetch completes or fails.
// On failure, IconKey preserves the previously persisted key and Error describes the reason.
type DomainIconUpdatedEvent struct {
	Domain  string `json:"domain"`
	IconKey string `json:"iconKey"`
	Error   string `json:"error,omitempty"`
}

// --- Operation Inputs & Specific Results ---

// URLInspectResult previews how a raw URL normalizes and reports whether identical
// normalized URLs already exist in the bookmarks table.
type URLInspectResult struct {
	NormalizedURL     string     `json:"normalizedUrl"`
	Domain            string     `json:"domain"`
	HasDuplicate      bool       `json:"hasDuplicate"`
	ExistingBookmarks []Bookmark `json:"existingBookmarks"`
}

// CreateInput specifies fields for creating a flat bookmark.
// If the normalized domain has no cached entry in domain_icons, the backend automatically
// fetches and caches a favicon for that domain.
type CreateInput struct {
	URL         string   `json:"url"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
}

// UpdateInput carries the full bookmark state from the frontend.
// The backend compares against existing database values and skips redundant writes
// when fields or tag sets are unchanged.
type UpdateInput struct {
	ID          int64    `json:"id"`
	URL         string   `json:"url"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
}

// ListInput filters and orders the full bookmark set (without pagination so the
// frontend can group all matching bookmarks cleanly by domain).
type ListInput struct {
	Query     string     `json:"query"`
	TagFilter tag.Filter `json:"tagFilter"`
	Domain    string     `json:"domain"`
	SortBy    SortOrder  `json:"sortBy"`
}

// --- Cross-Domain Contracts ---

// AttachmentHook is an optional seam implemented by internal/attachment.
// A nil AttachmentHook is valid and treated as zero attachments with no cleanup work.
type AttachmentHook interface {
	DeleteByBookmarkTx(ctx context.Context, tx *sql.Tx, bookmarkID int64) (onCommit func(), err error)
	CountByBookmarks(ctx context.Context, bookmarkIDs []int64) (map[int64]int, error)
}

// MetaFetcher extracts best-effort web page metadata and favicons independently.
type MetaFetcher interface {
	FetchPageMeta(ctx context.Context, parsed ParsedURL) (PageMeta, error)
	FetchFavicon(ctx context.Context, parsed ParsedURL) (FaviconResult, error)
}
