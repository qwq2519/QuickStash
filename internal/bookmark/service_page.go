package bookmark

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"quickstash/internal/tag"
)

// --- Page Inputs & Operation-Specific Results ---

// CreatePageInput specifies fields for bookmarking a web page.
// When SiteID is 0, the page is automatically attributed to (or creates) the site matching its domain.
type CreatePageInput struct {
	URL         string     `json:"url"`
	SiteID      int64      `json:"siteId"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Status      PageStatus `json:"status"`
	Tags        []string   `json:"tags"`
}

// UpdatePageInput updates a page's editable fields, including optional site reassignment.
// Leave SiteID 0 or Status empty to keep the existing value; set UpdateTags to true to replace direct tags.
type UpdatePageInput struct {
	ID          int64      `json:"id"`
	SiteID      int64      `json:"siteId"`
	URL         string     `json:"url"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Status      PageStatus `json:"status"`
	UpdateTags  bool       `json:"updateTags"`
	Tags        []string   `json:"tags"`
}

// ListPagesInput filters, sorts, and paginates pages owned by a specific site.
type ListPagesInput struct {
	SiteID   int64        `json:"siteId"`
	Statuses []PageStatus `json:"statuses"`
	SortBy   SortOrder    `json:"sortBy"`
	Limit    int          `json:"limit"`
	Offset   int          `json:"offset"`
}

// PageListResult returns compact PageSummary entries for a single site along with total count.
type PageListResult struct {
	Items []PageSummary `json:"items"`
	Total int           `json:"total"`
}

// DuplicateCheckResult reports whether a normalized URL already matches existing pages
// and whether its domain already has a parent site.
type DuplicateCheckResult struct {
	NormalizedURL string `json:"normalizedUrl"`
	Domain        string `json:"domain"`
	HasDuplicate  bool   `json:"hasDuplicate"`
	ExistingSite  *Site  `json:"existingSite,omitempty"`
	ExistingPages []Page `json:"existingPages"`
}

// --- Page Operations ---

// CreatePage normalizes the URL, resolves or auto-creates the owning site by domain,
// inserts the page with optional direct tags in one transaction, and syncs memory on commit.
func (s *Service) CreatePage(ctx context.Context, in CreatePageInput) (PageDetail, error) {
	parsed, err := NormalizeURL(in.URL)
	if err != nil {
		return PageDetail{}, err
	}
	if in.SiteID < 0 {
		return PageDetail{}, fmt.Errorf("%w: %d", ErrInvalidID, in.SiteID)
	}
	status, err := normalizePageStatus(in.Status, StatusActive)
	if err != nil {
		return PageDetail{}, err
	}

	now := s.now()
	var (
		site        Site
		createdSite bool
		createdPage Page
		tagOnCommit func()
	)

	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		// Resolve explicit site target or auto-attribute/create by normalized domain.
		if in.SiteID > 0 {
			site, txErr = s.repo.getSiteByID(ctx, tx, in.SiteID)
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
				site, txErr = s.repo.createSite(ctx, tx, Site{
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

		createdPage, txErr = s.repo.createPage(ctx, tx, Page{
			SiteID:      site.ID,
			URL:         parsed.NormalizedURL,
			Title:       strings.TrimSpace(in.Title),
			Description: strings.TrimSpace(in.Description),
			Status:      status,
			CreatedAt:   now,
			UpdatedAt:   now,
		})
		if txErr != nil {
			return txErr
		}

		if len(in.Tags) > 0 {
			_, tagOnCommit, txErr = s.tags.SetEntityTagsTx(ctx, tx, tag.EntityPage, createdPage.ID, in.Tags)
			if txErr != nil {
				return txErr
			}
		}
		return nil
	})
	if err != nil {
		return PageDetail{}, err
	}

	// Sync memory strictly after commit; register parent site before child page.
	if createdSite {
		s.tags.RegisterSite(site.ID)
	}
	s.tags.RegisterPage(createdPage.ID, site.ID)
	if tagOnCommit != nil {
		tagOnCommit()
	}

	return s.buildPageDetail(ctx, createdPage, site, 0)
}

// GetPage returns full details for a single page, including its parent site summary,
// separate own/inherited tags, and attachment count.
func (s *Service) GetPage(ctx context.Context, id int64) (PageDetail, error) {
	if err := validatePositiveID(id); err != nil {
		return PageDetail{}, err
	}

	page, err := s.repo.getPageByID(ctx, s.db.SQL(), id)
	if err != nil {
		return PageDetail{}, err
	}
	site, err := s.repo.getSiteByID(ctx, s.db.SQL(), page.SiteID)
	if err != nil {
		return PageDetail{}, err
	}
	attCount, err := s.countSingleOwnerAttachments(ctx, string(tag.EntityPage), id)
	if err != nil {
		return PageDetail{}, err
	}
	return s.buildPageDetail(ctx, page, site, attCount)
}

// UpdatePage edits a page's fields, optional parent-site attribution, and optional direct tags.
// When the parent site changes, inherited tag mappings in memory switch immediately on commit.
func (s *Service) UpdatePage(ctx context.Context, in UpdatePageInput) (PageDetail, error) {
	if err := validatePositiveID(in.ID); err != nil {
		return PageDetail{}, err
	}
	if in.SiteID < 0 {
		return PageDetail{}, fmt.Errorf("%w: %d", ErrInvalidID, in.SiteID)
	}
	parsed, err := NormalizeURL(in.URL)
	if err != nil {
		return PageDetail{}, err
	}
	if in.Status != "" && !in.Status.Valid() {
		return PageDetail{}, fmt.Errorf("%w: %q", ErrInvalidStatus, in.Status)
	}

	var (
		existing    Page
		updated     Page
		targetSite  Site
		tagOnCommit func()
	)
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		existing, txErr = s.repo.getPageByID(ctx, tx, in.ID)
		if txErr != nil {
			return txErr
		}

		targetSiteID := existing.SiteID
		if in.SiteID > 0 {
			targetSiteID = in.SiteID
		}
		targetSite, txErr = s.repo.getSiteByID(ctx, tx, targetSiteID)
		if txErr != nil {
			return txErr
		}

		targetStatus := existing.Status
		if in.Status != "" {
			targetStatus = in.Status
		}

		updated, txErr = s.repo.updatePage(ctx, tx, Page{
			ID:          in.ID,
			SiteID:      targetSiteID,
			URL:         parsed.NormalizedURL,
			Title:       strings.TrimSpace(in.Title),
			Description: strings.TrimSpace(in.Description),
			Status:      targetStatus,
			UpdatedAt:   s.now(),
		})
		if txErr != nil {
			return txErr
		}

		if in.UpdateTags {
			_, tagOnCommit, txErr = s.tags.SetEntityTagsTx(ctx, tx, tag.EntityPage, updated.ID, in.Tags)
			if txErr != nil {
				return txErr
			}
		}
		return nil
	})
	if err != nil {
		return PageDetail{}, err
	}

	if updated.SiteID != existing.SiteID {
		s.tags.RegisterPage(updated.ID, updated.SiteID)
	}
	if tagOnCommit != nil {
		tagOnCommit()
	}

	attCount, err := s.countSingleOwnerAttachments(ctx, string(tag.EntityPage), updated.ID)
	if err != nil {
		return PageDetail{}, err
	}
	return s.buildPageDetail(ctx, updated, targetSite, attCount)
}

// DeletePage removes a page, its direct tags, and optional managed attachments.
func (s *Service) DeletePage(ctx context.Context, id int64, opts DeleteOptions) error {
	if err := validatePositiveID(id); err != nil {
		return err
	}

	var (
		tagOnCommit func()
		attOnCommit func()
	)
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, txErr := s.repo.getPageByID(ctx, tx, id); txErr != nil {
			return txErr
		}
		var txErr error
		tagOnCommit, txErr = s.tags.DeleteEntityTagsTx(ctx, tx, tag.EntityPage, id)
		if txErr != nil {
			return txErr
		}
		if s.attachments != nil {
			attOnCommit, txErr = s.attachments.DeleteByOwnerTx(ctx, tx, string(tag.EntityPage), id, opts.DeleteAttachments)
			if txErr != nil {
				return txErr
			}
		}
		return s.repo.deletePage(ctx, tx, id)
	})
	if err != nil {
		return err
	}

	if tagOnCommit != nil {
		tagOnCommit()
	}
	s.tags.UnregisterPage(id)
	if attOnCommit != nil {
		attOnCommit()
	}
	return nil
}

// ListSitePages returns a compact, sorted, status-filtered, and paginated list of pages
// belonging to a single site.
func (s *Service) ListSitePages(ctx context.Context, in ListPagesInput) (PageListResult, error) {
	if err := validatePositiveID(in.SiteID); err != nil {
		return PageListResult{}, err
	}
	sortBy, err := normalizeSortOrder(in.SortBy)
	if err != nil {
		return PageListResult{}, err
	}
	statuses, err := normalizeStatuses(in.Statuses)
	if err != nil {
		return PageListResult{}, err
	}

	if _, err := s.repo.getSiteByID(ctx, s.db.SQL(), in.SiteID); err != nil {
		return PageListResult{}, err
	}

	pages, total, err := s.repo.listPagesBySite(ctx, s.db.SQL(), in.SiteID, statuses, sortBy, in.Limit, in.Offset)
	if err != nil {
		return PageListResult{}, err
	}
	if len(pages) == 0 {
		return PageListResult{Items: []PageSummary{}, Total: total}, nil
	}

	pageIDs := make([]int64, len(pages))
	for i, p := range pages {
		pageIDs[i] = p.ID
	}
	tagsByPage := s.tags.GetPageTagsBatch(pageIDs)

	items := make([]PageSummary, len(pages))
	for i, p := range pages {
		items[i] = PageSummary{
			Page:    p,
			OwnTags: nonNilTags(tagsByPage[p.ID].Own),
		}
	}
	return PageListResult{Items: items, Total: total}, nil
}

// CheckDuplicateURL normalizes rawURL and checks whether matching pages or a parent
// site already exist in the database.
func (s *Service) CheckDuplicateURL(ctx context.Context, rawURL string) (DuplicateCheckResult, error) {
	parsed, err := NormalizeURL(rawURL)
	if err != nil {
		return DuplicateCheckResult{}, err
	}

	site, found, err := s.repo.getSiteByDomain(ctx, s.db.SQL(), parsed.Domain)
	if err != nil {
		return DuplicateCheckResult{}, err
	}
	pages, err := s.repo.findPagesByURL(ctx, s.db.SQL(), parsed.NormalizedURL)
	if err != nil {
		return DuplicateCheckResult{}, err
	}

	res := DuplicateCheckResult{
		NormalizedURL: parsed.NormalizedURL,
		Domain:        parsed.Domain,
		HasDuplicate:  len(pages) > 0,
		ExistingPages: pages,
	}
	if found {
		res.ExistingSite = &site
	}
	return res, nil
}

// --- Page Helpers ---

func (s *Service) buildPageDetail(_ context.Context, page Page, site Site, attCount int) (PageDetail, error) {
	entityTags, err := s.tags.GetEntityTags(tag.EntityPage, page.ID)
	if err != nil {
		return PageDetail{}, fmt.Errorf("read tags for page id=%d: %w", page.ID, err)
	}
	return PageDetail{
		PageSummary: PageSummary{
			Page:    page,
			OwnTags: nonNilTags(entityTags.Own),
		},
		Site:            site.Ref(),
		InheritedTags:   nonNilTags(entityTags.Inherited),
		AttachmentCount: attCount,
	}, nil
}

func normalizePageStatus(raw, fallback PageStatus) (PageStatus, error) {
	if raw == "" {
		return fallback, nil
	}
	if !raw.Valid() {
		return "", fmt.Errorf("%w: %q", ErrInvalidStatus, raw)
	}
	return raw, nil
}

func normalizeStatuses(raw []PageStatus) ([]PageStatus, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := make(map[PageStatus]struct{}, len(raw))
	out := make([]PageStatus, 0, len(raw))
	for _, st := range raw {
		if !st.Valid() {
			return nil, fmt.Errorf("%w: %q", ErrInvalidStatus, st)
		}
		if _, dup := seen[st]; dup {
			continue
		}
		seen[st] = struct{}{}
		out = append(out, st)
	}
	return out, nil
}
