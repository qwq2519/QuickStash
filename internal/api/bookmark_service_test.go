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
				{"Create", func() error { _, err := tc.svc.Create(ctx, bookmark.CreateInput{}); return err }()},
				{"Get", func() error { _, err := tc.svc.Get(ctx, 1); return err }()},
				{"Update", func() error { _, err := tc.svc.Update(ctx, bookmark.UpdateInput{}); return err }()},
				{"Delete", tc.svc.Delete(ctx, 1)},
				{"List", func() error { _, err := tc.svc.List(ctx, bookmark.ListInput{}); return err }()},
				{"FetchPageMeta", func() error { _, err := tc.svc.FetchPageMeta(ctx, "https://go.dev"); return err }()},
				{"RefreshDomainIcon", tc.svc.RefreshDomainIcon(ctx, "go.dev")},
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

	bmSvc, err := bookmark.NewService(database, bookmark.ServiceOptions{})
	if err != nil {
		t.Fatalf("bookmark.NewService: %v", err)
	}
	apiSvc := NewBookmarkService(bmSvc)

	items, err := apiSvc.List(ctx, bookmark.ListInput{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	assertJSON(t, "List", items, "[]")

	inspected, err := apiSvc.InspectURL(ctx, "https://empty.dev/page")
	if err != nil {
		t.Fatalf("InspectURL: %v", err)
	}
	if !strings.Contains(mustMarshal(t, inspected), `"existingBookmarks":[]`) {
		t.Fatalf("InspectURL missing non-nil existingBookmarks array: %s", mustMarshal(t, inspected))
	}

	created, err := apiSvc.Create(ctx, bookmark.CreateInput{URL: "https://empty.dev/a", Title: "Empty"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !strings.Contains(mustMarshal(t, created), `"tags":[]`) {
		t.Fatalf("Create tags did not marshal as empty array: %s", mustMarshal(t, created))
	}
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

	iconsDir := t.TempDir()
	fetcher := bookmark.NewHTMLFetcher(bookmark.FetcherOptions{
		IconsDir:         iconsDir,
		HTTPClient:       srv.Client(),
		IconFallbackURLs: []string{},
	})
	var iconEvents []bookmark.DomainIconUpdatedEvent
	bmSvc, err := bookmark.NewService(database, bookmark.ServiceOptions{
		Fetcher:  fetcher,
		IconsDir: iconsDir,
		OnDomainIconUpdated: func(ev bookmark.DomainIconUpdatedEvent) {
			iconEvents = append(iconEvents, ev)
		},
	})
	if err != nil {
		t.Fatalf("bookmark.NewService: %v", err)
	}
	apiSvc := NewBookmarkService(bmSvc)

	meta, err := apiSvc.FetchPageMeta(ctx, srv.URL)
	if err != nil || meta.Title != "Demo Portal" || meta.FetchError != "" {
		t.Fatalf("FetchPageMeta = (%+v, %v)", meta, err)
	}

	b1, err := apiSvc.Create(ctx, bookmark.CreateInput{
		URL:   srv.URL + "/guide",
		Title: meta.Title,
		Tags:  []string{"Portal", "Docs"},
	})
	if err != nil || !strings.HasSuffix(b1.DomainIconKey, ".svg") || len(b1.Tags) != 2 {
		t.Fatalf("Create b1 = (%+v, %v)", b1, err)
	}

	if err := apiSvc.RefreshDomainIcon(ctx, b1.Domain); err != nil {
		t.Fatalf("RefreshDomainIcon: %v", err)
	}
	if len(iconEvents) != 2 || !strings.HasSuffix(iconEvents[1].IconKey, ".svg") {
		t.Fatalf("iconEvents = %+v, want 2 svg events", iconEvents)
	}

	if _, err := apiSvc.Update(ctx, bookmark.UpdateInput{
		ID:          b1.ID,
		URL:         b1.URL,
		Title:       "Updated Guide",
		Description: "Ready",
		Tags:        []string{"docs"},
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}

	got, err := apiSvc.Get(ctx, b1.ID)
	if err != nil || got.Title != "Updated Guide" || len(got.Tags) != 1 || got.Tags[0].Name != "docs" {
		t.Fatalf("Get = (%+v, %v)", got, err)
	}

	listed, err := apiSvc.List(ctx, bookmark.ListInput{Query: "Updated"})
	if err != nil || len(listed) != 1 || listed[0].ID != b1.ID {
		t.Fatalf("List = (%+v, %v)", listed, err)
	}

	if err := apiSvc.Delete(ctx, b1.ID); err != nil {
		t.Fatalf("Delete: %v", err)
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

func assertJSON(t *testing.T, label string, v any, want string) {
	t.Helper()
	if got := mustMarshal(t, v); got != want {
		t.Fatalf("%s JSON = %s, want %s", label, got, want)
	}
}
