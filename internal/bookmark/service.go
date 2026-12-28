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
	return s.Get(context.WithoutCancel(ctx), updated.ID)
}

// Delete removes any bookmark along with its direct tags, optional attachments, and
// (for site roots) its cached favicon file on disk after commit.
// Bookmarks that still own child pages are rejected with ErrHasChildren.
func (s *Service) Delete(ctx context.Context, id int64, opts DeleteOptions) error {
	if err := validatePositiveID(id); err != nil {
		return err
	}

	var (
		deletedSiteFavicon string
		tagOnCommit        func()
		attOnCommit        func()
	)
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		item, txErr := s.repo.getByID(ctx, tx, id)
		if txErr != nil {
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
		if item.IsSite() {
			deletedSiteFavicon = item.FaviconKey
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
	s.removeSiteFaviconFile(deletedSiteFavicon)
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
