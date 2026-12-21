package bookmark

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"quickstash/internal/db"
	"quickstash/internal/tag"
)

// ServiceOptions configures optional collaborators for the bookmark Service.
// Nil fields are valid and gracefully disable optional features until wired.
type ServiceOptions struct {
	Attachments AttachmentHook
	Fetcher     MetaFetcher
}

// Service orchestrates unified bookmark persistence, automatic domain attribution,
// tag-index synchronization, and search/metadata workflows.
type Service struct {
	db          *db.DB
	repo        *repo
	tags        TagStore
	attachments AttachmentHook
	fetcher     MetaFetcher
	now         func() int64
}

// NewService constructs a bookmark Service backed by database and tags.
func NewService(database *db.DB, tags TagStore, opts ServiceOptions) (*Service, error) {
	if database == nil {
		return nil, errors.New("bookmark service requires a non-nil database")
	}
	if tags == nil {
		return nil, errors.New("bookmark service requires a non-nil tag store")
	}
	return &Service{
		db:          database,
		repo:        newRepo(database),
		tags:        tags,
		attachments: opts.Attachments,
		fetcher:     opts.Fetcher,
		now:         func() int64 { return time.Now().Unix() },
	}, nil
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
type CreateBookmarkInput struct {
	ParentID    int64    `json:"parentId"`
	URL         string   `json:"url"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	FaviconKey  string   `json:"faviconKey"`
	Tags        []string `json:"tags"`
}

// UpdateBookmarkInput updates any bookmark (site root or child page).
// Leave ParentID 0 to keep the existing parent; set UpdateTags to true to replace direct tags.
type UpdateBookmarkInput struct {
	ID          int64    `json:"id"`
	ParentID    int64    `json:"parentId"`
	URL         string   `json:"url"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	FaviconKey  string   `json:"faviconKey"`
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

// ListChildrenInput sorts and optionally paginates child pages belonging to a site root.
type ListChildrenInput struct {
	ParentID int64     `json:"parentId"`
	SortBy   SortOrder `json:"sortBy"`
	Limit    int       `json:"limit"`
	Offset   int       `json:"offset"`
}

// BookmarkListResult returns a slice of BookmarkSummary entries and total count.
type BookmarkListResult struct {
	Items []BookmarkSummary `json:"items"`
	Total int               `json:"total"`
}

// --- URL Inspection & Creation ---

// InspectURL validates and normalizes rawURL, previews the owning site root (if any),
// and checks for existing bookmarks with the same normalized URL.
func (s *Service) InspectURL(ctx context.Context, rawURL string) (URLInspectResult, error) {
	parsed, err := NormalizeURL(rawURL)
	if err != nil {
		return URLInspectResult{}, err
	}

	site, found, err := s.repo.getSiteByDomain(ctx, s.db.SQL(), parsed.Domain)
	if err != nil {
		return URLInspectResult{}, err
	}
	matches, err := s.repo.findByURL(ctx, s.db.SQL(), parsed.NormalizedURL)
	if err != nil {
		return URLInspectResult{}, err
	}

	res := URLInspectResult{
		NormalizedURL:     parsed.NormalizedURL,
		Domain:            parsed.Domain,
		SiteURL:           parsed.SiteURL,
		IsRootURL:         parsed.IsRootURL,
		HasDuplicate:      len(matches) > 0,
		ExistingBookmarks: matches,
	}
	if found {
		res.ExistingSite = &site
	}
	return res, nil
}

// CreateBookmark normalizes the URL and creates either a site root or a child page:
//   - ParentID > 0: creates a child page directly under the specified site root.
//   - ParentID == 0 & bare root URL: creates a site root (rejecting duplicate domains).
//   - ParentID == 0 & specific page URL: resolves or auto-creates the domain's site root,
//     then creates a child page under it.
func (s *Service) CreateBookmark(ctx context.Context, in CreateBookmarkInput) (BookmarkDetail, error) {
	if in.ParentID < 0 {
		return BookmarkDetail{}, fmt.Errorf("%w: %d", ErrInvalidID, in.ParentID)
	}
	parsed, err := NormalizeURL(in.URL)
	if err != nil {
		return BookmarkDetail{}, err
	}

	if in.ParentID == 0 && parsed.IsRootURL {
		return s.createSiteRoot(ctx, parsed, in)
	}
	return s.createChildPage(ctx, parsed, in)
}

func (s *Service) createSiteRoot(ctx context.Context, parsed ParsedURL, in CreateBookmarkInput) (BookmarkDetail, error) {
	now := s.now()
	siteInput := Bookmark{
		ParentID:    0,
		Domain:      parsed.Domain,
		URL:         parsed.NormalizedURL,
		Title:       cmp.Or(strings.TrimSpace(in.Title), parsed.Domain),
		Description: strings.TrimSpace(in.Description),
		FaviconKey:  strings.TrimSpace(in.FaviconKey),
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	var (
		created     Bookmark
		tagOnCommit func()
	)
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		created, txErr = s.repo.create(ctx, tx, siteInput)
		if txErr != nil {
			return txErr
		}
		if len(in.Tags) > 0 {
			_, tagOnCommit, txErr = s.tags.SetEntityTagsTx(ctx, tx, tag.EntityBookmark, created.ID, in.Tags)
			if txErr != nil {
				return txErr
			}
		}
		return nil
	})
	if err != nil {
		return BookmarkDetail{}, err
	}

	s.tags.RegisterBookmark(created.ID, 0)
	if tagOnCommit != nil {
		tagOnCommit()
	}
	return s.buildDetail(created, nil, 0, 0)
}

func (s *Service) createChildPage(ctx context.Context, parsed ParsedURL, in CreateBookmarkInput) (BookmarkDetail, error) {
	now := s.now()
	var (
		site        Bookmark
		createdSite bool
		createdPage Bookmark
		tagOnCommit func()
	)
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		if in.ParentID > 0 {
			site, txErr = s.resolveTargetSiteRootTx(ctx, tx, in.ParentID)
			if txErr != nil {
				return txErr
			}
		} else {
			var found bool
			site, found, txErr = s.repo.getSiteByDomain(ctx, tx, parsed.Domain)
			if txErr != nil {
				return txErr
			}
			if !found {
				site, txErr = s.repo.create(ctx, tx, Bookmark{
					ParentID:  0,
					Domain:    parsed.Domain,
					URL:       parsed.SiteURL,
					Title:     parsed.Domain,
					CreatedAt: now,
					UpdatedAt: now,
				})
				if txErr != nil {
					return txErr
				}
				createdSite = true
			}
		}

		createdPage, txErr = s.repo.create(ctx, tx, Bookmark{
			ParentID:    site.ID,
			Domain:      parsed.Domain,
			URL:         parsed.NormalizedURL,
			Title:       strings.TrimSpace(in.Title),
			Description: strings.TrimSpace(in.Description),
			FaviconKey:  strings.TrimSpace(in.FaviconKey),
			CreatedAt:   now,
			UpdatedAt:   now,
		})
		if txErr != nil {
			return txErr
		}

		if len(in.Tags) > 0 {
			_, tagOnCommit, txErr = s.tags.SetEntityTagsTx(ctx, tx, tag.EntityBookmark, createdPage.ID, in.Tags)
			if txErr != nil {
				return txErr
			}
		}
		return nil
	})
	if err != nil {
		return BookmarkDetail{}, err
	}

	// Register parent site before child page so inherited tags resolve immediately.
	if createdSite {
		s.tags.RegisterBookmark(site.ID, 0)
	}
	s.tags.RegisterBookmark(createdPage.ID, site.ID)
	if tagOnCommit != nil {
		tagOnCommit()
	}

	parentRef := site.Ref()
	return s.buildDetail(createdPage, &parentRef, 0, 0)
}

// --- Unified Read / Update / Delete ---

// Get returns full details for any bookmark (site root or child page).
func (s *Service) Get(ctx context.Context, id int64) (BookmarkDetail, error) {
	if err := validatePositiveID(id); err != nil {
		return BookmarkDetail{}, err
	}

	item, err := s.repo.getByID(ctx, s.db.SQL(), id)
	if err != nil {
		return BookmarkDetail{}, err
	}

	var (
		parentRef  *BookmarkRef
		childCount int
	)
	if item.IsSite() {
		childCount, err = s.repo.countChildren(ctx, s.db.SQL(), id)
		if err != nil {
			return BookmarkDetail{}, err
		}
	} else {
		parent, err := s.repo.getByID(ctx, s.db.SQL(), item.ParentID)
		if err != nil {
			return BookmarkDetail{}, err
		}
		ref := parent.Ref()
		parentRef = &ref
	}

	attCount, err := s.countSingleBookmarkAttachments(ctx, id)
	if err != nil {
		return BookmarkDetail{}, err
	}
	return s.buildDetail(item, parentRef, childCount, attCount)
}

// Update edits a site root or child page, optionally migrating a child page to another
// site root and replacing direct tags within a single transaction.
func (s *Service) Update(ctx context.Context, in UpdateBookmarkInput) (BookmarkDetail, error) {
	if err := validatePositiveID(in.ID); err != nil {
		return BookmarkDetail{}, err
	}
	if in.ParentID < 0 {
		return BookmarkDetail{}, fmt.Errorf("%w: %d", ErrInvalidID, in.ParentID)
	}
	parsed, err := NormalizeURL(in.URL)
	if err != nil {
		return BookmarkDetail{}, err
	}

	var (
		existing    Bookmark
		updated     Bookmark
		tagOnCommit func()
	)
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		existing, txErr = s.repo.getByID(ctx, tx, in.ID)
		if txErr != nil {
			return txErr
		}

		targetParentID, txErr := s.resolveUpdatedParentTx(ctx, tx, existing, in.ParentID)
		if txErr != nil {
			return txErr
		}

		updated, txErr = s.repo.update(ctx, tx, Bookmark{
			ID:          in.ID,
			ParentID:    targetParentID,
			Domain:      parsed.Domain,
			URL:         parsed.NormalizedURL,
			Title:       strings.TrimSpace(in.Title),
			Description: strings.TrimSpace(in.Description),
			FaviconKey:  strings.TrimSpace(in.FaviconKey),
			UpdatedAt:   s.now(),
		})
		if txErr != nil {
			return txErr
		}

		if in.UpdateTags {
			_, tagOnCommit, txErr = s.tags.SetEntityTagsTx(ctx, tx, tag.EntityBookmark, updated.ID, in.Tags)
			if txErr != nil {
				return txErr
			}
		}
		return nil
	})
	if err != nil {
		return BookmarkDetail{}, err
	}

	if updated.ParentID != existing.ParentID {
		s.tags.RegisterBookmark(updated.ID, updated.ParentID)
	}
	if tagOnCommit != nil {
		tagOnCommit()
	}
	return s.Get(ctx, updated.ID)
}

// Delete removes any bookmark along with its direct tags and optional attachments.
// Bookmarks that still own child pages are rejected with ErrHasChildren.
func (s *Service) Delete(ctx context.Context, id int64, opts DeleteOptions) error {
	if err := validatePositiveID(id); err != nil {
		return err
	}

	var (
		tagOnCommit func()
		attOnCommit func()
	)
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, txErr := s.repo.getByID(ctx, tx, id); txErr != nil {
			return txErr
		}
		childCount, txErr := s.repo.countChildren(ctx, tx, id)
		if txErr != nil {
			return txErr
		}
		if childCount > 0 {
			return fmt.Errorf("%w: bookmark id=%d still has %d child page(s)", ErrHasChildren, id, childCount)
		}

		tagOnCommit, txErr = s.tags.DeleteEntityTagsTx(ctx, tx, tag.EntityBookmark, id)
		if txErr != nil {
			return txErr
		}
		if s.attachments != nil {
			attOnCommit, txErr = s.attachments.DeleteByBookmarkTx(ctx, tx, id, opts.DeleteAttachments)
			if txErr != nil {
				return txErr
			}
		}
		return s.repo.delete(ctx, tx, id)
	})
	if err != nil {
		return err
	}

	if tagOnCommit != nil {
		tagOnCommit()
	}
	s.tags.UnregisterBookmark(id)
	if attOnCommit != nil {
		attOnCommit()
	}
	return nil
}

// --- Listing ---

// ListSites returns all site roots ordered by SortBy with child counts and direct tags hydrated.
func (s *Service) ListSites(ctx context.Context, in ListSitesInput) ([]BookmarkSummary, error) {
	sortBy, err := normalizeSortOrder(in.SortBy)
	if err != nil {
		return nil, err
	}

	sites, err := s.repo.listSites(ctx, s.db.SQL(), sortBy)
	if err != nil {
		return nil, err
	}
	if len(sites) == 0 {
		return []BookmarkSummary{}, nil
	}

	ids := bookmarkIDs(sites)
	childCounts, err := s.repo.countChildrenByParentIDs(ctx, s.db.SQL(), ids)
	if err != nil {
		return nil, err
	}
	tagsByID := s.tags.GetBookmarkTagsBatch(ids)

	out := make([]BookmarkSummary, len(sites))
	for i, site := range sites {
		out[i] = BookmarkSummary{
			Bookmark:   site,
			ChildCount: childCounts[site.ID],
			OwnTags:    nonNilTags(tagsByID[site.ID].Own),
		}
	}
	return out, nil
}

// ListChildren returns a compact, sorted, and optionally paginated list of child pages
// owned by ParentID.
func (s *Service) ListChildren(ctx context.Context, in ListChildrenInput) (BookmarkListResult, error) {
	if err := validatePositiveID(in.ParentID); err != nil {
		return BookmarkListResult{}, err
	}
	sortBy, err := normalizeSortOrder(in.SortBy)
	if err != nil {
		return BookmarkListResult{}, err
	}

	if _, err := s.repo.getByID(ctx, s.db.SQL(), in.ParentID); err != nil {
		return BookmarkListResult{}, err
	}

	children, total, err := s.repo.listChildren(ctx, s.db.SQL(), in.ParentID, sortBy, in.Limit, in.Offset)
	if err != nil {
		return BookmarkListResult{}, err
	}
	if len(children) == 0 {
		return BookmarkListResult{Items: []BookmarkSummary{}, Total: total}, nil
	}

	tagsByID := s.tags.GetBookmarkTagsBatch(bookmarkIDs(children))
	items := make([]BookmarkSummary, len(children))
	for i, child := range children {
		items[i] = BookmarkSummary{
			Bookmark: child,
			OwnTags:  nonNilTags(tagsByID[child.ID].Own),
		}
	}
	return BookmarkListResult{Items: items, Total: total}, nil
}

// --- Internal Helpers ---

// resolveUpdatedParentTx enforces the two-level site->page invariant: site roots cannot
// become child pages, and child pages can only migrate to an existing site root.
func (s *Service) resolveUpdatedParentTx(ctx context.Context, tx *sql.Tx, existing Bookmark, requestedParentID int64) (int64, error) {
	if requestedParentID == 0 || requestedParentID == existing.ParentID {
		return existing.ParentID, nil
	}
	if existing.IsSite() {
		return 0, fmt.Errorf("%w: cannot assign parent to site root id=%d", ErrInvalidParent, existing.ID)
	}
	if requestedParentID == existing.ID {
		return 0, fmt.Errorf("%w: bookmark cannot be its own parent", ErrInvalidParent)
	}
	target, err := s.resolveTargetSiteRootTx(ctx, tx, requestedParentID)
	if err != nil {
		return 0, err
	}
	return target.ID, nil
}

func (s *Service) resolveTargetSiteRootTx(ctx context.Context, tx *sql.Tx, targetID int64) (Bookmark, error) {
	target, err := s.repo.getByID(ctx, tx, targetID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Bookmark{}, fmt.Errorf("%w: parent id=%d not found", ErrInvalidParent, targetID)
		}
		return Bookmark{}, err
	}
	if !target.IsSite() {
		return Bookmark{}, fmt.Errorf("%w: parent id=%d must be a site root", ErrInvalidParent, targetID)
	}
	return target, nil
}

func (s *Service) buildDetail(item Bookmark, parent *BookmarkRef, childCount, attCount int) (BookmarkDetail, error) {
	entityTags, err := s.tags.GetEntityTags(tag.EntityBookmark, item.ID)
	if err != nil {
		return BookmarkDetail{}, fmt.Errorf("read tags for bookmark id=%d: %w", item.ID, err)
	}
	return BookmarkDetail{
		BookmarkSummary: BookmarkSummary{
			Bookmark:   item,
			ChildCount: childCount,
			OwnTags:    nonNilTags(entityTags.Own),
		},
		Parent:          parent,
		InheritedTags:   nonNilTags(entityTags.Inherited),
		AttachmentCount: attCount,
	}, nil
}

func (s *Service) countSingleBookmarkAttachments(ctx context.Context, bookmarkID int64) (int, error) {
	if s.attachments == nil {
		return 0, nil
	}
	counts, err := s.attachments.CountByBookmarks(ctx, []int64{bookmarkID})
	if err != nil {
		return 0, fmt.Errorf("count attachments for bookmark id=%d: %w", bookmarkID, err)
	}
	return counts[bookmarkID], nil
}

func bookmarkIDs(items []Bookmark) []int64 {
	ids := make([]int64, len(items))
	for i, item := range items {
		ids[i] = item.ID
	}
	return ids
}

func validatePositiveID(id int64) error {
	if id <= 0 {
		return fmt.Errorf("%w: %d", ErrInvalidID, id)
	}
	return nil
}

func normalizeSortOrder(raw SortOrder) (SortOrder, error) {
	if raw == "" {
		return DefaultSortOrder, nil
	}
	if !raw.Valid() {
		return "", fmt.Errorf("%w: %q", ErrInvalidSort, raw)
	}
	return raw, nil
}

func nonNilTags(tags []tag.Tag) []tag.Tag {
	if tags == nil {
		return []tag.Tag{}
	}
	return tags
}
