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

func TestRepoCRUDConstraintsAndCounts(t *testing.T) {
	ctx := context.Background()
	database, r := openTestRepo(t)
	q := database.SQL()

	site, err := r.create(ctx, q, Bookmark{
		Domain:      "github.com",
		URL:         "https://github.com",
		Title:       "GitHub",
		Description: "Code hosting",
		FaviconKey:  "github.ico",
		Status:      StatusActive,
		CreatedAt:   100,
		UpdatedAt:   100,
	})
	if err != nil {
		t.Fatalf("create site root: %v", err)
	}
	if site.ID <= 0 || !site.IsSite() {
		t.Fatalf("unexpected site root: %+v", site)
	}

	// Partial unique index rejects duplicate site root domains (case-insensitive).
	_, err = r.create(ctx, q, Bookmark{
		Domain:    "GITHUB.COM",
		URL:       "https://github.com",
		Status:    StatusActive,
		CreatedAt: 101,
		UpdatedAt: 101,
	})
	if !errors.Is(err, ErrSiteAlreadyExists) {
		t.Fatalf("duplicate site root err = %v, want ErrSiteAlreadyExists", err)
	}

	// Lookup by ID and case-insensitive domain.
	got, err := r.getByID(ctx, q, site.ID)
	if err != nil || got != site {
		t.Fatalf("getByID = (%+v, %v), want %+v", got, err, site)
	}
	byDomain, found, err := r.getSiteByDomain(ctx, q, "GitHub.com")
	if err != nil || !found || byDomain.ID != site.ID {
		t.Fatalf("getSiteByDomain = (%+v, %v, %v), want id=%d", byDomain, found, err, site.ID)
	}

	// Child pages sharing the same domain are allowed under the site root.
	p1, err := r.create(ctx, q, Bookmark{
		ParentID:  site.ID,
		Domain:    "github.com",
		URL:       "https://github.com/egoist/mygo",
		Title:     "MyGo",
		Status:    StatusInbox,
		CreatedAt: 110,
		UpdatedAt: 110,
	})
	if err != nil {
		t.Fatalf("create child p1: %v", err)
	}
	p2, err := r.create(ctx, q, Bookmark{
		ParentID:  site.ID,
		Domain:    "github.com",
		URL:       "https://github.com/egoist/mygo",
		Title:     "MyGo Old",
		Status:    StatusArchived,
		CreatedAt: 120,
		UpdatedAt: 130,
	})
	if err != nil {
		t.Fatalf("create child p2: %v", err)
	}

	// Duplicate URL lookup returns all matches ordered by updated_at DESC, and non-nil empty on miss.
	dups, err := r.findByURL(ctx, q, "https://github.com/egoist/mygo")
	if err != nil || len(dups) != 2 || dups[0].ID != p2.ID || dups[1].ID != p1.ID {
		t.Fatalf("findByURL = (%+v, %v), want [p2 p1]", dups, err)
	}
	if miss, err := r.findByURL(ctx, q, "https://github.com/none"); err != nil || miss == nil || len(miss) != 0 {
		t.Fatalf("findByURL miss = (%#v, %v), want non-nil empty slice", miss, err)
	}

	// Status counts across the unified bookmarks table.
	counts, err := r.countByStatus(ctx, q)
	if err != nil || counts != (StatusCounts{Inbox: 1, Active: 1, Archived: 1, Total: 3}) {
		t.Fatalf("countByStatus = (%+v, %v), want 1/1/1/3", counts, err)
	}

	// Update + targeted favicon update.
	updated, err := r.updateFavicon(ctx, q, site.ID, "github-v2.png", 200)
	if err != nil || updated.FaviconKey != "github-v2.png" || updated.UpdatedAt != 200 {
		t.Fatalf("updateFavicon = (%+v, %v)", updated, err)
	}

	// Delete child and verify missing-ID guards.
	if err := r.delete(ctx, q, p2.ID); err != nil {
		t.Fatalf("delete p2: %v", err)
	}
	if _, err := r.getByID(ctx, q, p2.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get deleted p2 err = %v, want ErrNotFound", err)
	}
	if err := r.delete(ctx, q, p2.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing p2 err = %v, want ErrNotFound", err)
	}
	if _, err := r.update(ctx, q, Bookmark{ID: 99999, Domain: "x.dev", URL: "https://x.dev", Status: StatusActive}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing err = %v, want ErrNotFound", err)
	}
}

func TestRepoListSitesAndChildrenSortingPagination(t *testing.T) {
	ctx := context.Background()
	database, r := openTestRepo(t)
	q := database.SQL()

	empty, err := r.listSites(ctx, q, nil, DefaultSortOrder)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty listSites = (%#v, %v), want non-nil empty slice", empty, err)
	}

	// s3 intentionally has an empty title to verify title_asc falls back to domain ("beta.dev").
	s1, _ := r.create(ctx, q, Bookmark{Domain: "zeta.dev", URL: "https://zeta.dev", Title: "Alpha", Status: StatusActive, CreatedAt: 100, UpdatedAt: 200})
	s2, _ := r.create(ctx, q, Bookmark{Domain: "alpha.dev", URL: "https://alpha.dev", Title: "Charlie", Status: StatusArchived, CreatedAt: 300, UpdatedAt: 100})
	s3, _ := r.create(ctx, q, Bookmark{Domain: "beta.dev", URL: "https://beta.dev", Title: "", Status: StatusActive, CreatedAt: 200, UpdatedAt: 300})

	for _, tc := range []struct {
		sortBy  SortOrder
		wantIDs []int64
	}{
		{SortUpdatedDesc, []int64{s3.ID, s1.ID, s2.ID}},
		{SortCreatedDesc, []int64{s2.ID, s3.ID, s1.ID}},
		{SortTitleAsc, []int64{s1.ID, s3.ID, s2.ID}},
		{SortDomainAsc, []int64{s2.ID, s3.ID, s1.ID}},
	} {
		list, err := r.listSites(ctx, q, nil, tc.sortBy)
		if err != nil {
			t.Fatalf("listSites(%s): %v", tc.sortBy, err)
		}
		gotIDs := make([]int64, len(list))
		for i, s := range list {
			gotIDs[i] = s.ID
		}
		if !slices.Equal(gotIDs, tc.wantIDs) {
			t.Errorf("listSites(%s) = %v, want %v", tc.sortBy, gotIDs, tc.wantIDs)
		}
	}

	// Status filter on site roots.
	activeSites, err := r.listSites(ctx, q, []Status{StatusActive}, SortDomainAsc)
	if err != nil || len(activeSites) != 2 || activeSites[0].ID != s3.ID || activeSites[1].ID != s1.ID {
		t.Fatalf("active listSites = (%+v, %v), want [s3 s1]", activeSites, err)
	}

	// Child listing with status filtering, sorting, and pagination.
	c1, _ := r.create(ctx, q, Bookmark{ParentID: s1.ID, Domain: s1.Domain, URL: "https://zeta.dev/b", Title: "Beta", Status: StatusActive, CreatedAt: 100, UpdatedAt: 200})
	c2, _ := r.create(ctx, q, Bookmark{ParentID: s1.ID, Domain: s1.Domain, URL: "https://zeta.dev/a", Title: "Alpha", Status: StatusInbox, CreatedAt: 300, UpdatedAt: 150})
	_, _ = r.create(ctx, q, Bookmark{ParentID: s1.ID, Domain: s1.Domain, URL: "https://zeta.dev/c", Title: "Gamma", Status: StatusArchived, CreatedAt: 200, UpdatedAt: 300})

	items, total, err := r.listChildren(ctx, q, s1.ID, []Status{StatusActive, StatusInbox}, SortTitleAsc, 1, 1)
	if err != nil || total != 2 || len(items) != 1 || items[0].ID != c1.ID {
		t.Fatalf("listChildren filtered/paginated = (items=%+v, total=%d, err=%v), want total=2 item=c1", items, total, err)
	}

	byCreated, total, err := r.listChildren(ctx, q, s1.ID, []Status{StatusActive, StatusInbox}, SortCreatedDesc, 0, 0)
	if err != nil || total != 2 || byCreated[0].ID != c2.ID || byCreated[1].ID != c1.ID {
		t.Fatalf("listChildren created_desc = (%+v, total=%d, err=%v), want [c2 c1]", byCreated, total, err)
	}
}

func TestRepoBatchLookupChunking(t *testing.T) {
	ctx := context.Background()
	database, r := openTestRepo(t)

	// Insert more rows than maxSQLBindBatch to exercise multi-chunk IN (?) queries.
	const totalSites = maxSQLBindBatch + 25
	siteIDs := make([]int64, 0, totalSites)
	allIDs := make([]int64, 0, totalSites*2)

	err := database.WithTx(ctx, func(tx *sql.Tx) error {
		for i := range totalSites {
			s, err := r.create(ctx, tx, Bookmark{
				Domain:    fmt.Sprintf("site-%04d.dev", i),
				URL:       fmt.Sprintf("https://site-%04d.dev", i),
				Status:    StatusActive,
				CreatedAt: int64(i),
				UpdatedAt: int64(i),
			})
			if err != nil {
				return err
			}
			c, err := r.create(ctx, tx, Bookmark{
				ParentID:  s.ID,
				Domain:    s.Domain,
				URL:       fmt.Sprintf("https://site-%04d.dev/p", i),
				Status:    StatusActive,
				CreatedAt: int64(i),
				UpdatedAt: int64(i),
			})
			if err != nil {
				return err
			}
			siteIDs = append(siteIDs, s.ID)
			allIDs = append(allIDs, s.ID, c.ID)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed batch rows: %v", err)
	}

	loaded, err := r.getByIDs(ctx, database.SQL(), allIDs)
	if err != nil || len(loaded) != totalSites*2 {
		t.Fatalf("getByIDs len = (%d, %v), want %d", len(loaded), err, totalSites*2)
	}
	counts, err := r.countChildrenByParentIDs(ctx, database.SQL(), siteIDs)
	if err != nil || len(counts) != totalSites || counts[siteIDs[totalSites-1]] != 1 {
		t.Fatalf("countChildrenByParentIDs len = (%d, %v), want %d with count=1", len(counts), err, totalSites)
	}
}
