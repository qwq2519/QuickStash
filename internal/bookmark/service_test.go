package bookmark

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"quickstash/internal/db"
	"quickstash/internal/tag"
)

type stubFetcher struct {
	iconKey   string
	iconErr   string
	iconCalls int
}

func (f *stubFetcher) FetchPageMeta(_ context.Context, parsed ParsedURL) (PageMeta, error) {
	return PageMeta{
		NormalizedURL: parsed.NormalizedURL,
		Domain:        parsed.Domain,
		SiteURL:       parsed.SiteURL,
		Title:         "Fetched Title",
	}, nil
}

func (f *stubFetcher) FetchFavicon(_ context.Context, parsed ParsedURL) (FaviconResult, error) {
	f.iconCalls++
	return FaviconResult{
		NormalizedURL: parsed.NormalizedURL,
		Domain:        parsed.Domain,
		FaviconKey:    f.iconKey,
		FetchError:    f.iconErr,
	}, nil
}

type stubAttachments struct {
	counts        map[int64]int
	deletedTxIDs  []int64
	committedIDs  []int64
}

func (a *stubAttachments) DeleteByBookmarkTx(_ context.Context, _ *sql.Tx, bookmarkID int64) (func(), error) {
	a.deletedTxIDs = append(a.deletedTxIDs, bookmarkID)
	return func() {
		a.committedIDs = append(a.committedIDs, bookmarkID)
	}, nil
}

func (a *stubAttachments) CountByBookmarks(_ context.Context, bookmarkIDs []int64) (map[int64]int, error) {
	out := make(map[int64]int, len(bookmarkIDs))
	for _, id := range bookmarkIDs {
		out[id] = a.counts[id]
	}
	return out, nil
}

func newTestService(t *testing.T, opts ServiceOptions) (*Service, *db.DB) {
	t.Helper()
	database, err := db.OpenInMemory()
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	svc, err := NewService(database, opts)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return svc, database
}

func TestService_CreateInspectGetUpdateAndDelete(t *testing.T) {
	ctx := context.Background()
	iconsDir := t.TempDir()
	fetcher := &stubFetcher{iconKey: "github.png"}
	attStub := &stubAttachments{counts: map[int64]int{}}

	var iconEvents []DomainIconUpdatedEvent
	svc, _ := newTestService(t, ServiceOptions{
		Attachments: attStub,
		Fetcher:     fetcher,
		IconsDir:    iconsDir,
		OnDomainIconUpdated: func(ev DomainIconUpdatedEvent) {
			iconEvents = append(iconEvents, ev)
		},
	})

	// Seed dummy icon file on disk to verify cleanup later.
	_ = os.WriteFile(filepath.Join(iconsDir, "github.png"), []byte("png"), 0o644)

	// 1. Inspect empty URL state.
	ins0, err := svc.InspectURL(ctx, "https://www.GitHub.com/egoist/mygo/?utm_source=x")
	if err != nil || ins0.HasDuplicate || ins0.Domain != "github.com" || ins0.NormalizedURL != "https://www.github.com/egoist/mygo" {
		t.Fatalf("InspectURL initial = (%+v, %v)", ins0, err)
	}

	// 2. Create first bookmark on github.com: auto-fetches icon and lowercases tags.
	b1, err := svc.Create(ctx, CreateInput{
		URL:         "https://www.GitHub.com/egoist/mygo/",
		Title:       "  MyGo  ",
		Description: "  Desktop GUI  ",
		Tags:        []string{"Dev::Go", "GUI", "dev::go"},
	})
	if err != nil {
		t.Fatalf("Create b1: %v", err)
	}
	if b1.Domain != "github.com" || b1.Title != "MyGo" || b1.Description != "Desktop GUI" || b1.DomainIconKey != "github.png" {
		t.Fatalf("unexpected b1: %+v", b1)
	}
	if got := tagNames(b1.Tags); !slices.Equal(got, []string{"dev::go", "gui"}) {
		t.Fatalf("b1 tags = %v, want [dev::go gui]", got)
	}
	if fetcher.iconCalls != 1 || len(iconEvents) != 1 || iconEvents[0].Domain != "github.com" {
		t.Fatalf("expected 1 domain icon fetch/event, calls=%d events=%+v", fetcher.iconCalls, iconEvents)
	}

	// 3. Create second bookmark on same domain: reuses cached domain_icons without refetching.
	b2, err := svc.Create(ctx, CreateInput{
		URL:   "https://github.com/golang/go",
		Title: "Go Repo",
		Tags:  []string{"dev::go"},
	})
	if err != nil {
		t.Fatalf("Create b2: %v", err)
	}
	if b2.DomainIconKey != "github.png" || fetcher.iconCalls != 1 {
		t.Fatalf("b2 should reuse domain icon without refetch: icon=%q calls=%d", b2.DomainIconKey, fetcher.iconCalls)
	}

	// 4. InspectURL reports duplicate for b1.
	ins1, err := svc.InspectURL(ctx, "https://www.github.com/egoist/mygo")
	if err != nil || !ins1.HasDuplicate || len(ins1.ExistingBookmarks) != 1 || ins1.ExistingBookmarks[0].ID != b1.ID {
		t.Fatalf("InspectURL duplicate = (%+v, %v)", ins1, err)
	}

	// 5. Get hydrates attachment count.
	attStub.counts[b1.ID] = 3
	got1, err := svc.Get(ctx, b1.ID)
	if err != nil || got1.AttachmentCount != 3 || got1.DomainIconKey != "github.png" {
		t.Fatalf("Get b1 = (%+v, %v)", got1, err)
	}

	// 6. Full-object Update: identical payload is a safe no-op; changed payload updates fields and tags.
	same1, err := svc.Update(ctx, UpdateInput{
		ID:          b1.ID,
		URL:         b1.URL,
		Title:       "MyGo",
		Description: "Desktop GUI",
		Tags:        []string{"GUI", "dev::go"}, // different order & casing, same normalized set
	})
	if err != nil || same1.Title != "MyGo" || !slices.Equal(tagNames(same1.Tags), []string{"dev::go", "gui"}) {
		t.Fatalf("Update no-op = (%+v, %v)", same1, err)
	}

	updated1, err := svc.Update(ctx, UpdateInput{
		ID:          b1.ID,
		URL:         "https://example.org/mygo",
		Title:       "MyGo Docs",
		Description: "Updated",
		Tags:        []string{"docs"},
	})
	if err != nil {
		t.Fatalf("Update b1: %v", err)
	}
	if updated1.Domain != "example.org" || updated1.Title != "MyGo Docs" || updated1.Description != "Updated" {
		t.Fatalf("updated1 fields mismatch: %+v", updated1)
	}
	if got := tagNames(updated1.Tags); !slices.Equal(got, []string{"docs"}) {
		t.Fatalf("updated1 tags = %v, want [docs]", got)
	}
	// b2 is still on github.com, so github.png must remain on disk.
	if _, err := os.Stat(filepath.Join(iconsDir, "github.png")); err != nil {
		t.Fatalf("github.png should remain while b2 exists: %v", err)
	}

	// 7. Delete b2 (last bookmark on github.com): cleans attachments hook + orphan domain icon file.
	if err := svc.Delete(ctx, b2.ID); err != nil {
		t.Fatalf("Delete b2: %v", err)
	}
	if !slices.Equal(attStub.deletedTxIDs, []int64{b2.ID}) || !slices.Equal(attStub.committedIDs, []int64{b2.ID}) {
		t.Fatalf("attachment delete hook not invoked cleanly: tx=%v committed=%v", attStub.deletedTxIDs, attStub.committedIDs)
	}
	if _, err := os.Stat(filepath.Join(iconsDir, "github.png")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected orphan github.png to be deleted, stat err=%v", err)
	}
	if _, err := svc.Get(ctx, b2.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get deleted b2 err = %v, want ErrNotFound", err)
	}
}

func TestService_ListSearchTagsDomainAndSort(t *testing.T) {
	ctx := context.Background()
	svc, database := newTestService(t, ServiceOptions{})

	bGo, err := svc.Create(ctx, CreateInput{
		URL:         "https://go.dev/doc",
		Title:       "Go 语言文档",
		Description: "100% 实用手册_v1",
		Tags:        []string{"dev::go", "docs"},
	})
	if err != nil {
		t.Fatalf("create bGo: %v", err)
	}
	bRust, err := svc.Create(ctx, CreateInput{
		URL:         "https://rust-lang.org/learn",
		Title:       "Rust Book",
		Description: "系统编程语言",
		Tags:        []string{"dev::rust", "docs"},
	})
	if err != nil {
		t.Fatalf("create bRust: %v", err)
	}
	bGitHub, err := svc.Create(ctx, CreateInput{
		URL:         "https://github.com/egoist/mygo",
		Title:       "Alpha MyGo",
		Description: "Go 桌面工具",
		Tags:        []string{"dev::go", "archived"},
	})
	if err != nil {
		t.Fatalf("create bGitHub: %v", err)
	}

	// Pin deterministic created_at timestamps for sort assertions.
	_, _ = database.SQL().Exec(`UPDATE bookmarks SET created_at = 100 WHERE id = ?;`, bGo.ID)
	_, _ = database.SQL().Exec(`UPDATE bookmarks SET created_at = 200 WHERE id = ?;`, bRust.ID)
	_, _ = database.SQL().Exec(`UPDATE bookmarks SET created_at = 300 WHERE id = ?;`, bGitHub.ID)

	tagIDByName := make(map[string]int64)
	allTags, err := svc.ListTags(ctx)
	if err != nil {
		t.Fatalf("ListTags: %v", err)
	}
	for _, info := range allTags {
		tagIDByName[info.Name] = info.ID
	}

	// 1. Default sort (created_desc) returns full list.
	all, err := svc.List(ctx, ListInput{})
	if err != nil || !slices.Equal(itemIDs(all), []int64{bGitHub.ID, bRust.ID, bGo.ID}) {
		t.Fatalf("List default = (%v, %v)", itemIDs(all), err)
	}

	// 2. Title ascending and domain ascending sorts.
	byTitle, err := svc.List(ctx, ListInput{SortBy: SortTitleAsc})
	if err != nil || !slices.Equal(itemIDs(byTitle), []int64{bGitHub.ID, bGo.ID, bRust.ID}) {
		t.Fatalf("List title_asc = (%v, %v)", itemIDs(byTitle), err)
	}
	byDomain, err := svc.List(ctx, ListInput{SortBy: SortDomainAsc})
	if err != nil || !slices.Equal(itemIDs(byDomain), []int64{bGitHub.ID, bGo.ID, bRust.ID}) {
		t.Fatalf("List domain_asc = (%v, %v)", itemIDs(byDomain), err)
	}

	// 3. Multi-word LIKE search (including 1-2 char Chinese terms and literal '%' / '_').
	shortRes, err := svc.List(ctx, ListInput{Query: "语言 100% _v1"})
	if err != nil || !slices.Equal(itemIDs(shortRes), []int64{bGo.ID}) {
		t.Fatalf("List short/escaped LIKE = (%v, %v), want [%d]", itemIDs(shortRes), err, bGo.ID)
	}

	// 4. Tag AND + NOT combination.
	andNot, err := svc.List(ctx, ListInput{
		TagFilter: tag.Filter{
			All:     []int64{tagIDByName["dev::go"]},
			Exclude: []int64{tagIDByName["archived"]},
		},
	})
	if err != nil || !slices.Equal(itemIDs(andNot), []int64{bGo.ID}) {
		t.Fatalf("List AND+NOT = (%v, %v), want [%d]", itemIDs(andNot), err, bGo.ID)
	}

	// 5. Tag OR filter.
	orRes, err := svc.List(ctx, ListInput{
		TagFilter: tag.Filter{
			Any: []int64{tagIDByName["dev::rust"], tagIDByName["archived"]},
		},
	})
	if err != nil || !slices.Equal(itemIDs(orRes), []int64{bGitHub.ID, bRust.ID}) {
		t.Fatalf("List OR = (%v, %v)", itemIDs(orRes), err)
	}

	// 6. Contradictory tag filter short-circuits to non-nil empty slice.
	impossible, err := svc.List(ctx, ListInput{
		TagFilter: tag.Filter{
			All:     []int64{tagIDByName["docs"]},
			Exclude: []int64{tagIDByName["docs"]},
		},
	})
	if err != nil || impossible == nil || len(impossible) != 0 {
		t.Fatalf("List impossible = (%#v, %v), want non-nil empty slice", impossible, err)
	}

	// 7. Domain filter.
	byDom, err := svc.List(ctx, ListInput{Domain: "RUST-LANG.ORG"})
	if err != nil || !slices.Equal(itemIDs(byDom), []int64{bRust.ID}) {
		t.Fatalf("List domain = (%v, %v), want [%d]", itemIDs(byDom), err, bRust.ID)
	}
}

func TestService_RefreshDomainIcon(t *testing.T) {
	ctx := context.Background()
	iconsDir := t.TempDir()
	fetcher := &stubFetcher{iconKey: "old.ico"}

	var events []DomainIconUpdatedEvent
	svc, _ := newTestService(t, ServiceOptions{
		Fetcher:  fetcher,
		IconsDir: iconsDir,
		OnDomainIconUpdated: func(ev DomainIconUpdatedEvent) {
			events = append(events, ev)
		},
	})

	_ = os.WriteFile(filepath.Join(iconsDir, "old.ico"), []byte("ico"), 0o644)
	_ = os.WriteFile(filepath.Join(iconsDir, "new.png"), []byte("png"), 0o644)

	if _, err := svc.Create(ctx, CreateInput{URL: "https://example.com/a", Title: "A"}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Refresh with new extension replaces DB row and cleans up old icon file.
	fetcher.iconKey = "new.png"
	if err := svc.RefreshDomainIcon(ctx, "EXAMPLE.COM"); err != nil {
		t.Fatalf("RefreshDomainIcon success: %v", err)
	}
	if _, err := os.Stat(filepath.Join(iconsDir, "old.ico")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected old.ico removed on extension change, err=%v", err)
	}

	// Failed refresh preserves existing iconKey and broadcasts error.
	fetcher.iconKey = ""
	fetcher.iconErr = "timeout"
	if err := svc.RefreshDomainIcon(ctx, "example.com"); err != nil {
		t.Fatalf("RefreshDomainIcon degraded err: %v", err)
	}
	last := events[len(events)-1]
	if last.Domain != "example.com" || last.IconKey != "new.png" || last.Error != "timeout" {
		t.Fatalf("unexpected failed refresh event: %+v", last)
	}
}

func tagNames(tags []tag.Tag) []string {
	out := make([]string, len(tags))
	for i, t := range tags {
		out[i] = t.Name
	}
	return out
}

func itemIDs(items []BookmarkItem) []int64 {
	out := make([]int64, len(items))
	for i, item := range items {
		out[i] = item.ID
	}
	return out
}
