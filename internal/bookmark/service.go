package bookmark

import (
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
	Attachments         AttachmentHook
	Fetcher             MetaFetcher
	IconsDir            string
	OnDomainIconUpdated func(DomainIconUpdatedEvent)
}

// Service orchestrates flat bookmark CRUD, domain icon caching, bookmark-scoped tag
// management, and direct SQL search.
type Service struct {
	db                  *db.DB
	repo                *repo
	attachments         AttachmentHook
	fetcher             MetaFetcher
	iconsDir            string
	onDomainIconUpdated func(DomainIconUpdatedEvent)
}

// NewService constructs a bookmark Service backed by database.
func NewService(database *db.DB, opts ServiceOptions) (*Service, error) {
	if database == nil {
		return nil, errors.New("bookmark service requires a non-nil database")
	}
	return &Service{
		db:                  database,
		repo:                newRepo(database),
		attachments:         opts.Attachments,
		fetcher:             opts.Fetcher,
		iconsDir:            strings.TrimSpace(opts.IconsDir),
		onDomainIconUpdated: opts.OnDomainIconUpdated,
	}, nil
}

// --- URL Inspection & Creation ---

// InspectURL validates and normalizes rawURL and checks for existing bookmarks with
// the same normalized URL.
func (s *Service) InspectURL(ctx context.Context, rawURL string) (URLInspectResult, error) {
	parsed, err := NormalizeURL(rawURL)
	if err != nil {
		return URLInspectResult{}, err
	}
	matches, err := s.repo.findByURL(ctx, s.db.SQL(), parsed.NormalizedURL)
	if err != nil {
		return URLInspectResult{}, err
	}
	return URLInspectResult{
		NormalizedURL:     parsed.NormalizedURL,
		Domain:            parsed.Domain,
		HasDuplicate:      len(matches) > 0,
		ExistingBookmarks: matches,
	}, nil
}

// Create normalizes the URL and tag names, inserts a flat bookmark, binds any tags,
// and fetches the domain's favicon if it is not yet cached in domain_icons.
func (s *Service) Create(ctx context.Context, in CreateInput) (BookmarkItem, error) {
	parsed, err := NormalizeURL(in.URL)
	if err != nil {
		return BookmarkItem{}, err
	}
	tagNames, err := tag.NormalizeNames(in.Tags)
	if err != nil {
		return BookmarkItem{}, err
	}

	var (
		created     Bookmark
		createdTags = []tag.Tag{}
		iconKey     string
		hasIcon     bool
	)
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		created, txErr = s.repo.create(ctx, tx, Bookmark{
			URL:         parsed.NormalizedURL,
			Domain:      parsed.Domain,
			Title:       strings.TrimSpace(in.Title),
			Description: strings.TrimSpace(in.Description),
			CreatedAt:   time.Now().Unix(),
		})
		if txErr != nil {
			return txErr
		}
		if len(tagNames) > 0 {
			createdTags, txErr = s.repo.replaceBookmarkTagsTx(ctx, tx, created.ID, tagNames)
			if txErr != nil {
				return txErr
			}
		}
		iconKey, hasIcon, txErr = s.repo.getDomainIcon(ctx, tx, created.Domain)
		return txErr
	})
	if err != nil {
		return BookmarkItem{}, err
	}

	if !hasIcon {
		// TODO(async-task): enqueue domain favicon fetch onto internal/task after commit
		// instead of executing synchronously here so Create returns immediately.
		if fetchedKey, _ := s.fetchAndPersistDomainIcon(ctx, parsed, "", true); fetchedKey != "" {
			iconKey = fetchedKey
		}
	}

	return BookmarkItem{
		Bookmark:        created,
		DomainIconKey:   iconKey,
		Tags:            nonNilTags(createdTags),
		AttachmentCount: 0,
	}, nil
}

// --- Read / Full-Object Update / Delete ---

// Get returns full details for a single bookmark by ID.
func (s *Service) Get(ctx context.Context, id int64) (BookmarkItem, error) {
	if err := validatePositiveID(id); err != nil {
		return BookmarkItem{}, err
	}

	item, err := s.repo.getByID(ctx, s.db.SQL(), id)
	if err != nil {
		return BookmarkItem{}, err
	}
	tags, err := s.repo.listBookmarkTags(ctx, s.db.SQL(), id)
	if err != nil {
		return BookmarkItem{}, err
	}
	iconKey, _, err := s.repo.getDomainIcon(ctx, s.db.SQL(), item.Domain)
	if err != nil {
		return BookmarkItem{}, err
	}
	attCount, err := s.countSingleBookmarkAttachments(ctx, id)
	if err != nil {
		return BookmarkItem{}, err
	}
	return BookmarkItem{
		Bookmark:        item,
		DomainIconKey:   iconKey,
		Tags:            nonNilTags(tags),
		AttachmentCount: attCount,
	}, nil
}

// Update accepts the full bookmark state from the frontend, compares against current
// database values, and only writes to SQLite when base fields or tags actually changed.
func (s *Service) Update(ctx context.Context, in UpdateInput) (BookmarkItem, error) {
	if err := validatePositiveID(in.ID); err != nil {
		return BookmarkItem{}, err
	}
	parsed, err := NormalizeURL(in.URL)
	if err != nil {
		return BookmarkItem{}, err
	}
	tagNames, err := tag.NormalizeNames(in.Tags)
	if err != nil {
		return BookmarkItem{}, err
	}

	title := strings.TrimSpace(in.Title)
	desc := strings.TrimSpace(in.Description)

	var (
		staleIconKey    string
		needNewIcon     bool
		domainChanged   bool
	)
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		existing, txErr := s.repo.getByID(ctx, tx, in.ID)
		if txErr != nil {
			return txErr
		}
		existingTags, txErr := s.repo.listBookmarkTags(ctx, tx, in.ID)
		if txErr != nil {
			return txErr
		}

		// Compare base fields before writing to avoid redundant disk writes.
		baseChanged := existing.URL != parsed.NormalizedURL ||
			existing.Domain != parsed.Domain ||
			existing.Title != title ||
			existing.Description != desc

		if baseChanged {
			if txErr := s.repo.update(ctx, tx, Bookmark{
				ID:          in.ID,
				URL:         parsed.NormalizedURL,
				Domain:      parsed.Domain,
				Title:       title,
				Description: desc,
			}); txErr != nil {
				return txErr
			}
		}

		// Compare tag name sets before rewriting bookmark_tag_map.
		existingNames := make([]string, len(existingTags))
		for i, t := range existingTags {
			existingNames[i] = t.Name
		}
		if !tag.EqualNameSets(existingNames, tagNames) {
			if _, txErr := s.repo.replaceBookmarkTagsTx(ctx, tx, in.ID, tagNames); txErr != nil {
				return txErr
			}
		}

		// Clean up old domain icon if the domain changed and no bookmarks remain on it.
		if existing.Domain != parsed.Domain {
			domainChanged = true
			staleIconKey, txErr = s.cleanupOrphanDomainIconTx(ctx, tx, existing.Domain)
			if txErr != nil {
				return txErr
			}
			_, hasNewIcon, txErr := s.repo.getDomainIcon(ctx, tx, parsed.Domain)
			if txErr != nil {
				return txErr
			}
			needNewIcon = !hasNewIcon
		}
		return nil
	})
	if err != nil {
		return BookmarkItem{}, err
	}

	s.removeIconFile(staleIconKey)
	if domainChanged && needNewIcon {
		_, _ = s.fetchAndPersistDomainIcon(ctx, parsed, "", true)
	}

	return s.Get(context.WithoutCancel(ctx), in.ID)
}

// Delete removes a bookmark along with its tag associations, managed attachments (and
// their disk copies), and the domain icon cache entry if it was the last bookmark on that domain.
func (s *Service) Delete(ctx context.Context, id int64) error {
	if err := validatePositiveID(id); err != nil {
		return err
	}

	var (
		attOnCommit  func()
		staleIconKey string
	)
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		existing, txErr := s.repo.getByID(ctx, tx, id)
		if txErr != nil {
			return txErr
		}
		if txErr := s.repo.deleteBookmarkTagsTx(ctx, tx, id); txErr != nil {
			return txErr
		}
		if s.attachments != nil {
			attOnCommit, txErr = s.attachments.DeleteByBookmarkTx(ctx, tx, id)
			if txErr != nil {
				return txErr
			}
		}
		if txErr := s.repo.delete(ctx, tx, id); txErr != nil {
			return txErr
		}
		staleIconKey, txErr = s.cleanupOrphanDomainIconTx(ctx, tx, existing.Domain)
		return txErr
	})
	if err != nil {
		return err
	}

	if attOnCommit != nil {
		attOnCommit()
	}
	s.removeIconFile(staleIconKey)
	return nil
}

// --- Full-Result Listing & Filtering ---

// List returns all matching bookmarks (without pagination) hydrated with domain icons,
// tags, and attachment counts so the frontend can group cleanly by domain.
func (s *Service) List(ctx context.Context, in ListInput) ([]BookmarkItem, error) {
	sortBy, err := normalizeSortOrder(in.SortBy)
	if err != nil {
		return nil, err
	}

	nf := tag.NormalizeFilter(in.TagFilter)
	if nf.Impossible {
		return []BookmarkItem{}, nil
	}

	rows, err := s.repo.listBookmarks(ctx, s.db.SQL(), listSpec{
		terms:     splitQueryTerms(in.Query),
		tagFilter: nf,
		domain:    strings.ToLower(strings.TrimSpace(in.Domain)),
		sortBy:    sortBy,
	})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return []BookmarkItem{}, nil
	}

	return s.hydrateItems(ctx, rows)
}

func (s *Service) hydrateItems(ctx context.Context, rows []Bookmark) ([]BookmarkItem, error) {
	ids := make([]int64, len(rows))
	domainSet := make(map[string]struct{}, len(rows))
	domains := make([]string, 0, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
		lowerDomain := strings.ToLower(row.Domain)
		if _, seen := domainSet[lowerDomain]; !seen {
			domainSet[lowerDomain] = struct{}{}
			domains = append(domains, lowerDomain)
		}
	}

	tagsByID, err := s.repo.listBookmarkTagsBatch(ctx, s.db.SQL(), ids)
	if err != nil {
		return nil, err
	}
	iconsByDomain, err := s.repo.listDomainIconsByDomains(ctx, s.db.SQL(), domains)
	if err != nil {
		return nil, err
	}

	var attCounts map[int64]int
	if s.attachments != nil {
		attCounts, err = s.attachments.CountByBookmarks(ctx, ids)
		if err != nil {
			return nil, fmt.Errorf("batch count bookmark attachments: %w", err)
		}
	}

	out := make([]BookmarkItem, len(rows))
	for i, row := range rows {
		out[i] = BookmarkItem{
			Bookmark:        row,
			DomainIconKey:   iconsByDomain[strings.ToLower(row.Domain)],
			Tags:            nonNilTags(tagsByID[row.ID]),
			AttachmentCount: attCounts[row.ID],
		}
	}
	return out, nil
}

// --- Internal Helpers ---

func (s *Service) cleanupOrphanDomainIconTx(ctx context.Context, tx *sql.Tx, domain string) (string, error) {
	remaining, err := s.repo.countByDomain(ctx, tx, domain)
	if err != nil || remaining > 0 {
		return "", err
	}
	iconKey, found, err := s.repo.getDomainIcon(ctx, tx, domain)
	if err != nil || !found {
		return "", err
	}
	if err := s.repo.deleteDomainIcon(ctx, tx, domain); err != nil {
		return "", err
	}
	return iconKey, nil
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
