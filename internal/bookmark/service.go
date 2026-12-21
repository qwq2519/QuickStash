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

// Service orchestrates site/page persistence, automatic domain attribution,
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

// --- Site Inputs & Shared Delete Options ---

// CreateSiteInput specifies fields for manually creating a site.
type CreateSiteInput struct {
	URL         string   `json:"url"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	FaviconKey  string   `json:"faviconKey"`
	Tags        []string `json:"tags"`
}

// UpdateSiteInput updates a site's editable fields.
// Set UpdateTags to true to replace direct tags with Tags (empty slice clears tags).
type UpdateSiteInput struct {
	ID          int64    `json:"id"`
	URL         string   `json:"url"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	FaviconKey  string   `json:"faviconKey"`
	UpdateTags  bool     `json:"updateTags"`
	Tags        []string `json:"tags"`
}

// DeleteOptions controls optional cleanup behavior when deleting a site or page.
type DeleteOptions struct {
	DeleteAttachments bool `json:"deleteAttachments"`
}

// ListSitesInput controls ordering when listing all sites.
type ListSitesInput struct {
	SortBy SortOrder `json:"sortBy"`
}

// --- Site Operations ---

// CreateSite validates and persists a new site along with optional initial tags,
// syncing the in-memory tag index strictly after SQLite commits.
func (s *Service) CreateSite(ctx context.Context, in CreateSiteInput) (SiteDetail, error) {
	parsed, err := NormalizeURL(in.URL)
	if err != nil {
		return SiteDetail{}, err
	}

	now := s.now()
	siteInput := Site{
		Domain:      parsed.Domain,
		URL:         parsed.NormalizedURL,
		Title:       cmp.Or(strings.TrimSpace(in.Title), parsed.Domain),
		Description: strings.TrimSpace(in.Description),
		FaviconKey:  strings.TrimSpace(in.FaviconKey),
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	var (
		created     Site
		assigned    []tag.Tag
		tagOnCommit func()
	)
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		created, txErr = s.repo.createSite(ctx, tx, siteInput)
		if txErr != nil {
			return txErr
		}
		if len(in.Tags) > 0 {
			assigned, tagOnCommit, txErr = s.tags.SetEntityTagsTx(ctx, tx, tag.EntitySite, created.ID, in.Tags)
			if txErr != nil {
				return txErr
			}
		}
		return nil
	})
	if err != nil {
		return SiteDetail{}, err
	}

	// Sync memory strictly after commit so rolled-back writes never leak into tag index.
	s.tags.RegisterSite(created.ID)
	if tagOnCommit != nil {
		tagOnCommit()
	}

	return SiteDetail{
		SiteSummary: SiteSummary{
			Site:      created,
			PageCount: 0,
			Tags:      nonNilTags(assigned),
		},
		AttachmentCount: 0,
	}, nil
}

// GetSite returns full details for a single site including page count, direct tags,
// and attachment count.
func (s *Service) GetSite(ctx context.Context, id int64) (SiteDetail, error) {
	if err := validatePositiveID(id); err != nil {
		return SiteDetail{}, err
	}

	site, err := s.repo.getSiteByID(ctx, s.db.SQL(), id)
	if err != nil {
		return SiteDetail{}, err
	}
	pageCount, err := s.repo.countPagesBySite(ctx, s.db.SQL(), id)
	if err != nil {
		return SiteDetail{}, err
	}
	attCount, err := s.countSingleOwnerAttachments(ctx, string(tag.EntitySite), id)
	if err != nil {
		return SiteDetail{}, err
	}

	entityTags, err := s.tags.GetEntityTags(tag.EntitySite, id)
	if err != nil {
		return SiteDetail{}, fmt.Errorf("read tags for site id=%d: %w", id, err)
	}

	return SiteDetail{
		SiteSummary: SiteSummary{
			Site:      site,
			PageCount: pageCount,
			Tags:      nonNilTags(entityTags.Own),
		},
		AttachmentCount: attCount,
	}, nil
}

// UpdateSite edits a site's fields and optionally replaces its direct tags in one transaction.
func (s *Service) UpdateSite(ctx context.Context, in UpdateSiteInput) (SiteDetail, error) {
	if err := validatePositiveID(in.ID); err != nil {
		return SiteDetail{}, err
	}
	parsed, err := NormalizeURL(in.URL)
	if err != nil {
		return SiteDetail{}, err
	}

	siteInput := Site{
		ID:          in.ID,
		Domain:      parsed.Domain,
		URL:         parsed.NormalizedURL,
		Title:       strings.TrimSpace(in.Title),
		Description: strings.TrimSpace(in.Description),
		FaviconKey:  strings.TrimSpace(in.FaviconKey),
		UpdatedAt:   s.now(),
	}

	var tagOnCommit func()
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, txErr := s.repo.updateSite(ctx, tx, siteInput); txErr != nil {
			return txErr
		}
		if in.UpdateTags {
			var txErr error
			_, tagOnCommit, txErr = s.tags.SetEntityTagsTx(ctx, tx, tag.EntitySite, in.ID, in.Tags)
			if txErr != nil {
				return txErr
			}
		}
		return nil
	})
	if err != nil {
		return SiteDetail{}, err
	}

	if tagOnCommit != nil {
		tagOnCommit()
	}
	return s.GetSite(ctx, in.ID)
}

// DeleteSite removes an empty site along with its direct tags and optional attachments.
// Sites that still own any pages (of any status) are rejected with ErrSiteHasPages.
func (s *Service) DeleteSite(ctx context.Context, id int64, opts DeleteOptions) error {
	if err := validatePositiveID(id); err != nil {
		return err
	}

	var (
		tagOnCommit func()
		attOnCommit func()
	)
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, txErr := s.repo.getSiteByID(ctx, tx, id); txErr != nil {
			return txErr
		}
		pageCount, txErr := s.repo.countPagesBySite(ctx, tx, id)
		if txErr != nil {
			return txErr
		}
		if pageCount > 0 {
			return fmt.Errorf("%w: site id=%d still has %d page(s)", ErrSiteHasPages, id, pageCount)
		}

		tagOnCommit, txErr = s.tags.DeleteEntityTagsTx(ctx, tx, tag.EntitySite, id)
		if txErr != nil {
			return txErr
		}
		if s.attachments != nil {
			attOnCommit, txErr = s.attachments.DeleteByOwnerTx(ctx, tx, string(tag.EntitySite), id, opts.DeleteAttachments)
			if txErr != nil {
				return txErr
			}
		}
		return s.repo.deleteSite(ctx, tx, id)
	})
	if err != nil {
		return err
	}

	if tagOnCommit != nil {
		tagOnCommit()
	}
	s.tags.UnregisterSite(id)
	if attOnCommit != nil {
		attOnCommit()
	}
	return nil
}

// ListSites returns all sites ordered by SortBy (defaulting to updated_desc) with
// page counts and direct tags hydrated from memory.
func (s *Service) ListSites(ctx context.Context, in ListSitesInput) ([]SiteSummary, error) {
	sortBy, err := normalizeSortOrder(in.SortBy)
	if err != nil {
		return nil, err
	}

	sites, err := s.repo.listSites(ctx, s.db.SQL(), sortBy)
	if err != nil {
		return nil, err
	}
	if len(sites) == 0 {
		return []SiteSummary{}, nil
	}

	siteIDs := make([]int64, len(sites))
	for i, site := range sites {
		siteIDs[i] = site.ID
	}
	pageCounts, err := s.repo.countPagesBySiteIDs(ctx, s.db.SQL(), siteIDs)
	if err != nil {
		return nil, err
	}
	tagsBySite := s.tags.GetSiteTagsMap(siteIDs)

	out := make([]SiteSummary, len(sites))
	for i, site := range sites {
		out[i] = SiteSummary{
			Site:      site,
			PageCount: pageCounts[site.ID],
			Tags:      nonNilTags(tagsBySite[site.ID]),
		}
	}
	return out, nil
}

// --- Shared Validation & Attachment Helpers ---

func (s *Service) countSingleOwnerAttachments(ctx context.Context, ownerType string, ownerID int64) (int, error) {
	if s.attachments == nil {
		return 0, nil
	}
	counts, err := s.attachments.CountByOwners(ctx, ownerType, []int64{ownerID})
	if err != nil {
		return 0, fmt.Errorf("count attachments for %s id=%d: %w", ownerType, ownerID, err)
	}
	return counts[ownerID], nil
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
