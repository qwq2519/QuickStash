package bookmark

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"quickstash/internal/db"
	"quickstash/internal/tag"
)

// TODO(async-task): remove this request-time timeout cap once create-time favicon
// fetching runs asynchronously on internal/task off the CreateBookmark request path.
const siteCreateFaviconTimeout = 4 * time.Second

// ServiceOptions configures optional collaborators for the bookmark Service.
// Nil fields are valid and gracefully disable optional features until wired.
type ServiceOptions struct {
	Attachments      AttachmentHook
	Fetcher          MetaFetcher
	IconsDir         string
	OnFaviconUpdated func(FaviconUpdatedEvent)
}

// Service orchestrates unified bookmark persistence, automatic domain attribution,
// tag-index synchronization, and search/metadata workflows.
type Service struct {
	db               *db.DB
	repo             *repo
	tags             TagStore
	attachments      AttachmentHook
	fetcher          MetaFetcher
	iconsDir         string
	onFaviconUpdated func(FaviconUpdatedEvent)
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
		db:               database,
		repo:             newRepo(database),
		tags:             tags,
		attachments:      opts.Attachments,
		fetcher:          opts.Fetcher,
		iconsDir:         strings.TrimSpace(opts.IconsDir),
		onFaviconUpdated: opts.OnFaviconUpdated,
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
	now := time.Now().Unix()
	siteInput := Bookmark{
		ParentID:    0,
		Domain:      parsed.Domain,
		URL:         parsed.NormalizedURL,
		Title:       cmp.Or(strings.TrimSpace(in.Title), parsed.Domain),
		Description: strings.TrimSpace(in.Description),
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

	// TODO(async-task): enqueue site favicon fetch onto internal/task after commit
	// instead of executing synchronously here so CreateBookmark returns immediately.
	if updatedKey, _ := s.fetchAndPersistSiteFavicon(ctx, created, true); updatedKey != "" {
		created.FaviconKey = updatedKey
	}

	return s.buildDetail(created, nil, 0, 0)
}

func (s *Service) createChildPage(ctx context.Context, parsed ParsedURL, in CreateBookmarkInput) (BookmarkDetail, error) {
	now := time.Now().Unix()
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

		// Child pages never own favicons; UI renders the owning site's favicon via Parent.FaviconKey.
		createdPage, txErr = s.repo.create(ctx, tx, Bookmark{
			ParentID:    site.ID,
			Domain:      parsed.Domain,
			URL:         parsed.NormalizedURL,
			Title:       strings.TrimSpace(in.Title),
			Description: strings.TrimSpace(in.Description),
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

	if createdSite {
		// TODO(async-task): enqueue auto-created site favicon fetch onto internal/task
		// after commit instead of executing synchronously here.
		if updatedKey, _ := s.fetchAndPersistSiteFavicon(ctx, site, true); updatedKey != "" {
			site.FaviconKey = updatedKey
		}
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

		title := strings.TrimSpace(in.Title)
		if existing.IsSite() {
			title = cmp.Or(title, parsed.Domain)
		}

		updated, txErr = s.repo.update(ctx, tx, Bookmark{
			ID:          in.ID,
			ParentID:    targetParentID,
			Domain:      parsed.Domain,
			URL:         parsed.NormalizedURL,
			Title:       title,
			Description: strings.TrimSpace(in.Description),
			UpdatedAt:   time.Now().Unix(),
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

// RefreshSiteFavicon triggers a favicon re-fetch for an existing site root and emits
// FaviconUpdatedEvent with the outcome (preserving any existing icon on fetch failure).
// Child pages are rejected with ErrNotSite.
func (s *Service) RefreshSiteFavicon(ctx context.Context, siteID int64) error {
	if err := validatePositiveID(siteID); err != nil {
		return err
	}
	item, err := s.repo.getByID(ctx, s.db.SQL(), siteID)
	if err != nil {
		return err
	}
	if !item.IsSite() {
		return fmt.Errorf("%w: id=%d", ErrNotSite, siteID)
	}

	// TODO(async-task): enqueue site favicon refresh onto internal/task (dedup by siteID)
	// and return immediately; callers already observe completion via FaviconUpdatedEvent.
	_, err = s.fetchAndPersistSiteFavicon(ctx, item, false)
	return err
}

// fetchAndPersistSiteFavicon runs outside any SQLite transaction so network I/O never
// holds the single database connection. On fetch failure, the previously persisted icon
// is kept intact and the failure reason is delivered via OnFaviconUpdated.
func (s *Service) fetchAndPersistSiteFavicon(ctx context.Context, site Bookmark, isCreate bool) (string, error) {
	if s.fetcher == nil {
		if !isCreate {
			s.emitFaviconUpdated(FaviconUpdatedEvent{
				SiteID:     site.ID,
				FaviconKey: site.FaviconKey,
				Error:      "favicon fetcher is not configured",
			})
		}
		return site.FaviconKey, nil
	}

	parsed, err := NormalizeURL(site.URL)
	if err != nil {
		s.emitFaviconUpdated(FaviconUpdatedEvent{
			SiteID:     site.ID,
			FaviconKey: site.FaviconKey,
			Error:      err.Error(),
		})
		return site.FaviconKey, nil
	}

	fetchCtx := ctx
	var cancel context.CancelFunc
	if isCreate {
		fetchCtx, cancel = context.WithTimeout(ctx, siteCreateFaviconTimeout)
		defer cancel()
	}

	res, fetchErr := s.fetcher.FetchFavicon(fetchCtx, parsed)
	if fetchErr != nil || res.FetchError != "" || res.FaviconKey == "" {
		errMsg := res.FetchError
		if errMsg == "" && fetchErr != nil {
			errMsg = fetchErr.Error()
		}
		if errMsg == "" {
			errMsg = "favicon not found"
		}
		s.emitFaviconUpdated(FaviconUpdatedEvent{
			SiteID:     site.ID,
			FaviconKey: site.FaviconKey,
			Error:      errMsg,
		})
		return site.FaviconKey, nil
	}

	if err := s.repo.updateFaviconKey(ctx, s.db.SQL(), site.ID, res.FaviconKey, time.Now().Unix()); err != nil {
		if errors.Is(err, ErrNotFound) {
			return "", nil
		}
		return site.FaviconKey, err
	}

	// Best-effort cleanup if the refreshed icon changed file extension (e.g. .ico -> .png).
	if site.FaviconKey != "" && site.FaviconKey != res.FaviconKey && s.iconsDir != "" {
		_ = os.Remove(filepath.Join(s.iconsDir, filepath.Base(site.FaviconKey)))
	}

	s.emitFaviconUpdated(FaviconUpdatedEvent{
		SiteID:     site.ID,
		FaviconKey: res.FaviconKey,
	})
	return res.FaviconKey, nil
}

func (s *Service) emitFaviconUpdated(ev FaviconUpdatedEvent) {
	if s.onFaviconUpdated != nil {
		s.onFaviconUpdated(ev)
	}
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
