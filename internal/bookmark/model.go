package bookmark

import (
	"context"
	"database/sql"
	"errors"

	"quickstash/internal/tag"
)

var (
	// ErrSiteNotFound indicates the requested site ID or domain does not exist.
	ErrSiteNotFound = errors.New("site not found")

	// ErrSiteAlreadyExists indicates a site with the same normalized domain already exists.
	ErrSiteAlreadyExists = errors.New("site already exists")

	// ErrSiteHasPages indicates a site cannot be deleted while it still owns pages.
	ErrSiteHasPages = errors.New("site still has pages")

	// ErrPageNotFound indicates the requested page ID does not exist.
	ErrPageNotFound = errors.New("page not found")

	// ErrInvalidID indicates an entity ID is zero or negative.
	ErrInvalidID = errors.New("id must be positive")

	// ErrInvalidURL indicates a URL is empty, malformed, or uses a disallowed scheme.
	ErrInvalidURL = errors.New("invalid url")

	// ErrInvalidStatus indicates a page status is not one of inbox, active, or archived.
	ErrInvalidStatus = errors.New("invalid page status")

	// ErrInvalidSort indicates an unsupported sort order was requested.
	ErrInvalidSort = errors.New("invalid sort order")
)

// PageStatus represents the triage lifecycle state of a bookmarked page.
type PageStatus string

const (
	StatusInbox    PageStatus = "inbox"
	StatusActive   PageStatus = "active"
	StatusArchived PageStatus = "archived"
)

// Valid reports whether s is a supported page status matching the SQLite CHECK constraint.
func (s PageStatus) Valid() bool {
	return s == StatusInbox || s == StatusActive || s == StatusArchived
}

// SortOrder controls whitelisted ORDER BY clauses for site, page, and search queries.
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

// --- Core Entities ---

// Site represents a domain-level bookmark container stored in the sites table.
type Site struct {
	ID          int64  `json:"id"`
	Domain      string `json:"domain"`
	URL         string `json:"url"`
	Title       string `json:"title"`
	Description string `json:"description"`
	FaviconKey  string `json:"faviconKey"`
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
}

// Ref returns a compact SiteRef suitable for embedding inside page responses.
func (s Site) Ref() SiteRef {
	return SiteRef{
		ID:         s.ID,
		Domain:     s.Domain,
		URL:        s.URL,
		Title:      s.Title,
		FaviconKey: s.FaviconKey,
	}
}

// Page represents a specific web page stored in the pages table under a parent site.
type Page struct {
	ID          int64      `json:"id"`
	SiteID      int64      `json:"siteId"`
	URL         string     `json:"url"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Status      PageStatus `json:"status"`
	CreatedAt   int64      `json:"createdAt"`
	UpdatedAt   int64      `json:"updatedAt"`
}

// --- Composed Views ---

// SiteRef is a compact parent-site reference embedded inside PageDetail responses
// so lists of pages do not repeat full site descriptions and timestamps.
type SiteRef struct {
	ID         int64  `json:"id"`
	Domain     string `json:"domain"`
	URL        string `json:"url"`
	Title      string `json:"title"`
	FaviconKey string `json:"faviconKey"`
}

// SiteSummary pairs a site record with its page count and direct tags for list and group views.
type SiteSummary struct {
	Site
	PageCount int       `json:"pageCount"`
	Tags      []tag.Tag `json:"tags"`
}

// SiteDetail extends SiteSummary with attachment count for detail inspection.
type SiteDetail struct {
	SiteSummary
	AttachmentCount int `json:"attachmentCount"`
}

// PageSummary pairs a page record with its direct tags for compact views under a known parent site.
type PageSummary struct {
	Page
	OwnTags []tag.Tag `json:"ownTags"`
}

// PageDetail extends PageSummary with parent-site context, inherited site tags
// (returned separately without cross-deduplication), and direct attachment count.
type PageDetail struct {
	PageSummary
	Site            SiteRef   `json:"site"`
	InheritedTags   []tag.Tag `json:"inheritedTags"`
	AttachmentCount int       `json:"attachmentCount"`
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
	RegisterSite(siteID int64)
	UnregisterSite(siteID int64)
	RegisterPage(pageID, siteID int64)
	UnregisterPage(pageID int64)
	GetEntityTags(entityType tag.EntityType, entityID int64) (tag.EntityTags, error)
	GetSiteTagsMap(siteIDs []int64) map[int64][]tag.Tag
	GetPageTagsBatch(pageIDs []int64) map[int64]tag.EntityTags
	MatchSites(filter tag.Filter) tag.MatchResult
	MatchPages(filter tag.Filter) tag.MatchResult
}

var _ TagStore = (*tag.Service)(nil)

// AttachmentHook is an optional seam implemented by internal/attachment once wired.
// A nil AttachmentHook is valid and treated as zero attachments with no cleanup work.
type AttachmentHook interface {
	DeleteByOwnerTx(ctx context.Context, tx *sql.Tx, ownerType string, ownerID int64, deleteFiles bool) (onCommit func(), err error)
	CountByOwners(ctx context.Context, ownerType string, ownerIDs []int64) (map[int64]int, error)
}

// MetaFetcher extracts best-effort metadata and favicon for a normalized URL.
// MVP 1 uses a built-in lightweight Go HTTP fetcher; future milestones can swap in
// a routing fetcher that dispatches per-site external scripts (e.g. Python extractors).
type MetaFetcher interface {
	Fetch(ctx context.Context, parsed ParsedURL) (FetchedMeta, error)
}
