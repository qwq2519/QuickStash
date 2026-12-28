package bookmark

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"

	"quickstash/internal/db"
	"quickstash/internal/tag"
)

func TestServiceSearch_PeerTextFallbackAndSpecialChars(t *testing.T) {
	ctx := context.Background()
	att := &stubAttachmentHook{counts: map[int64]int{}}
	svc, _, _ := newTestService(t, ServiceOptions{Attachments: att})

	goSite, err := svc.CreateBookmark(ctx, CreateBookmarkInput{
		URL:         "https://go.dev",
		Title:       "Go Official",
		Description: "Go language portal",
		Tags:        []string{"dev::go"},
	})
	if err != nil {
		t.Fatalf("CreateBookmark go.dev: %v", err)
	}
	goPage, err := svc.CreateBookmark(ctx, CreateBookmarkInput{
		URL:         "https://go.dev/doc/effective_go",
		Title:       "Effective Go Guide",
		Description: "Concurrency & 100% pure_go tips",
		Tags:        []string{"guide"},
	})
	if err != nil {
		t.Fatalf("CreateBookmark goPage: %v", err)
	}
	catPage, err := svc.CreateBookmark(ctx, CreateBookmarkInput{
		URL:         "https://memes.example.com/cat/1",
		Title:       "橘猫摊手表情包",
		Description: "QuickStash 可爱猫猫合集",
		Tags:        []string{"表情包::猫猫"},
	})
	if err != nil {
		t.Fatalf("CreateBookmark catPage: %v", err)
	}

	att.counts[goSite.ID] = 1
	att.counts[goPage.ID] = 2

	// 1. Empty query returns all sites & pages as peers, sorted by updated_desc by default,
	// with full detail hydration (Parent, ChildCount, OwnTags, InheritedTags, AttachmentCount).
	all, err := svc.Search(ctx, SearchInput{})
	if err != nil {
		t.Fatalf("Search all: %v", err)
	}
	if all.Total != 4 || len(all.Items) != 4 {
		t.Fatalf("Search all = (len=%d, total=%d), want 4/4", len(all.Items), all.Total)
	}
	byID := make(map[int64]BookmarkDetail, len(all.Items))
	for _, item := range all.Items {
		byID[item.ID] = item
	}
	if byID[goSite.ID].ChildCount != 1 || byID[goSite.ID].AttachmentCount != 1 || byID[goSite.ID].Parent != nil {
		t.Errorf("goSite hydration mismatch: %+v", byID[goSite.ID])
	}
	if byID[goPage.ID].Parent == nil || byID[goPage.ID].Parent.ID != goSite.ID ||
		len(byID[goPage.ID].OwnTags) != 1 || len(byID[goPage.ID].InheritedTags) != 1 ||
		byID[goPage.ID].AttachmentCount != 2 {
		t.Errorf("goPage hydration mismatch: %+v", byID[goPage.ID])
	}

	// 2. FTS5 >=3 char Chinese & English matching.
	cnFTS, err := svc.Search(ctx, SearchInput{Query: "表情包"})
	if err != nil || cnFTS.Total != 1 || cnFTS.Items[0].ID != catPage.ID {
		t.Fatalf("FTS Chinese = (%+v, %v), want [catPage]", cnFTS, err)
	}

	// 3. 1-2 rune short-term LIKE fallback (Chinese 1-char "猫", 2-char "表情", English 2-char "Go").
	shortCN, err := svc.Search(ctx, SearchInput{Query: "猫"})
	if err != nil || shortCN.Total != 1 || shortCN.Items[0].ID != catPage.ID {
		t.Fatalf("short LIKE '猫' = (%+v, %v), want [catPage]", shortCN, err)
	}
	shortEN, err := svc.Search(ctx, SearchInput{Query: "Go"})
	if err != nil || shortEN.Total != 2 {
		t.Fatalf("short LIKE 'Go' = (total=%d, err=%v), want 2 (goSite + goPage)", shortEN.Total, err)
	}

	// 4. Mixed long FTS5 term + short LIKE term intersect cleanly.
	mixed, err := svc.Search(ctx, SearchInput{Query: "猫 QuickStash"})
	if err != nil || mixed.Total != 1 || mixed.Items[0].ID != catPage.ID {
		t.Fatalf("mixed query = (%+v, %v), want [catPage]", mixed, err)
	}

	// 5. Special FTS5 and LIKE metacharacters must never cause SQL errors or wildcard leaks.
	percentHit, err := svc.Search(ctx, SearchInput{Query: "100%"})
	if err != nil || percentHit.Total != 1 || percentHit.Items[0].ID != goPage.ID {
		t.Fatalf("literal '100%%' = (%+v, %v), want [goPage]", percentHit, err)
	}
	underscoreHit, err := svc.Search(ctx, SearchInput{Query: "pure_go"})
	if err != nil || underscoreHit.Total != 1 || underscoreHit.Items[0].ID != goPage.ID {
		t.Fatalf("literal 'pure_go' = (%+v, %v), want [goPage]", underscoreHit, err)
	}
	// Short single '%' must be escaped so it does not match every row.
	singlePercent, err := svc.Search(ctx, SearchInput{Query: "%"})
	if err != nil || singlePercent.Total != 1 || singlePercent.Items[0].ID != goPage.ID {
		t.Fatalf("escaped short '%%' = (total=%d, err=%v), want only goPage", singlePercent.Total, err)
	}
	for _, tricky := range []string{`foo-bar`, `dev:go*`, `"quoted"`, `go OR NOT`, `a\b`} {
		if res, err := svc.Search(ctx, SearchInput{Query: tricky}); err != nil || res.Items == nil {
			t.Fatalf("tricky query %q failed: (%+v, %v)", tricky, res, err)
		}
	}
}

func TestServiceSearch_MultiTagInheritanceParentScopeAndPagination(t *testing.T) {
	ctx := context.Background()
	svc, tagSvc, _ := newTestService(t, ServiceOptions{})

	site, err := svc.CreateBookmark(ctx, CreateBookmarkInput{
		URL:   "https://github.com",
		Title: "GitHub",
		Tags:  []string{"code"},
	})
	if err != nil {
		t.Fatalf("CreateBookmark site: %v", err)
	}
	p1, err := svc.CreateBookmark(ctx, CreateBookmarkInput{
		URL:   "https://github.com/egoist/mygo",
		Title: "MyGo Framework",
		Tags:  []string{"go", "desktop"},
	})
	if err != nil {
		t.Fatalf("CreateBookmark p1: %v", err)
	}
	p2, err := svc.CreateBookmark(ctx, CreateBookmarkInput{
		URL:   "https://github.com/golang/go",
		Title: "Go Compiler",
		Tags:  []string{"go", "nsfw_demo"},
	})
	if err != nil {
		t.Fatalf("CreateBookmark p2: %v", err)
	}
	p3, err := svc.CreateBookmark(ctx, CreateBookmarkInput{
		URL:   "https://github.com/vitejs/vite",
		Title: "Vite Tool",
		Tags:  []string{"frontend"},
	})
	if err != nil {
		t.Fatalf("CreateBookmark p3: %v", err)
	}

	tagIDByName := make(map[string]int64)
	for _, info := range tagSvc.ListTags() {
		tagIDByName[info.Name] = info.ID
	}

	// Child p1 matches AND [code (inherited), go (own)] + NOT [nsfw_demo]; p2 is excluded.
	res, err := svc.Search(ctx, SearchInput{
		TagFilter: tag.Filter{
			All:     []int64{tagIDByName["code"], tagIDByName["go"]},
			Exclude: []int64{tagIDByName["nsfw_demo"]},
		},
	})
	if err != nil || res.Total != 1 || len(res.Items) != 1 || res.Items[0].ID != p1.ID {
		t.Fatalf("inherited AND+NOT search = (%+v, %v), want [p1]", res, err)
	}

	// Contradictory tag filter short-circuits cleanly with non-nil empty Items.
	impossible, err := svc.Search(ctx, SearchInput{
		TagFilter: tag.Filter{
			All:     []int64{tagIDByName["code"]},
			Exclude: []int64{tagIDByName["code"]},
		},
	})
	if err != nil || impossible.Total != 0 || impossible.Items == nil || len(impossible.Items) != 0 {
		t.Fatalf("impossible tag search = (%#v, %v), want empty non-nil", impossible, err)
	}

	// ParentID scoping restricts search strictly to child pages of site, with sorting + optional pagination.
	allScoped, err := svc.Search(ctx, SearchInput{
		ParentID: site.ID,
		SortBy:   SortTitleAsc,
	})
	// Sorted children by title_asc: p2 ("Go Compiler"), p1 ("MyGo Framework"), p3 ("Vite Tool").
	if err != nil || allScoped.Total != 3 || !slices.Equal([]int64{allScoped.Items[0].ID, allScoped.Items[1].ID, allScoped.Items[2].ID}, []int64{p2.ID, p1.ID, p3.ID}) {
		t.Fatalf("allScoped title_asc = (%+v, %v), want [p2 p1 p3]", allScoped, err)
	}

	scoped, err := svc.Search(ctx, SearchInput{
		ParentID: site.ID,
		SortBy:   SortTitleAsc,
		Limit:    2,
		Offset:   1,
	})
	if err != nil || scoped.Total != 3 || len(scoped.Items) != 2 {
		t.Fatalf("scoped paginated = (len=%d, total=%d, err=%v), want 2/3", len(scoped.Items), scoped.Total, err)
	}
	if !slices.Equal([]int64{scoped.Items[0].ID, scoped.Items[1].ID}, []int64{p1.ID, p3.ID}) {
		t.Errorf("scoped order = [%d %d], want [%d %d]", scoped.Items[0].ID, scoped.Items[1].ID, p1.ID, p3.ID)
	}

	// Invalid input guards.
	if _, err := svc.Search(ctx, SearchInput{ParentID: -1}); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("negative ParentID err = %v, want ErrInvalidID", err)
	}
	if _, err := svc.Search(ctx, SearchInput{SortBy: "invalid"}); !errors.Is(err, ErrInvalidSort) {
		t.Fatalf("invalid SortBy err = %v, want ErrInvalidSort", err)
	}
}

func TestServiceSearch_LargeTagMatchSetIntersection(t *testing.T) {
	ctx := context.Background()
	svc, tagSvc, database := newTestService(t, ServiceOptions{})

	// Seed > db.MaxBindBatch bookmarks carrying one shared tag so search exercises
	// the Go-memory intersection path rather than SQL IN (?).
	const total = db.MaxBindBatch + 25
	sharedTag, err := tagSvc.CreateTag(ctx, "bulk")
	if err != nil {
		t.Fatalf("CreateTag: %v", err)
	}

	err = database.WithTx(ctx, func(tx *sql.Tx) error {
		for i := range total {
			title := fmt.Sprintf("Item %04d", i)
			if i%10 == 0 {
				title = fmt.Sprintf("TargetNeedle %04d", i)
			}
			b, err := svc.repo.create(ctx, tx, Bookmark{
				Domain:    fmt.Sprintf("bulk-%04d.dev", i),
				URL:       fmt.Sprintf("https://bulk-%04d.dev", i),
				Title:     title,
				CreatedAt: int64(i + 1),
				UpdatedAt: int64(i + 1),
			})
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO bookmark_tags (bookmark_id, tag_id) VALUES (?, ?);`, b.ID, sharedTag.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed bulk rows: %v", err)
	}
	if err := tagSvc.Reload(ctx); err != nil {
		t.Fatalf("reload tag index: %v", err)
	}

	// 53 rows match "TargetNeedle" (0, 10, 20, ..., 520) out of 525 bulk-tagged rows.
	res, err := svc.Search(ctx, SearchInput{
		Query:     "TargetNeedle",
		TagFilter: tag.Filter{All: []int64{sharedTag.ID}},
		SortBy:    SortUpdatedDesc,
		Limit:     5,
		Offset:    0,
	})
	if err != nil {
		t.Fatalf("large-set Search: %v", err)
	}
	if res.Total != 53 || len(res.Items) != 5 {
		t.Fatalf("large-set Search = (len=%d, total=%d), want 5/53", len(res.Items), res.Total)
	}
	// Verify descending updated_at order preserved across memory intersection.
	if res.Items[0].Title != "TargetNeedle 0520" || res.Items[4].Title != "TargetNeedle 0480" {
		t.Errorf("unexpected large-set sort order: first=%q fifth=%q", res.Items[0].Title, res.Items[4].Title)
	}

	// Leaving Limit=0 returns all 53 matches without truncation.
	allMatches, err := svc.Search(ctx, SearchInput{
		Query:     "TargetNeedle",
		TagFilter: tag.Filter{All: []int64{sharedTag.ID}},
	})
	if err != nil || allMatches.Total != 53 || len(allMatches.Items) != 53 {
		t.Fatalf("large-set full return = (len=%d, total=%d, err=%v), want 53/53", len(allMatches.Items), allMatches.Total, err)
	}
}

func TestSplitQueryTerms_CaseInsensitiveDedup(t *testing.T) {
	fts, short := splitQueryTerms("Go go RUST rust 表情包 表情包 猫")
	if !slices.Equal(fts, []string{"RUST", "表情包"}) {
		t.Fatalf("fts terms = %v, want [RUST 表情包]", fts)
	}
	if !slices.Equal(short, []string{"Go", "猫"}) {
		t.Fatalf("short terms = %v, want [Go 猫]", short)
	}
}
