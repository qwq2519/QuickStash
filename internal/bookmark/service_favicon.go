package bookmark

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// TODO(async-task): remove this request-time timeout cap once create-time favicon
// fetching runs asynchronously on internal/task off the CreateBookmark request path.
const siteCreateFaviconTimeout = 4 * time.Second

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

	if err := s.repo.updateFaviconKey(ctx, s.db.SQL(), site.ID, res.FaviconKey); err != nil {
		if errors.Is(err, ErrNotFound) {
			return "", nil
		}
		return site.FaviconKey, err
	}

	// Best-effort cleanup if the refreshed icon changed file extension (e.g. .ico -> .png).
	if site.FaviconKey != "" && site.FaviconKey != res.FaviconKey {
		s.removeSiteFaviconFile(site.FaviconKey)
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

func (s *Service) removeSiteFaviconFile(faviconKey string) {
	if faviconKey == "" || s.iconsDir == "" {
		return
	}
	_ = os.Remove(filepath.Join(s.iconsDir, filepath.Base(faviconKey)))
}
