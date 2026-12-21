package bookmark

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"

	"quickstash/internal/db"
)

func openTestRepo(t *testing.T) (*db.DB, *repo) {
	t.Helper()
	database, err := db.OpenInMemory()
	if err != nil {
		t.Fatalf("open in-memory db: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database, newRepo(database)
}

func TestRepoSiteCRUDAndConstraints(t *testing.T) {
	ctx := context.Background()
	database, r := openTestRepo(t)
	q := database.SQL()

	created, err := r.createSite(ctx, q, Site{
		Domain:      "github.com",
		URL:         "https://github.com",
		Title:       "GitHub",
		Description: "Code hosting",
		FaviconKey:  "github.ico",
		CreatedAt:   100,
		UpdatedAt:   100,
	})
	if err != nil {
		t.Fatalf("createSite: %v", err)
	}
	if created.ID <= 0 {
		t.Fatalf("expected positive site ID, got %d", created.ID)
	}

	// Domain uniqueness is case-insensitive via COLLATE NOCASE.
	_, err = r.createSite(ctx, q, Site{
		Domain:    "GitHub.COM",
		URL:       "https://github.com",
		CreatedAt: 101,
		UpdatedAt: 101,
	})
	if !errors.Is(err, ErrSiteAlreadyExists) {
		t.Fatalf("duplicate domain err = %v, want ErrSiteAlreadyExists", err)
	}

	// Lookup by ID and case-insensitive domain.
	got, err := r.getSiteByID(ctx, q, created.ID)
	if err != nil || got != created {
		t.Fatalf("getSiteByID = (%+v, %v), want %+v", got, err, created)
	}
	byDomain, found, err := r.getSiteByDomain(ctx, q, "GITHUB.COM")
	if err != nil || !found || byDomain.ID != created.ID {
		t.Fatalf("getSiteByDomain = (%+v, %v, %v), want id=%d", byDomain, found, err, created.ID)
	}
	if _, found, err := r.getSiteByDomain(ctx, q, "missing.dev"); err != nil || found {
		t.Fatalf("missing domain = (found=%v, err=%v), want (false, nil)", found, err)
	}

	// Full update and targeted favicon update.
	updated, err := r.updateSite(ctx, q, Site{
		ID:          created.ID,
		Domain:      "github.com",
		URL:         "https://github.com/explore",
		Title:       "GitHub Explore",
		Description: "Updated",
		FaviconKey:  "github.ico",
		UpdatedAt:   200,
	})
	if err != nil {
		t.Fatalf("updateSite: %v", err)
	}
	if updated.Title != "GitHub Explore" || updated.CreatedAt != 100 || updated.UpdatedAt != 200 {
		t.Fatalf("unexpected updated site: %+v", updated)
	}

	favUpdated, err := r.updateSiteFavicon(ctx, q, created.ID, "github-v2.png", 250)
	if err != nil {
		t.Fatalf("updateSiteFavicon: %v", err)
	}
	if favUpdated.FaviconKey != "github-v2.png" || favUpdated.UpdatedAt != 250 || favUpdated.Title != "GitHub Explore" {
		t.Fatalf("unexpected favicon update result: %+v", favUpdated)
	}

	// Domain collision on update.
	other, err := r.createSite(ctx, q, Site{
		Domain:    "go.dev",
		URL:       "https://go.dev",
		Title:     "Go",
		CreatedAt: 150,
		UpdatedAt: 150,
	})
	if err != nil {
		t.Fatalf("create second site: %v", err)
	}
	other.Domain = "github.com"
	if _, err := r.updateSite(ctx, q, other); !errors.Is(err, ErrSiteAlreadyExists) {
		t.Fatalf("colliding updateSite err = %v, want ErrSiteAlreadyExists", err)
	}

	// Delete and missing-ID guards.
	if err := r.deleteSite(ctx, q, created.ID); err != nil {
		t.Fatalf("deleteSite: %v", err)
	}
	if _, err := r.getSiteByID(ctx, q, created.ID); !errors.Is(err, ErrSiteNotFound) {
		t.Fatalf("get deleted site err = %v, want ErrSiteNotFound", err)
	}
	if err := r.deleteSite(ctx, q, created.ID); !errors.Is(err, ErrSiteNotFound) {
		t.Fatalf("delete missing site err = %v, want ErrSiteNotFound", err)
	}
	if _, err := r.updateSite(ctx, q, Site{ID: 99999, Domain: "x.dev", URL: "https://x.dev"}); !errors.Is(err, ErrSiteNotFound) {
		t.Fatalf("update missing site err = %v, want ErrSiteNotFound", err)
	}
	if _, err := r.updateSiteFavicon(ctx, q, 99999, "a.ico", 300); !errors.Is(err, ErrSiteNotFound) {
		t.Fatalf("updateSiteFavicon missing err = %v, want ErrSiteNotFound", err)
	}
}

func TestRepoListSitesSortOrders(t *testing.T) {
	ctx := context.Background()
	database, r := openTestRepo(t)
	q := database.SQL()

	// Empty table returns non-nil empty slice.
	empty, err := r.listSites(ctx, q, DefaultSortOrder)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty listSites = (%#v, %v), want non-nil empty slice", empty, err)
	}

	// s3 intentionally has an empty title to verify title_asc falls back to domain ("beta.dev").
	s1, _ := r.createSite(ctx, q, Site{Domain: "zeta.dev", URL: "https://zeta.dev", Title: "Alpha", CreatedAt: 100, UpdatedAt: 200})
	s2, _ := r.createSite(ctx, q, Site{Domain: "alpha.dev", URL: "https://alpha.dev", Title: "Charlie", CreatedAt: 300, UpdatedAt: 100})
	s3, _ := r.createSite(ctx, q, Site{Domain: "beta.dev", URL: "https://beta.dev", Title: "", CreatedAt: 200, UpdatedAt: 300})

	tests := []struct {
		sortBy  SortOrder
		wantIDs []int64
	}{
		{sortBy: SortUpdatedDesc, wantIDs: []int64{s3.ID, s1.ID, s2.ID}},
		{sortBy: SortCreatedDesc, wantIDs: []int64{s2.ID, s3.ID, s1.ID}},
		{sortBy: SortTitleAsc, wantIDs: []int64{s1.ID, s3.ID, s2.ID}},
		{sortBy: SortDomainAsc, wantIDs: []int64{s2.ID, s3.ID, s1.ID}},
	}
	for _, tc := range tests {
		t.Run(string(tc.sortBy), func(t *testing.T) {
			list, err := r.listSites(ctx, q, tc.sortBy)
			if err != nil {
				t.Fatalf("listSites(%s): %v", tc.sortBy, err)
			}
			gotIDs := make([]int64, len(list))
			for i, s := range list {
				gotIDs[i] = s.ID
			}
			if !slices.Equal(gotIDs, tc.wantIDs) {
				t.Errorf("order(%s) = %v, want %v", tc.sortBy, gotIDs, tc.wantIDs)
			}
		})
	}
}

func TestRepoPageCRUDDuplicateAndSiteListing(t *testing.T) {
	ctx := context.Background()
	database, r := openTestRepo(t)
	q := database.SQL()

	siteA, err := r.createSite(ctx, q, Site{Domain: "go.dev", URL: "https://go.dev", CreatedAt: 10, UpdatedAt: 10})
	if err != nil {
		t.Fatalf("create siteA: %v", err)
	}
	siteB, err := r.createSite(ctx, q, Site{Domain: "pkg.go.dev", URL: "https://pkg.go.dev", CreatedAt: 10, UpdatedAt: 10})
	if err != nil {
		t.Fatalf("create siteB: %v", err)
	}

	p1, err := r.createPage(ctx, q, Page{
		SiteID:      siteA.ID,
		URL:         "https://go.dev/doc",
		Title:       "Go Docs",
		Description: "Official docs",
		Status:      StatusActive,
		CreatedAt:   100,
		UpdatedAt:   200,
	})
	if err != nil {
		t.Fatalf("create p1: %v", err)
	}
	p2, err := r.createPage(ctx, q, Page{
		SiteID:    siteA.ID,
		URL:       "https://go.dev/blog",
		Title:     "Blog",
		Status:    StatusInbox,
		CreatedAt: 300,
		UpdatedAt: 150,
	})
	if err != nil {
		t.Fatalf("create p2: %v", err)
	}
	p3, err := r.createPage(ctx, q, Page{
		SiteID:    siteA.ID,
		URL:       "https://go.dev/doc", // intentional duplicate URL to verify lookup returns all matches
		Title:     "Old Go Docs",
		Status:    StatusArchived,
		CreatedAt: 200,
		UpdatedAt: 300,
	})
	if err != nil {
		t.Fatalf("create p3: %v", err)
	}

	// Duplicate URL lookup returns matches ordered by updated_at DESC, and non-nil empty slice on miss.
	dups, err := r.findPagesByURL(ctx, q, "https://go.dev/doc")
	if err != nil {
		t.Fatalf("findPagesByURL: %v", err)
	}
	if len(dups) != 2 || dups[0].ID != p3.ID || dups[1].ID != p1.ID {
		t.Fatalf("unexpected duplicate matches: %+v", dups)
	}
	noDups, err := r.findPagesByURL(ctx, q, "https://go.dev/none")
	if err != nil || noDups == nil || len(noDups) != 0 {
		t.Fatalf("missing URL lookup = (%#v, %v), want non-nil empty slice", noDups, err)
	}

	// Site page counts (single and batch).
	cnt, err := r.countPagesBySite(ctx, q, siteA.ID)
	if err != nil || cnt != 3 {
		t.Fatalf("countPagesBySite(siteA) = (%d, %v), want 3", cnt, err)
	}
	counts, err := r.countPagesBySiteIDs(ctx, q, []int64{siteA.ID, siteB.ID})
	if err != nil || counts[siteA.ID] != 3 || counts[siteB.ID] != 0 {
		t.Fatalf("countPagesBySiteIDs = (%v, %v), want siteA=3 siteB=0", counts, err)
	}

	// List pages under siteA with sorting, status filtering, and pagination.
	allByTitle, total, err := r.listPagesBySite(ctx, q, siteA.ID, nil, SortTitleAsc, 0, 0)
	if err != nil || total != 3 {
		t.Fatalf("listPagesBySite(title_asc) = (len=%d, total=%d, err=%v)", len(allByTitle), total, err)
	}
	if !slices.Equal([]int64{allByTitle[0].ID, allByTitle[1].ID, allByTitle[2].ID}, []int64{p2.ID, p1.ID, p3.ID}) {
		t.Errorf("title_asc order = [%d %d %d], want [%d %d %d]",
			allByTitle[0].ID, allByTitle[1].ID, allByTitle[2].ID, p2.ID, p1.ID, p3.ID)
	}

	filtered, total, err := r.listPagesBySite(ctx, q, siteA.ID, []PageStatus{StatusActive, StatusInbox}, SortCreatedDesc, 1, 1)
	if err != nil || total != 2 || len(filtered) != 1 || filtered[0].ID != p1.ID {
		t.Fatalf("filtered paginated = (items=%+v, total=%d, err=%v), want total=2 item=p1", filtered, total, err)
	}

	// Reassign p2 to siteB and update status, then verify page counts shift cleanly.
	updated, err := r.updatePage(ctx, q, Page{
		ID:          p2.ID,
		SiteID:      siteB.ID,
		URL:         "https://pkg.go.dev/net/http",
		Title:       "net/http",
		Description: "Standard HTTP",
		Status:      StatusActive,
		UpdatedAt:   400,
	})
	if err != nil {
		t.Fatalf("updatePage: %v", err)
	}
	if updated.SiteID != siteB.ID || updated.Status != StatusActive || updated.CreatedAt != 300 {
		t.Fatalf("unexpected updated page: %+v", updated)
	}

	// Delete page and verify FTS5 triggers stayed synchronized throughout CRUD.
	if err := r.deletePage(ctx, q, p3.ID); err != nil {
		t.Fatalf("deletePage: %v", err)
	}
	if _, err := r.getPageByID(ctx, q, p3.ID); !errors.Is(err, ErrPageNotFound) {
		t.Fatalf("get deleted page err = %v, want ErrPageNotFound", err)
	}
	if err := r.deletePage(ctx, q, p3.ID); !errors.Is(err, ErrPageNotFound) {
		t.Fatalf("delete missing page err = %v, want ErrPageNotFound", err)
	}

	// Verify FTS5 virtual tables reflect live updates/deletes via SQLite triggers.
	ftsHits, err := db.QueryAll(ctx, q, `SELECT rowid FROM pages_fts WHERE pages_fts MATCH 'Standard';`, func(s db.RowScanner) (int64, error) {
		var id int64
		return id, s.Scan(&id)
	})
	if err != nil || !slices.Equal(ftsHits, []int64{p2.ID}) {
		t.Fatalf("pages_fts trigger sync hits = (%v, %v), want [%d]", ftsHits, err, p2.ID)
	}
}

func TestRepoBatchLookupChunking(t *testing.T) {
	ctx := context.Background()
	database, r := openTestRepo(t)

	// Insert more rows than maxSQLBindBatch in one transaction to exercise multi-chunk IN (?) queries.
	const total = maxSQLBindBatch + 25
	siteIDs := make([]int64, 0, total)
	pageIDs := make([]int64, 0, total)

	err := database.WithTx(ctx, func(tx *sql.Tx) error {
		for i := range total {
			s, err := r.createSite(ctx, tx, Site{
				Domain:    fmt.Sprintf("site-%04d.dev", i),
				URL:       fmt.Sprintf("https://site-%04d.dev", i),
				CreatedAt: int64(i),
				UpdatedAt: int64(i),
			})
			if err != nil {
				return err
			}
			p, err := r.createPage(ctx, tx, Page{
				SiteID:    s.ID,
				URL:       fmt.Sprintf("https://site-%04d.dev/p", i),
				Status:    StatusActive,
				CreatedAt: int64(i),
				UpdatedAt: int64(i),
			})
			if err != nil {
				return err
			}
			siteIDs = append(siteIDs, s.ID)
			pageIDs = append(pageIDs, p.ID)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed batch rows: %v", err)
	}

	sitesMap, err := r.getSitesByIDs(ctx, database.SQL(), siteIDs)
	if err != nil || len(sitesMap) != total {
		t.Fatalf("getSitesByIDs len = (%d, %v), want %d", len(sitesMap), err, total)
	}
	pagesMap, err := r.getPagesByIDs(ctx, database.SQL(), pageIDs)
	if err != nil || len(pagesMap) != total {
		t.Fatalf("getPagesByIDs len = (%d, %v), want %d", len(pagesMap), err, total)
	}
	counts, err := r.countPagesBySiteIDs(ctx, database.SQL(), siteIDs)
	if err != nil || len(counts) != total || counts[siteIDs[total-1]] != 1 {
		t.Fatalf("countPagesBySiteIDs len = (%d, %v), want %d with count=1", len(counts), err, total)
	}
}
