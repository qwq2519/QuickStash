package bookmark

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"

	"quickstash/internal/db"
	"quickstash/internal/tag"
)

type stubAttachmentHook struct {
	counts      map[int64]int
	deleteCalls []stubDeleteCall
	commitCalls int
}

type stubDeleteCall struct {
	bookmarkID  int64
	deleteFiles bool
}

func (h *stubAttachmentHook) DeleteByBookmarkTx(_ context.Context, _ *sql.Tx, bookmarkID int64, deleteFiles bool) (func(), error) {
	h.deleteCalls = append(h.deleteCalls, stubDeleteCall{
		bookmarkID:  bookmarkID,
		deleteFiles: deleteFiles,
	})
	return func() { h.commitCalls++ }, nil
}

func (h *stubAttachmentHook) CountByBookmarks(_ context.Context, bookmarkIDs []int64) (map[int64]int, error) {
	out := make(map[int64]int, len(bookmarkIDs))
	for _, id := range bookmarkIDs {
		out[id] = h.counts[id]
	}
	return out, nil
}

func newTestService(t *testing.T, opts ServiceOptions) (*Service, *tag.Service, *db.DB) {
	t.Helper()
	database, err := db.OpenInMemory()
	if err != nil {
		t.Fatalf("open in-memory db: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	tagSvc, err := tag.NewService(context.Background(), database)
	if err != nil {
		t.Fatalf("init tag service: %v", err)
	}
	svc, err := NewService(database, tagSvc, opts)
	if err != nil {
		t.Fatalf("init bookmark service: %v", err)
	}
	return svc, tagSvc, database
}

func TestServiceCreateBookmarkAutoSiteAndExplicitParent(t *testing.T) {
	ctx := context.Background()
	svc, tagSvc, _ := newTestService(t, ServiceOptions{})

	// 1. Subpage URL with ParentID == 0 auto-creates the "github.com" site root and registers both.
	page1, err := svc.CreateBookmark(ctx, CreateBookmarkInput{
		URL:   "https://www.github.com/egoist/mygo?utm_source=test",
		Title: "MyGo",
		Tags:  []string{"dev::go", "desktop"},
	})
	if err != nil {
		t.Fatalf("CreateBookmark page1: %v", err)
	}
	if page1.IsSite() {
		t.Fatalf("expected child page, got site root: %+v", page1)
	}
	if page1.Parent == nil || page1.Parent.Domain != "github.com" || page1.Parent.URL != "https://github.com" {
		t.Fatalf("auto-created parent ref = %+v, want github.com", page1.Parent)
	}
	if len(page1.OwnTags) != 2 || len(page1.InheritedTags) != 0 {
		t.Fatalf("page1 tags = (own=%v, inherited=%v), want 2/0", page1.OwnTags, page1.InheritedTags)
	}

	// 2. Bare root URL for an existing site domain returns ErrSiteAlreadyExists.
	if _, err := svc.CreateBookmark(ctx, CreateBookmarkInput{URL: "https://github.com/"}); !errors.Is(err, ErrSiteAlreadyExists) {
		t.Fatalf("duplicate root URL err = %v, want ErrSiteAlreadyExists", err)
	}

	// 3. Second subpage under same domain reuses the existing site root with zero tags.
	page2, err := svc.CreateBookmark(ctx, CreateBookmarkInput{
		URL:   "github.com/golang/go/",
		Title: "Go Repo",
	})
	if err != nil {
		t.Fatalf("CreateBookmark page2: %v", err)
	}
	if page2.ParentID != page1.ParentID {
		t.Fatalf("expected second page to reuse site %d, got %d", page1.ParentID, page2.ParentID)
	}
	if page2.OwnTags == nil || len(page2.OwnTags) != 0 {
		t.Fatalf("expected non-nil empty ownTags, got %#v", page2.OwnTags)
	}

	// 4. Untagged auto-created site root and untagged page2 must appear in NOT-only tag filters.
	var desktopID int64
	for _, info := range tagSvc.ListTags() {
		if info.Name == "desktop" {
			desktopID = info.ID
		}
	}
	if desktopID == 0 {
		t.Fatal("expected desktop tag to exist")
	}
	matched := tagSvc.MatchBookmarks(tag.Filter{Exclude: []int64{desktopID}})
	if !slices.Equal(matched.IDs, []int64{page1.ParentID, page2.ID}) {
		t.Fatalf("NOT-only MatchBookmarks = %v, want [%d %d]", matched.IDs, page1.ParentID, page2.ID)
	}

	// 5. Adding tags to the site root immediately surfaces as inherited tags on its child pages.
	updatedSite, err := svc.Update(ctx, UpdateBookmarkInput{
		ID:         page1.ParentID,
		URL:        "https://github.com",
		Title:      "GitHub",
		UpdateTags: true,
		Tags:       []string{"code", "dev::go"},
	})
	if err != nil {
		t.Fatalf("Update site root: %v", err)
	}
	if updatedSite.ChildCount != 2 || len(updatedSite.OwnTags) != 2 || updatedSite.Parent != nil {
		t.Fatalf("updatedSite = %+v, want childCount=2, 2 ownTags, nil parent", updatedSite)
	}

	// Own and inherited tags stay separate without cross-deduplication ("dev::go" in both).
	reloaded, err := svc.Get(ctx, page1.ID)
	if err != nil {
		t.Fatalf("Get page1: %v", err)
	}
	if len(reloaded.OwnTags) != 2 || len(reloaded.InheritedTags) != 2 {
		t.Fatalf("reloaded tags = (own=%v, inherited=%v), want 2/2", reloaded.OwnTags, reloaded.InheritedTags)
	}

	// 6. Explicit ParentID > 0 attaches even a subdomain root URL directly under the chosen site root.
	subPage, err := svc.CreateBookmark(ctx, CreateBookmarkInput{
		ParentID: page1.ParentID,
		URL:      "https://docs.github.com/",
		Title:    "GitHub Docs",
	})
	if err != nil {
		t.Fatalf("CreateBookmark explicit ParentID: %v", err)
	}
	if subPage.IsSite() || subPage.ParentID != page1.ParentID || subPage.Domain != "docs.github.com" {
		t.Fatalf("unexpected subPage: %+v", subPage)
	}
	if len(subPage.InheritedTags) != 2 {
		t.Fatalf("expected subPage to inherit 2 tags from explicit parent site, got %v", subPage.InheritedTags)
	}
	sites, err := svc.ListSites(ctx, ListSitesInput{})
	if err != nil || len(sites) != 1 {
		t.Fatalf("expected still 1 site root (no extra docs.github.com site), got (%+v, %v)", sites, err)
	}

	// 7. Bare root URL with ParentID == 0 for a new domain creates a standalone site root.
	standaloneSite, err := svc.CreateBookmark(ctx, CreateBookmarkInput{
		URL:  "https://excalidraw.com/",
		Tags: []string{"drawing"},
	})
	if err != nil {
		t.Fatalf("CreateBookmark standalone root: %v", err)
	}
	if !standaloneSite.IsSite() || standaloneSite.Title != "excalidraw.com" || standaloneSite.Parent != nil {
		t.Fatalf("unexpected standalone site root: %+v", standaloneSite)
	}

	// Reject explicit ParentID pointing to a missing ID or a child page.
	if _, err := svc.CreateBookmark(ctx, CreateBookmarkInput{ParentID: 9999, URL: "https://example.com/a"}); !errors.Is(err, ErrInvalidParent) {
		t.Fatalf("missing ParentID err = %v, want ErrInvalidParent", err)
	}
	if _, err := svc.CreateBookmark(ctx, CreateBookmarkInput{ParentID: page1.ID, URL: "https://example.com/b"}); !errors.Is(err, ErrInvalidParent) {
		t.Fatalf("child ParentID err = %v, want ErrInvalidParent", err)
	}
}

func TestServiceTransactionRollbackDoesNotPolluteTagIndex(t *testing.T) {
	ctx := context.Background()
	svc, tagSvc, _ := newTestService(t, ServiceOptions{})

	// Invalid tag name aborts CreateBookmark after auto-creating both site root and child page.
	_, err := svc.CreateBookmark(ctx, CreateBookmarkInput{
		URL:  "https://rollback.example.com/article",
		Tags: []string{"valid_tag", "bad#tag"},
	})
	if !errors.Is(err, tag.ErrInvalidName) {
		t.Fatalf("CreateBookmark invalid tag err = %v, want tag.ErrInvalidName", err)
	}

	sites, err := svc.ListSites(ctx, ListSitesInput{})
	if err != nil || len(sites) != 0 {
		t.Fatalf("expected 0 sites after rollback, got (%+v, %v)", sites, err)
	}
	if gotTags := tagSvc.ListTags(); len(gotTags) != 0 {
		t.Fatalf("expected 0 tags after rollback, got %+v", gotTags)
	}
	if match := tagSvc.MatchBookmarks(tag.Filter{Exclude: []int64{999}}); len(match.IDs) != 0 {
		t.Fatalf("expected empty in-memory universe after rollback, got %v", match.IDs)
	}
}

func TestServiceUpdateParentMigrationAndHierarchyGuards(t *testing.T) {
	ctx := context.Background()
	svc, tagSvc, _ := newTestService(t, ServiceOptions{})

	siteA, err := svc.CreateBookmark(ctx, CreateBookmarkInput{URL: "https://site-a.dev", Tags: []string{"from_a"}})
	if err != nil {
		t.Fatalf("create siteA: %v", err)
	}
	siteB, err := svc.CreateBookmark(ctx, CreateBookmarkInput{URL: "https://site-b.dev", Tags: []string{"from_b"}})
	if err != nil {
		t.Fatalf("create siteB: %v", err)
	}

	page1, err := svc.CreateBookmark(ctx, CreateBookmarkInput{URL: "https://site-a.dev/p1", Title: "P1"})
	if err != nil {
		t.Fatalf("create page1: %v", err)
	}
	page2, err := svc.CreateBookmark(ctx, CreateBookmarkInput{URL: "https://site-a.dev/p2", Title: "P2"})
	if err != nil {
		t.Fatalf("create page2: %v", err)
	}

	// Reject invalid hierarchy edits: site root cannot get a parent, child cannot nest under another child.
	if _, err := svc.Update(ctx, UpdateBookmarkInput{ID: siteA.ID, ParentID: siteB.ID, URL: siteA.URL}); !errors.Is(err, ErrInvalidParent) {
		t.Fatalf("assigning parent to site root err = %v, want ErrInvalidParent", err)
	}
	if _, err := svc.Update(ctx, UpdateBookmarkInput{ID: page1.ID, ParentID: page2.ID, URL: page1.URL}); !errors.Is(err, ErrInvalidParent) {
		t.Fatalf("nesting child under child err = %v, want ErrInvalidParent", err)
	}
	if _, err := svc.Update(ctx, UpdateBookmarkInput{ID: page1.ID, ParentID: 9999, URL: page1.URL}); !errors.Is(err, ErrInvalidParent) {
		t.Fatalf("migrating to missing parent err = %v, want ErrInvalidParent", err)
	}

	// Valid migration of page1 from siteA to siteB switches inherited tags immediately.
	moved, err := svc.Update(ctx, UpdateBookmarkInput{
		ID:       page1.ID,
		ParentID: siteB.ID,
		URL:      page1.URL,
		Title:    "Moved P1",
	})
	if err != nil {
		t.Fatalf("Update migrate parent: %v", err)
	}
	if moved.ParentID != siteB.ID || moved.Parent == nil || moved.Parent.ID != siteB.ID {
		t.Fatalf("moved parent = (%d, %+v), want siteB=%d", moved.ParentID, moved.Parent, siteB.ID)
	}
	if len(moved.InheritedTags) != 1 || moved.InheritedTags[0].Name != "from_b" {
		t.Fatalf("inherited tags after move = %v, want [from_b]", moved.InheritedTags)
	}

	tagA := siteA.OwnTags[0].ID
	tagB := siteB.OwnTags[0].ID
	if got := tagSvc.MatchBookmarks(tag.Filter{All: []int64{tagB}}); !slices.Equal(got.IDs, []int64{siteB.ID, page1.ID}) {
		t.Errorf("MatchBookmarks(tagB) = %v, want [%d %d]", got.IDs, siteB.ID, page1.ID)
	}
	if got := tagSvc.MatchBookmarks(tag.Filter{All: []int64{tagA}}); !slices.Equal(got.IDs, []int64{siteA.ID, page2.ID}) {
		t.Errorf("MatchBookmarks(tagA) = %v, want [%d %d]", got.IDs, siteA.ID, page2.ID)
	}
}

func TestServiceDeleteProtectionAndAttachmentHook(t *testing.T) {
	ctx := context.Background()
	att := &stubAttachmentHook{counts: map[int64]int{}}
	svc, tagSvc, _ := newTestService(t, ServiceOptions{Attachments: att})

	site, err := svc.CreateBookmark(ctx, CreateBookmarkInput{URL: "https://docs.example.com", Tags: []string{"docs"}})
	if err != nil {
		t.Fatalf("create site: %v", err)
	}
	page, err := svc.CreateBookmark(ctx, CreateBookmarkInput{
		URL:  "https://docs.example.com/intro",
		Tags: []string{"intro"},
	})
	if err != nil {
		t.Fatalf("create page: %v", err)
	}

	att.counts[site.ID] = 2
	att.counts[page.ID] = 3

	if d, err := svc.Get(ctx, site.ID); err != nil || d.AttachmentCount != 2 {
		t.Fatalf("Get(site) attachmentCount = (%d, %v), want 2", d.AttachmentCount, err)
	}
	if d, err := svc.Get(ctx, page.ID); err != nil || d.AttachmentCount != 3 {
		t.Fatalf("Get(page) attachmentCount = (%d, %v), want 3", d.AttachmentCount, err)
	}

	// Deleting site root while it has children must fail with ErrHasChildren.
	if err := svc.Delete(ctx, site.ID, DeleteOptions{DeleteAttachments: true}); !errors.Is(err, ErrHasChildren) {
		t.Fatalf("Delete site with children err = %v, want ErrHasChildren", err)
	}
	if att.commitCalls != 0 {
		t.Fatalf("expected 0 attachment commits on rejected delete, got %d", att.commitCalls)
	}

	// Delete child first, then delete the now-empty site root.
	if err := svc.Delete(ctx, page.ID, DeleteOptions{DeleteAttachments: true}); err != nil {
		t.Fatalf("Delete page: %v", err)
	}
	if err := svc.Delete(ctx, site.ID, DeleteOptions{DeleteAttachments: false}); err != nil {
		t.Fatalf("Delete site: %v", err)
	}

	if len(att.deleteCalls) != 2 ||
		att.deleteCalls[0] != (stubDeleteCall{bookmarkID: page.ID, deleteFiles: true}) ||
		att.deleteCalls[1] != (stubDeleteCall{bookmarkID: site.ID, deleteFiles: false}) {
		t.Fatalf("unexpected attachment delete calls: %+v", att.deleteCalls)
	}
	if att.commitCalls != 2 {
		t.Fatalf("attachment commit callbacks = %d, want 2", att.commitCalls)
	}
	for _, info := range tagSvc.ListTags() {
		if info.RefCount != 0 {
			t.Errorf("tag %q still has RefCount=%d after deletes", info.Name, info.RefCount)
		}
	}
}

func TestServiceInspectURLAndListChildren(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newTestService(t, ServiceOptions{})

	var tick int64 = 100
	svc.now = func() int64 {
		tick += 10
		return tick
	}

	p1, err := svc.CreateBookmark(ctx, CreateBookmarkInput{
		URL:   "https://www.go.dev/doc/?utm_source=x",
		Title: "Beta",
		Tags:  []string{"lang"},
	})
	if err != nil {
		t.Fatalf("CreateBookmark p1: %v", err)
	}
	p2, err := svc.CreateBookmark(ctx, CreateBookmarkInput{
		URL:   "https://go.dev/blog",
		Title: "Alpha",
	})
	if err != nil {
		t.Fatalf("CreateBookmark p2: %v", err)
	}

	// InspectURL returns normalized preview, isRootUrl flag, site preview, and duplicate matches.
	dup, err := svc.InspectURL(ctx, "https://www.go.dev/doc")
	if err != nil {
		t.Fatalf("InspectURL dup: %v", err)
	}
	if !dup.HasDuplicate || dup.IsRootURL || dup.SiteURL != "https://go.dev" || dup.ExistingSite == nil ||
		len(dup.ExistingBookmarks) != 1 || dup.ExistingBookmarks[0].ID != p1.ID {
		t.Fatalf("unexpected InspectURL dup: %+v", dup)
	}

	rootInspect, err := svc.InspectURL(ctx, "https://go.dev/")
	if err != nil {
		t.Fatalf("InspectURL root: %v", err)
	}
	if !rootInspect.IsRootURL || rootInspect.ExistingSite == nil {
		t.Fatalf("unexpected InspectURL root: %+v", rootInspect)
	}

	nonDup, err := svc.InspectURL(ctx, "go.dev/new")
	if err != nil {
		t.Fatalf("InspectURL nonDup: %v", err)
	}
	if nonDup.HasDuplicate || nonDup.IsRootURL || nonDup.ExistingBookmarks == nil || len(nonDup.ExistingBookmarks) != 0 || nonDup.ExistingSite == nil {
		t.Fatalf("unexpected InspectURL nonDup: %+v", nonDup)
	}
	if _, err := svc.InspectURL(ctx, "javascript:alert(1)"); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("InspectURL invalid err = %v, want ErrInvalidURL", err)
	}

	// ListChildren returns compact BookmarkSummary entries sorted by title.
	listed, err := svc.ListChildren(ctx, ListChildrenInput{
		ParentID: p1.ParentID,
		SortBy:   SortTitleAsc,
	})
	if err != nil || listed.Total != 2 || len(listed.Items) != 2 {
		t.Fatalf("ListChildren = (%+v, %v), want 2 items", listed, err)
	}
	if listed.Items[0].ID != p2.ID || listed.Items[1].ID != p1.ID {
		t.Errorf("ListChildren order = [%d %d], want [%d %d]", listed.Items[0].ID, listed.Items[1].ID, p2.ID, p1.ID)
	}
	if len(listed.Items[1].OwnTags) != 1 || listed.Items[1].OwnTags[0].Name != "lang" {
		t.Errorf("expected p1 ownTags=[lang], got %+v", listed.Items[1].OwnTags)
	}
}
