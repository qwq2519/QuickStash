package bookmark

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"quickstash/internal/tag"
)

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
