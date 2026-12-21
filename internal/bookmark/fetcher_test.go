package bookmark

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// minimalPNG is a valid 1x1 transparent PNG so http.DetectContentType identifies image/png.
var minimalPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82,
}

var minimalICO = []byte{0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x01, 0x01}

func TestHTMLFetcher_SeparateMetaAndFavicon(t *testing.T) {
	var iconRequests atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/article", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html>
<html>
<head>
  <title>  QuickStash   桌面指南  </title>
  <meta name="description" content="轻量级本地书签与媒体整理工具。">
  <meta property="og:site_name" content="QuickStash Docs">
  <meta name="author" content="alice">
  <meta property="article:published_time" content="2026-12-21T10:00:00Z">
  <meta name="keywords" content="Go, SQLite, go, 书签, 桌面工具">
  <link rel="apple-touch-icon" href="/assets/touch.png">
  <link rel="icon" href="assets/icon.png">
</head>
<body><title>Body title must be ignored</title></body>
</html>`))
	})
	mux.HandleFunc("/assets/icon.png", func(w http.ResponseWriter, r *http.Request) {
		iconRequests.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(minimalPNG)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	iconsDir := t.TempDir()
	fetcher := NewHTMLFetcher(FetcherOptions{
		IconsDir:         iconsDir,
		HTTPClient:       srv.Client(),
		IconFallbackURLs: []string{},
	})

	parsed, err := NormalizeURL(srv.URL + "/article")
	if err != nil {
		t.Fatalf("NormalizeURL: %v", err)
	}

	// FetchPageMeta extracts rich head metadata without touching icons or disk.
	meta, err := fetcher.FetchPageMeta(context.Background(), parsed)
	if err != nil || meta.FetchError != "" {
		t.Fatalf("FetchPageMeta = (%+v, %v)", meta, err)
	}
	if meta.Title != "QuickStash 桌面指南" {
		t.Errorf("Title = %q, want %q", meta.Title, "QuickStash 桌面指南")
	}
	wantDesc := "轻量级本地书签与媒体整理工具。\n\n站点: QuickStash Docs | 作者: alice | 日期: 2026-12-21\n关键词: Go, SQLite, 书签, 桌面工具"
	if meta.Description != wantDesc {
		t.Errorf("Description =\n%q\nwant:\n%q", meta.Description, wantDesc)
	}
	if iconRequests.Load() != 0 {
		t.Fatalf("FetchPageMeta must not download icons, got %d requests", iconRequests.Load())
	}

	// FetchFavicon independently downloads and atomically saves the icon.
	iconRes, err := fetcher.FetchFavicon(context.Background(), parsed)
	if err != nil || iconRes.FetchError != "" {
		t.Fatalf("FetchFavicon = (%+v, %v)", iconRes, err)
	}
	if !strings.HasSuffix(iconRes.FaviconKey, ".png") || iconRequests.Load() != 1 {
		t.Fatalf("unexpected FaviconResult (reqs=%d): %+v", iconRequests.Load(), iconRes)
	}
	saved, err := os.ReadFile(filepath.Join(iconsDir, iconRes.FaviconKey))
	if err != nil || !bytes.Equal(saved, minimalPNG) {
		t.Fatalf("saved icon mismatch: err=%v len=%d", err, len(saved))
	}
}

func TestHTMLFetcher_OGFallbackRedirectAndDefaultFavicon(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/old", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/new/page", http.StatusFound)
	})
	mux.HandleFunc("/new/page", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head>
			<meta property="og:title" content="OG Title">
			<meta property="og:description" content="OG Desc">
			<meta property="og:site_name" content="OG Title">
		</head><body>ok</body></html>`))
	})
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/x-icon")
		_, _ = w.Write(minimalICO)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	iconsDir := t.TempDir()
	fetcher := NewHTMLFetcher(FetcherOptions{
		IconsDir:         iconsDir,
		HTTPClient:       srv.Client(),
		IconFallbackURLs: []string{},
	})

	parsed, _ := NormalizeURL(srv.URL + "/old")
	meta, err := fetcher.FetchPageMeta(context.Background(), parsed)
	if err != nil {
		t.Fatalf("FetchPageMeta: %v", err)
	}
	if meta.Title != "OG Title" {
		t.Errorf("Title = %q, want OG Title", meta.Title)
	}
	// og:site_name matching Title must not be duplicated into description extras.
	if meta.Description != "OG Desc" {
		t.Errorf("Description = %q, want plain %q", meta.Description, "OG Desc")
	}

	iconRes, err := fetcher.FetchFavicon(context.Background(), parsed)
	if err != nil || !strings.HasSuffix(iconRes.FaviconKey, ".ico") {
		t.Fatalf("FetchFavicon = (%+v, %v), want .ico from /favicon.ico fallback", iconRes, err)
	}
}

func TestHTMLFetcher_ExternalIconFallbackSkipsPrivateAndWorksOnPublicDomain(t *testing.T) {
	var fallbackHits atomic.Int32
	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackHits.Add(1)
		if r.URL.Query().Get("domain") == "example.com" {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(minimalPNG)
			return
		}
		http.NotFound(w, r)
	}))
	defer fallbackSrv.Close()

	// Target server returns 403 for both page and /favicon.ico (simulating Cloudflare block).
	blockedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "blocked", http.StatusForbidden)
	}))
	defer blockedSrv.Close()

	iconsDir := t.TempDir()
	fetcher := NewHTMLFetcher(FetcherOptions{
		IconsDir:         iconsDir,
		HTTPClient:       blockedSrv.Client(),
		FallbackTimeout:  time.Second,
		IconFallbackURLs: []string{fallbackSrv.URL + "/icon?domain=%s"},
	})

	// 1. Private IP host (127.0.0.1:xxxx from httptest) must NEVER call external fallback.
	localParsed, _ := NormalizeURL(blockedSrv.URL + "/secret")
	localIcon, err := fetcher.FetchFavicon(context.Background(), localParsed)
	if err != nil {
		t.Fatalf("FetchFavicon local: %v", err)
	}
	if localIcon.FetchError == "" || localIcon.FaviconKey != "" {
		t.Fatalf("expected degraded localIcon without key, got %+v", localIcon)
	}
	if fallbackHits.Load() != 0 {
		t.Fatalf("external fallback must not be called for local IP, got %d hits", fallbackHits.Load())
	}

	// 2. Public domain triggers external fallback cleanly when direct fetches fail.
	publicParsed := ParsedURL{
		NormalizedURL: blockedSrv.URL + "/blocked",
		Domain:        "example.com",
		SiteURL:       "https://example.com",
	}
	publicIcon, err := fetcher.FetchFavicon(context.Background(), publicParsed)
	if err != nil {
		t.Fatalf("FetchFavicon public: %v", err)
	}
	if publicIcon.FetchError != "" || !strings.HasSuffix(publicIcon.FaviconKey, ".png") || fallbackHits.Load() != 1 {
		t.Fatalf("expected public domain icon from fallback (hits=%d), got %+v", fallbackHits.Load(), publicIcon)
	}
}

func TestHTMLFetcher_DegradationRejectsInvalidIconNonHTMLAndTimeout(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/pdf", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte("%PDF-1.7"))
	})
	mux.HandleFunc("/fake-icon-page", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head><title>FakeIcon</title><link rel="icon" href="/bad.ico"></head></html>`))
	})
	mux.HandleFunc("/bad.ico", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>404 Not Found</body></html>"))
	})
	mux.HandleFunc("/oversized-icon", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head><title>BigIcon</title><link rel="icon" href="/big.png"></head></html>`))
	})
	mux.HandleFunc("/big.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(minimalPNG)
		_, _ = w.Write(bytes.Repeat([]byte{0x00}, 2048))
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(500 * time.Millisecond):
			_, _ = w.Write([]byte("<html><head><title>Late</title></head></html>"))
		case <-r.Context().Done():
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	iconsDir := t.TempDir()
	fetcher := NewHTMLFetcher(FetcherOptions{
		IconsDir:         iconsDir,
		Timeout:          80 * time.Millisecond,
		MaxIconBytes:     128,
		HTTPClient:       srv.Client(),
		IconFallbackURLs: []string{},
	})

	pdfParsed, _ := NormalizeURL(srv.URL + "/pdf")
	if pdfMeta, err := fetcher.FetchPageMeta(context.Background(), pdfParsed); err != nil || pdfMeta.FetchError == "" {
		t.Fatalf("PDF FetchPageMeta = (%+v, %v), want non-blocking FetchError", pdfMeta, err)
	}

	fakeParsed, _ := NormalizeURL(srv.URL + "/fake-icon-page")
	if fakeIcon, err := fetcher.FetchFavicon(context.Background(), fakeParsed); err != nil || fakeIcon.FaviconKey != "" || fakeIcon.FetchError == "" {
		t.Fatalf("fake icon FetchFavicon = (%+v, %v), want empty key + FetchError", fakeIcon, err)
	}

	bigParsed, _ := NormalizeURL(srv.URL + "/oversized-icon")
	if bigIcon, err := fetcher.FetchFavicon(context.Background(), bigParsed); err != nil || bigIcon.FaviconKey != "" || bigIcon.FetchError == "" {
		t.Fatalf("oversized icon FetchFavicon = (%+v, %v), want empty key + FetchError", bigIcon, err)
	}

	slowParsed, _ := NormalizeURL(srv.URL + "/slow")
	if slowMeta, err := fetcher.FetchPageMeta(context.Background(), slowParsed); err != nil || slowMeta.FetchError == "" {
		t.Fatalf("slow FetchPageMeta = (%+v, %v), want timeout FetchError", slowMeta, err)
	}
}

func TestService_FetchPageMetaAndFetchFavicon(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head><title>Local App</title><link rel="icon" href="/icon.svg"></head></html>`))
	})
	mux.HandleFunc("/icon.svg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"></svg>`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	fetcher := NewHTMLFetcher(FetcherOptions{
		IconsDir:         t.TempDir(),
		HTTPClient:       srv.Client(),
		IconFallbackURLs: []string{},
	})

	ctx := context.Background()
	svc, _, _ := newTestService(t, ServiceOptions{Fetcher: fetcher})

	if _, err := svc.FetchPageMeta(ctx, "javascript:alert(1)"); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("FetchPageMeta invalid URL err = %v, want ErrInvalidURL", err)
	}
	if _, err := svc.FetchFavicon(ctx, "javascript:alert(1)"); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("FetchFavicon invalid URL err = %v, want ErrInvalidURL", err)
	}

	meta, err := svc.FetchPageMeta(ctx, srv.URL)
	if err != nil || meta.Title != "Local App" || meta.FetchError != "" {
		t.Fatalf("FetchPageMeta = (%+v, %v)", meta, err)
	}

	iconRes, err := svc.FetchFavicon(ctx, srv.URL)
	if err != nil || !strings.HasSuffix(iconRes.FaviconKey, ".svg") || iconRes.FetchError != "" {
		t.Fatalf("FetchFavicon = (%+v, %v)", iconRes, err)
	}
}
