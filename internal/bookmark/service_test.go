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
	counts        map[string]map[int64]int
	deleteCalls   []stubDeleteCall
	commitCalls   int
	failDeleteErr error
}

type stubDeleteCall struct {
	ownerType   string
	ownerID     int64
	deleteFiles bool
}

func (h *stubAttachmentHook) DeleteByOwnerTx(_ context.Context, _ *sql.Tx, ownerType string, ownerID int64, deleteFiles bool) (func(), error) {
	h.deleteCalls = append(h.deleteCalls, stubDeleteCall{
		ownerType:   ownerType,
		ownerID:     ownerID,
		deleteFiles: deleteFiles,
	})
	if h.failDeleteErr != nil {
		return nil, h.failDeleteErr
	}
	return func() { h.commitCalls++ }, nil
}

func (h *stubAttachmentHook) CountByOwners(_ context.Context, ownerType string, ownerIDs []int64) (map[int64]int, error) {
	out := make(map[int64]int, len(ownerIDs))
	if byType := h.counts[ownerType]; byType != nil {
		for _, id := range ownerIDs {
			out[id] = byType[id]
		}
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

func TestServiceCreatePageAutoCreatesSiteAndSyncsTagIndex(t *testing.T) {
	ctx := context.Background()
	svc, tagSvc, _ := newTestService(t, ServiceOptions{})

	// First page for www.github.com auto-creates the "github.com" site and registers both in tag index.
	page1, err := svc.CreatePage(ctx, CreatePageInput{
		URL:   "https://www.github.com/egoist/mygo?utm_source=test",
		Title: "MyGo",
		Tags:  []string{"dev::go", "desktop"},
	})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}
	if page1.Status != StatusActive {
		t.Errorf("default status = %q, want active", page1.Status)
	}
	if page1.Site.Domain != "github.com" || page1.Site.URL != "https://github.com" {
		t.Errorf("auto-created site ref = %+v, want github.com", page1.Site)
	}
	if len(page1.OwnTags) != 2 || len(page1.InheritedTags) != 0 {
		t.Errorf("page1 tags = (own=%v, inherited=%v), want 2 own / 0 inherited", page1.OwnTags, page1.InheritedTags)
	}

	// Second page under same domain (bare github.com) reuses the existing site with zero tags.
	page2, err := svc.CreatePage(ctx, CreatePageInput{
		URL:    "github.com/golang/go/",
		Title:  "Go Repo",
		Status: StatusInbox,
	})
	if err != nil {
		t.Fatalf("CreatePage second: %v", err)
	}
	if page2.SiteID != page1.SiteID {
		t.Fatalf("expected second page to reuse site %d, got %d", page1.SiteID, page2.SiteID)
	}
	if page2.OwnTags == nil || len(page2.OwnTags) != 0 {
		t.Fatalf("expected non-nil empty ownTags, got %#v", page2.OwnTags)
	}

	// Untagged auto-created site and untagged page2 must be visible in NOT-only tag filters.
	var desktopID int64
	for _, info := range tagSvc.ListTags() {
		if info.Name == "desktop" {
			desktopID = info.ID
		}
	}
	if desktopID == 0 {
		t.Fatal("expected desktop tag to exist in tag service")
	}

	siteMatch := tagSvc.MatchSites(tag.Filter{Exclude: []int64{desktopID}})
	if !slices.Equal(siteMatch.IDs, []int64{page1.SiteID}) {
		t.Errorf("NOT-only site match = %v, want [%d]", siteMatch.IDs, page1.SiteID)
	}
	pageMatch := tagSvc.MatchPages(tag.Filter{Exclude: []int64{desktopID}})
	if !slices.Equal(pageMatch.IDs, []int64{page2.ID}) {
		t.Errorf("NOT-only page match = %v, want [%d]", pageMatch.IDs, page2.ID)
	}

	// Adding tags to the parent site immediately surfaces as inherited tags on both pages.
	updatedSite, err := svc.UpdateSite(ctx, UpdateSiteInput{
		ID:         page1.SiteID,
		URL:        "https://github.com",
		Title:      "GitHub",
		UpdateTags: true,
		Tags:       []string{"code", "dev::go"},
	})
	if err != nil {
		t.Fatalf("UpdateSite: %v", err)
	}
	if updatedSite.PageCount != 2 || len(updatedSite.Tags) != 2 {
		t.Fatalf("updatedSite = (pages=%d, tags=%v), want 2 pages and 2 tags", updatedSite.PageCount, updatedSite.Tags)
	}

	// Own and inherited tags are returned separately without cross-deduplication ("dev::go" in both).
	reloaded, err := svc.GetPage(ctx, page1.ID)
	if err != nil {
		t.Fatalf("GetPage: %v", err)
	}
	if len(reloaded.OwnTags) != 2 || len(reloaded.InheritedTags) != 2 {
		t.Errorf("reloaded tags = (own=%v, inherited=%v), want 2 own and 2 inherited", reloaded.OwnTags, reloaded.InheritedTags)
	}
}

func TestServiceTransactionRollbackDoesNotPolluteTagIndex(t *testing.T) {
	ctx := context.Background()
	svc, tagSvc, _ := newTestService(t, ServiceOptions{})

	// Invalid tag name fails inside the CreatePage transaction after auto-creating the site and page.
	_, err := svc.CreatePage(ctx, CreatePageInput{
		URL:  "https://rollback.example.com/article",
		Tags: []string{"valid_tag", "bad#tag"},
	})
	if !errors.Is(err, tag.ErrInvalidName) {
		t.Fatalf("CreatePage invalid tag err = %v, want tag.ErrInvalidName", err)
	}

	// Verify neither DB nor in-memory tag index kept any ghost records.
	sites, err := svc.ListSites(ctx, ListSitesInput{})
	if err != nil || len(sites) != 0 {
		t.Fatalf("expected 0 sites after rollback, got (%+v, %v)", sites, err)
	}
	if gotTags := tagSvc.ListTags(); len(gotTags) != 0 {
		t.Fatalf("expected 0 tags after rollback, got %+v", gotTags)
	}
	if match := tagSvc.MatchSites(tag.Filter{Exclude: []int64{999}}); len(match.IDs) != 0 {
		t.Fatalf("expected empty in-memory site universe after rollback, got %v", match.IDs)
	}
	if match := tagSvc.MatchPages(tag.Filter{Exclude: []int64{999}}); len(match.IDs) != 0 {
		t.Fatalf("expected empty in-memory page universe after rollback, got %v", match.IDs)
	}
}

func TestServiceUpdatePageReassignSiteSwitchesInheritedTags(t *testing.T) {
	ctx := context.Background()
	svc, tagSvc, _ := newTestService(t, ServiceOptions{})

	siteA, err := svc.CreateSite(ctx, CreateSiteInput{
		URL:  "https://site-a.dev",
		Tags: []string{"from_a"},
	})
	if err != nil {
		t.Fatalf("CreateSite A: %v", err)
	}
	siteB, err := svc.CreateSite(ctx, CreateSiteInput{
		URL:  "https://site-b.dev",
		Tags: []string{"from_b"},
	})
	if err != nil {
		t.Fatalf("CreateSite B: %v", err)
	}

	page, err := svc.CreatePage(ctx, CreatePageInput{
		URL:    "https://site-a.dev/post",
		SiteID: siteA.ID,
		Title:  "Post",
	})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}
	if len(page.InheritedTags) != 1 || page.InheritedTags[0].Name != "from_a" {
		t.Fatalf("initial inherited tags = %v, want [from_a]", page.InheritedTags)
	}

	// Move page from siteA to siteB without changing own tags.
	moved, err := svc.UpdatePage(ctx, UpdatePageInput{
		ID:     page.ID,
		SiteID: siteB.ID,
		URL:    "https://site-a.dev/post",
		Title:  "Moved Post",
	})
	if err != nil {
		t.Fatalf("UpdatePage reassign: %v", err)
	}
	if moved.SiteID != siteB.ID || moved.Site.ID != siteB.ID {
		t.Fatalf("moved site = (%d, %+v), want siteB=%d", moved.SiteID, moved.Site, siteB.ID)
	}
	if len(moved.InheritedTags) != 1 || moved.InheritedTags[0].Name != "from_b" {
		t.Fatalf("inherited tags after move = %v, want [from_b]", moved.InheritedTags)
	}

	// Verify in-memory MatchPages reflects the new parent site immediately.
	tagB := siteB.Tags[0].ID
	tagA := siteA.Tags[0].ID
	if matchB := tagSvc.MatchPages(tag.Filter{All: []int64{tagB}}); !slices.Equal(matchB.IDs, []int64{page.ID}) {
		t.Errorf("MatchPages(tagB) = %v, want [%d]", matchB.IDs, page.ID)
	}
	if matchA := tagSvc.MatchPages(tag.Filter{All: []int64{tagA}}); len(matchA.IDs) != 0 {
		t.Errorf("MatchPages(tagA) = %v, want empty", matchA.IDs)
	}
}

func TestServiceDeleteSiteRequiresEmptyPagesAndRunsAttachmentHook(t *testing.T) {
	ctx := context.Background()
	att := &stubAttachmentHook{
		counts: map[string]map[int64]int{
			"site": {},
			"page": {},
		},
	}
	svc, tagSvc, _ := newTestService(t, ServiceOptions{Attachments: att})

	site, err := svc.CreateSite(ctx, CreateSiteInput{
		URL:  "https://docs.example.com",
		Tags: []string{"docs"},
	})
	if err != nil {
		t.Fatalf("CreateSite: %v", err)
	}
	page, err := svc.CreatePage(ctx, CreatePageInput{
		URL:    "https://docs.example.com/intro",
		Status: StatusArchived, // even archived pages must block site deletion
		Tags:   []string{"intro"},
	})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}

	att.counts["site"][site.ID] = 2
	att.counts["page"][page.ID] = 3

	// Attachment counts surface in SiteDetail and PageDetail.
	siteDetail, err := svc.GetSite(ctx, site.ID)
	if err != nil || siteDetail.AttachmentCount != 2 {
		t.Fatalf("GetSite attachmentCount = (%d, %v), want 2", siteDetail.AttachmentCount, err)
	}
	pageDetail, err := svc.GetPage(ctx, page.ID)
	if err != nil || pageDetail.AttachmentCount != 3 {
		t.Fatalf("GetPage attachmentCount = (%d, %v), want 3", pageDetail.AttachmentCount, err)
	}

	// Deleting site while it still has pages must fail with ErrSiteHasPages.
	if err := svc.DeleteSite(ctx, site.ID, DeleteOptions{DeleteAttachments: true}); !errors.Is(err, ErrSiteHasPages) {
		t.Fatalf("DeleteSite with child page err = %v, want ErrSiteHasPages", err)
	}
	if att.commitCalls != 0 {
		t.Fatalf("expected 0 attachment commit callbacks on rejected delete, got %d", att.commitCalls)
	}

	// Delete the child page first, then delete the now-empty site.
	if err := svc.DeletePage(ctx, page.ID, DeleteOptions{DeleteAttachments: true}); err != nil {
		t.Fatalf("DeletePage: %v", err)
	}
	if err := svc.DeleteSite(ctx, site.ID, DeleteOptions{DeleteAttachments: false}); err != nil {
		t.Fatalf("DeleteSite after clearing pages: %v", err)
	}

	if len(att.deleteCalls) != 2 ||
		att.deleteCalls[0] != (stubDeleteCall{ownerType: "page", ownerID: page.ID, deleteFiles: true}) ||
		att.deleteCalls[1] != (stubDeleteCall{ownerType: "site", ownerID: site.ID, deleteFiles: false}) {
		t.Fatalf("unexpected attachment delete calls: %+v", att.deleteCalls)
	}
	if att.commitCalls != 2 {
		t.Fatalf("attachment commit callbacks = %d, want 2", att.commitCalls)
	}

	// Both entities removed from tag index, leaving 0 references on existing tags.
	for _, info := range tagSvc.ListTags() {
		if info.RefCount != 0 {
			t.Errorf("tag %q still has RefCount=%d after deletes", info.Name, info.RefCount)
		}
	}
}

func TestServiceListSitePagesAndCheckDuplicateURL(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newTestService(t, ServiceOptions{})

	var tick int64 = 100
	svc.now = func() int64 {
		tick += 10
		return tick
	}

	p1, err := svc.CreatePage(ctx, CreatePageInput{
		URL:    "https://www.go.dev/doc/?utm_source=x",
		Title:  "Beta",
		Status: StatusActive,
		Tags:   []string{"lang"},
	})
	if err != nil {
		t.Fatalf("CreatePage p1: %v", err)
	}
	p2, err := svc.CreatePage(ctx, CreatePageInput{
		URL:    "https://go.dev/blog",
		Title:  "Alpha",
		Status: StatusInbox,
	})
	if err != nil {
		t.Fatalf("CreatePage p2: %v", err)
	}

	// CheckDuplicateURL matches normalized URL and detects existing site even for a new page URL.
	dup, err := svc.CheckDuplicateURL(ctx, "https://www.go.dev/doc")
	if err != nil {
		t.Fatalf("CheckDuplicateURL dup: %v", err)
	}
	if !dup.HasDuplicate || len(dup.ExistingPages) != 1 || dup.ExistingPages[0].ID != p1.ID || dup.ExistingSite == nil {
		t.Fatalf("unexpected duplicate check result: %+v", dup)
	}

	nonDup, err := svc.CheckDuplicateURL(ctx, "https://go.dev/new-page")
	if err != nil {
		t.Fatalf("CheckDuplicateURL nonDup: %v", err)
	}
	if nonDup.HasDuplicate || nonDup.ExistingPages == nil || len(nonDup.ExistingPages) != 0 || nonDup.ExistingSite == nil {
		t.Fatalf("unexpected non-duplicate check result: %+v", nonDup)
	}

	// ListSitePages returns compact PageSummary sorted by title with own tags hydrated.
	listed, err := svc.ListSitePages(ctx, ListPagesInput{
		SiteID: p1.SiteID,
		SortBy: SortTitleAsc,
	})
	if err != nil {
		t.Fatalf("ListSitePages: %v", err)
	}
	if listed.Total != 2 || len(listed.Items) != 2 {
		t.Fatalf("ListSitePages total/len = (%d, %d), want (2, 2)", listed.Total, len(listed.Items))
	}
	if listed.Items[0].ID != p2.ID || listed.Items[1].ID != p1.ID {
		t.Errorf("ListSitePages title_asc order = [%d, %d], want [%d, %d]",
			listed.Items[0].ID, listed.Items[1].ID, p2.ID, p1.ID)
	}
	if len(listed.Items[1].OwnTags) != 1 || listed.Items[1].OwnTags[0].Name != "lang" {
		t.Errorf("expected p1 ownTags=[lang], got %+v", listed.Items[1].OwnTags)
	}
	if listed.Items[0].OwnTags == nil || len(listed.Items[0].OwnTags) != 0 {
		t.Errorf("expected non-nil empty ownTags for p2, got %#v", listed.Items[0].OwnTags)
	}

	// Missing site returns ErrSiteNotFound; invalid status/sort rejected upfront.
	if _, err := svc.ListSitePages(ctx, ListPagesInput{SiteID: 9999}); !errors.Is(err, ErrSiteNotFound) {
		t.Fatalf("ListSitePages missing site err = %v, want ErrSiteNotFound", err)
	}
	if _, err := svc.ListSitePages(ctx, ListPagesInput{SiteID: p1.SiteID, SortBy: "bogus"}); !errors.Is(err, ErrInvalidSort) {
		t.Fatalf("ListSitePages invalid sort err = %v, want ErrInvalidSort", err)
	}
	if _, err := svc.ListSitePages(ctx, ListPagesInput{SiteID: p1.SiteID, Statuses: []PageStatus{"bad"}}); !errors.Is(err, ErrInvalidStatus) {
		t.Fatalf("ListSitePages invalid status err = %v, want ErrInvalidStatus", err)
	}
}
