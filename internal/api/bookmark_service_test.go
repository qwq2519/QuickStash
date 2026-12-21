package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"quickstash/internal/bookmark"
	"quickstash/internal/db"
	"quickstash/internal/tag"
)

func TestBookmarkService_NilSafety(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		svc  *BookmarkService
	}{
		{name: "nil underlying service", svc: NewBookmarkService(nil)},
		{name: "nil receiver", svc: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := []struct {
				method string
				err    error
			}{
				{"InspectURL", func() error { _, err := tc.svc.InspectURL(ctx, "https://go.dev"); return err }()},
				{"CreateBookmark", func() error { _, err := tc.svc.CreateBookmark(ctx, bookmark.CreateBookmarkInput{}); return err }()},
				{"Get", func() error { _, err := tc.svc.Get(ctx, 1); return err }()},
				{"Update", func() error { _, err := tc.svc.Update(ctx, bookmark.UpdateBookmarkInput{}); return err }()},
				{"Delete", tc.svc.Delete(ctx, 1, bookmark.DeleteOptions{})},
				{"ListSites", func() error { _, err := tc.svc.ListSites(ctx, bookmark.ListSitesInput{}); return err }()},
				{"ListChildren", func() error { _, err := tc.svc.ListChildren(ctx, bookmark.ListChildrenInput{}); return err }()},
				{"Search", func() error { _, err := tc.svc.Search(ctx, bookmark.SearchInput{}); return err }()},
				{"FetchPageMeta", func() error { _, err := tc.svc.FetchPageMeta(ctx, "https://go.dev"); return err }()},
				{"FetchFavicon", func() error { _, err := tc.svc.FetchFavicon(ctx, "https://go.dev"); return err }()},
			}
			for _, call := range calls {
				if !errors.Is(call.err, errBookmarkServiceUnavailable) {
					t.Fatalf("%s err = %v, want %v", call.method, call.err, errBookmarkServiceUnavailable)
				}
			}
		})
	}
}

func TestBookmarkService_EmptySlicesMarshalAsJSONArray(t *testing.T) {
	ctx := context.Background()
	database, err := db.OpenInMemory()
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	defer database.Close()

	tagSvc, err := tag.NewService(ctx, database)
	if err != nil {
		t.Fatalf("tag.NewService: %v", err)
	}
	bmSvc, err := bookmark.NewService(database, tagSvc, bookmark.ServiceOptions{})
	if err != nil {
		t.Fatalf("bookmark.NewService: %v", err)
	}
	apiSvc := NewBookmarkService(bmSvc)

	assertJSON := func(label string, v any, want string) {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal %s: %v", label, err)
		}
		if string(raw) != want {
			t.Fatalf("%s JSON = %s, want %s", label, raw, want)
		}
	}

	sites, err := apiSvc.ListSites(ctx, bookmark.ListSitesInput{})
	if err != nil {
		t.Fatalf("ListSites: %v", err)
	}
	assertJSON("ListSites", sites, "[]")

	searchRes, err := apiSvc.Search(ctx, bookmark.SearchInput{})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	assertJSON("Search", searchRes, `{"items":[],"total":0}`)

	inspected, err := apiSvc.InspectURL(ctx, "https://empty.dev/page")
	if err != nil {
		t.Fatalf("InspectURL: %v", err)
	}
	if !strings.Contains(mustMarshal(t, inspected), `"existingBookmarks":[]`) {
		t.Fatalf("InspectURL missing non-nil existingBookmarks array: %s", mustMarshal(t, inspected))
	}

	site, err := apiSvc.CreateBookmark(ctx, bookmark.CreateBookmarkInput{URL: "https://empty.dev", Title: "Empty"})
	if err != nil {
		t.Fatalf("CreateBookmark: %v", err)
	}
	siteJSON := mustMarshal(t, site)
	if !strings.Contains(siteJSON, `"ownTags":[]`) || !strings.Contains(siteJSON, `"inheritedTags":[]`) {
		t.Fatalf("CreateBookmark tags did not marshal as empty arrays: %s", siteJSON)
	}

	children, err := apiSvc.ListChildren(ctx, bookmark.ListChildrenInput{ParentID: site.ID})
	if err != nil {
		t.Fatalf("ListChildren: %v", err)
	}
	assertJSON("ListChildren", children, `{"items":[],"total":0}`)
}

func TestBookmarkService_EndToEnd(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head><title>Demo Portal</title><link rel="icon" href="/icon.svg"></head></html>`))
	})
	mux.HandleFunc("/icon.svg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"></svg>`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx := context.Background()
	database, err := db.OpenInMemory()
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	defer database.Close()

	tagSvc, err := tag.NewService(ctx, database)
	if err != nil {
		t.Fatalf("tag.NewService: %v", err)
	}
	fetcher := bookmark.NewHTMLFetcher(bookmark.FetcherOptions{
		IconsDir:         t.TempDir(),
		HTTPClient:       srv.Client(),
		IconFallbackURLs: []string{},
	})
	bmSvc, err := bookmark.NewService(database, tagSvc, bookmark.ServiceOptions{Fetcher: fetcher})
	if err != nil {
		t.Fatalf("bookmark.NewService: %v", err)
	}
	apiSvc := NewBookmarkService(bmSvc)

	meta, err := apiSvc.FetchPageMeta(ctx, srv.URL)
	if err != nil || meta.Title != "Demo Portal" || meta.FetchError != "" {
		t.Fatalf("FetchPageMeta = (%+v, %v)", meta, err)
	}
	iconRes, err := apiSvc.FetchFavicon(ctx, srv.URL)
	if err != nil || !strings.HasSuffix(iconRes.FaviconKey, ".svg") || iconRes.FetchError != "" {
		t.Fatalf("FetchFavicon = (%+v, %v)", iconRes, err)
	}

	site, err := apiSvc.CreateBookmark(ctx, bookmark.CreateBookmarkInput{
		URL:        srv.URL,
		Title:      meta.Title,
		FaviconKey: iconRes.FaviconKey,
		Tags:       []string{"portal"},
	})
	if err != nil || !site.IsSite() {
		t.Fatalf("CreateBookmark site = (%+v, %v)", site, err)
	}

	page, err := apiSvc.CreateBookmark(ctx, bookmark.CreateBookmarkInput{
		URL:   srv.URL + "/guide",
		Title: "Quick Guide",
		Tags:  []string{"docs"},
	})
	if err != nil || page.ParentID != site.ID {
		t.Fatalf("CreateBookmark page = (%+v, %v)", page, err)
	}

	if _, err := apiSvc.Update(ctx, bookmark.UpdateBookmarkInput{
		ID:          page.ID,
		URL:         page.URL,
		Title:       "Updated Guide",
		Description: "Ready",
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}

	got, err := apiSvc.Get(ctx, page.ID)
	if err != nil || got.Title != "Updated Guide" || len(got.InheritedTags) != 1 {
		t.Fatalf("Get = (%+v, %v)", got, err)
	}

	searchRes, err := apiSvc.Search(ctx, bookmark.SearchInput{Query: "Updated"})
	if err != nil || searchRes.Total != 1 || searchRes.Items[0].ID != page.ID {
		t.Fatalf("Search = (%+v, %v)", searchRes, err)
	}

	if err := apiSvc.Delete(ctx, site.ID, bookmark.DeleteOptions{}); !errors.Is(err, bookmark.ErrHasChildren) {
		t.Fatalf("Delete site with child err = %v, want ErrHasChildren", err)
	}
	if err := apiSvc.Delete(ctx, page.ID, bookmark.DeleteOptions{}); err != nil {
		t.Fatalf("Delete page: %v", err)
	}
	if err := apiSvc.Delete(ctx, site.ID, bookmark.DeleteOptions{}); err != nil {
		t.Fatalf("Delete empty site: %v", err)
	}
}

func mustMarshal(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return string(raw)
}
