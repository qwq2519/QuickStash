package bookmark

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// TODO(async-task): remove this request-time timeout cap once create-time domain icon
// fetching runs asynchronously on internal/task off the Create request path.
const createDomainIconTimeout = 4 * time.Second

// RefreshDomainIcon re-fetches and caches the favicon for rawDomain in domain_icons,
// then broadcasts DomainIconUpdatedEvent with the outcome (preserving any existing
// cached icon on fetch failure).
func (s *Service) RefreshDomainIcon(ctx context.Context, rawDomain string) error {
	trimmed := strings.TrimSpace(rawDomain)
	if trimmed == "" {
		return fmt.Errorf("%w: domain cannot be empty", ErrInvalidDomain)
	}
	parsed, err := NormalizeURL(trimmed)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidDomain, err)
	}

	// Prefer the actual stored URL scheme (e.g. http:// for local services) if a bookmark exists.
	if storedURL, found, err := s.repo.findFirstURLByDomain(ctx, s.db.SQL(), parsed.Domain); err == nil && found {
		if storedParsed, parseErr := NormalizeURL(storedURL); parseErr == nil {
			parsed = storedParsed
		}
	}

	existingKey, _, err := s.repo.getDomainIcon(ctx, s.db.SQL(), parsed.Domain)
	if err != nil {
		return err
	}

	// TODO(async-task): enqueue domain icon refresh onto internal/task (dedup by domain)
	// and return immediately; callers already observe completion via DomainIconUpdatedEvent.
	_, err = s.fetchAndPersistDomainIcon(ctx, parsed, existingKey, false)
	return err
}

// fetchAndPersistDomainIcon runs outside any SQLite transaction so network I/O never
// holds the single database connection. On fetch failure, existingKey is preserved and
// the failure reason is delivered via OnDomainIconUpdated.
func (s *Service) fetchAndPersistDomainIcon(ctx context.Context, parsed ParsedURL, existingKey string, isCreate bool) (string, error) {
	if s.fetcher == nil {
		if !isCreate {
			s.emitDomainIconUpdated(DomainIconUpdatedEvent{
				Domain:  parsed.Domain,
				IconKey: existingKey,
				Error:   "favicon fetcher is not configured",
			})
		}
		return existingKey, nil
	}

	fetchCtx := ctx
	var cancel context.CancelFunc
	if isCreate {
		fetchCtx, cancel = context.WithTimeout(ctx, createDomainIconTimeout)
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
		s.emitDomainIconUpdated(DomainIconUpdatedEvent{
			Domain:  parsed.Domain,
			IconKey: existingKey,
			Error:   errMsg,
		})
		return existingKey, nil
	}

	if err := s.repo.upsertDomainIcon(ctx, s.db.SQL(), parsed.Domain, res.FaviconKey); err != nil {
		return existingKey, err
	}

	// Best-effort cleanup if the refreshed icon changed extension (e.g. .ico -> .png).
	if existingKey != "" && existingKey != res.FaviconKey {
		s.removeIconFile(existingKey)
	}

	s.emitDomainIconUpdated(DomainIconUpdatedEvent{
		Domain:  parsed.Domain,
		IconKey: res.FaviconKey,
	})
	return res.FaviconKey, nil
}

func (s *Service) emitDomainIconUpdated(ev DomainIconUpdatedEvent) {
	if s.onDomainIconUpdated != nil {
		s.onDomainIconUpdated(ev)
	}
}

func (s *Service) removeIconFile(iconKey string) {
	if iconKey == "" || s.iconsDir == "" {
		return
	}
	_ = os.Remove(filepath.Join(s.iconsDir, filepath.Base(iconKey)))
}
