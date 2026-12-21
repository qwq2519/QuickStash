package bookmark

import (
	"errors"
	"testing"
)

func TestNormalizeURL_Valid(t *testing.T) {
	tests := []struct {
		name           string
		raw            string
		wantNormalized string
		wantDomain     string
		wantSiteURL    string
	}{
		{
			name:           "bare domain auto-prepends https",
			raw:            "github.com/egoist/mygo",
			wantNormalized: "https://github.com/egoist/mygo",
			wantDomain:     "github.com",
			wantSiteURL:    "https://github.com",
		},
		{
			name:           "uppercase scheme and host with trailing root slash",
			raw:            "  HTTPS://Example.COM/  ",
			wantNormalized: "https://example.com",
			wantDomain:     "example.com",
			wantSiteURL:    "https://example.com",
		},
		{
			name:           "www prefix merged into domain while keeping page url host",
			raw:            "https://www.GitHub.com/golang/go/",
			wantNormalized: "https://www.github.com/golang/go",
			wantDomain:     "github.com",
			wantSiteURL:    "https://github.com",
		},
		{
			name:           "non-www subdomain stays distinct",
			raw:            "https://docs.github.com/en/get-started/",
			wantNormalized: "https://docs.github.com/en/get-started",
			wantDomain:     "docs.github.com",
			wantSiteURL:    "https://docs.github.com",
		},
		{
			name:           "www.com edge case is not collapsed",
			raw:            "https://www.com/about",
			wantNormalized: "https://www.com/about",
			wantDomain:     "www.com",
			wantSiteURL:    "https://www.com",
		},
		{
			name:           "default ports stripped for http and https",
			raw:            "http://example.com:80/docs/",
			wantNormalized: "http://example.com/docs",
			wantDomain:     "example.com",
			wantSiteURL:    "http://example.com",
		},
		{
			name:           "https default port 443 stripped",
			raw:            "https://www.example.com:443/",
			wantNormalized: "https://www.example.com",
			wantDomain:     "example.com",
			wantSiteURL:    "https://example.com",
		},
		{
			name:           "non-default port kept in domain for local services",
			raw:            "http://localhost:5173/bookmarks/",
			wantNormalized: "http://localhost:5173/bookmarks",
			wantDomain:     "localhost:5173",
			wantSiteURL:    "http://localhost:5173",
		},
		{
			name:           "bare host with port auto-prepends https",
			raw:            "localhost:3000/dashboard",
			wantNormalized: "https://localhost:3000/dashboard",
			wantDomain:     "localhost:3000",
			wantSiteURL:    "https://localhost:3000",
		},
		{
			name:           "ipv4 with custom port",
			raw:            "http://192.168.1.10:8080/ui/",
			wantNormalized: "http://192.168.1.10:8080/ui",
			wantDomain:     "192.168.1.10:8080",
			wantSiteURL:    "http://192.168.1.10:8080",
		},
		{
			name:           "ipv6 literal with custom port",
			raw:            "http://[::1]:8080/api/",
			wantNormalized: "http://[::1]:8080/api",
			wantDomain:     "[::1]:8080",
			wantSiteURL:    "http://[::1]:8080",
		},
		{
			name:           "fqdn trailing dot stripped",
			raw:            "https://www.example.com./page",
			wantNormalized: "https://www.example.com/page",
			wantDomain:     "example.com",
			wantSiteURL:    "https://example.com",
		},
		{
			name:           "tracking params removed and business params sorted",
			raw:            "https://example.com/post?b=2&utm_source=twitter&UTM_Medium=social&fbclid=xyz&spm=1.2&a=1",
			wantNormalized: "https://example.com/post?a=1&b=2",
			wantDomain:     "example.com",
			wantSiteURL:    "https://example.com",
		},
		{
			name:           "only tracking params leaves clean url without question mark",
			raw:            "https://example.com/post/?utm_campaign=launch&gclid=123",
			wantNormalized: "https://example.com/post",
			wantDomain:     "example.com",
			wantSiteURL:    "https://example.com",
		},
		{
			name:           "empty fragment removed while spa route fragment preserved",
			raw:            "https://app.example.com/#/settings/profile",
			wantNormalized: "https://app.example.com#/settings/profile",
			wantDomain:     "app.example.com",
			wantSiteURL:    "https://app.example.com",
		},
		{
			name:           "dangling question mark stripped",
			raw:            "https://example.com/post?",
			wantNormalized: "https://example.com/post",
			wantDomain:     "example.com",
			wantSiteURL:    "https://example.com",
		},
		{
			name:           "empty hash stripped cleanly",
			raw:            "https://example.com/page#",
			wantNormalized: "https://example.com/page",
			wantDomain:     "example.com",
			wantSiteURL:    "https://example.com",
		},
		{
			name:           "explicit scheme allows single-label intranet host",
			raw:            "http://nas/files",
			wantNormalized: "http://nas/files",
			wantDomain:     "nas",
			wantSiteURL:    "http://nas",
		},
		{
			name:           "unicode path preserved",
			raw:            "https://zh.wikipedia.org/wiki/书签",
			wantNormalized: "https://zh.wikipedia.org/wiki/%E4%B9%A6%E7%AD%BE",
			wantDomain:     "zh.wikipedia.org",
			wantSiteURL:    "https://zh.wikipedia.org",
		},
		{
			name:           "protocol-relative url defaults to https",
			raw:            "//www.example.org/test/",
			wantNormalized: "https://www.example.org/test",
			wantDomain:     "example.org",
			wantSiteURL:    "https://example.org",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeURL(tc.raw)
			if err != nil {
				t.Fatalf("NormalizeURL(%q) unexpected error: %v", tc.raw, err)
			}
			if got.NormalizedURL != tc.wantNormalized {
				t.Errorf("NormalizedURL = %q, want %q", got.NormalizedURL, tc.wantNormalized)
			}
			if got.Domain != tc.wantDomain {
				t.Errorf("Domain = %q, want %q", got.Domain, tc.wantDomain)
			}
			if got.SiteURL != tc.wantSiteURL {
				t.Errorf("SiteURL = %q, want %q", got.SiteURL, tc.wantSiteURL)
			}
		})
	}
}

func TestNormalizeURL_Invalid(t *testing.T) {
	invalidInputs := []struct {
		name string
		raw  string
	}{
		{name: "empty", raw: ""},
		{name: "whitespace only", raw: "   \t  "},
		{name: "control character newline", raw: "https://example.com/\nfoo"},
		{name: "javascript scheme", raw: "javascript:alert(1)"},
		{name: "mailto scheme", raw: "mailto:user@example.com"},
		{name: "file scheme", raw: "file:///C:/Windows/System32"},
		{name: "ftp scheme", raw: "ftp://files.example.com/a.zip"},
		{name: "missing host", raw: "https:///just/a/path"},
		{name: "plain word without scheme or dot", raw: "hello"},
		{name: "host with space", raw: "https://exa mple.com"},
		{name: "double dot in host", raw: "https://a..example.com"},
		{name: "leading dot in host", raw: "https://.example.com"},
		{name: "port out of range", raw: "https://example.com:70000"},
		{name: "port zero", raw: "https://example.com:0"},
	}

	for _, tc := range invalidInputs {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeURL(tc.raw)
			if !errors.Is(err, ErrInvalidURL) {
				t.Fatalf("NormalizeURL(%q) = (%+v, %v), want ErrInvalidURL", tc.raw, got, err)
			}
		})
	}
}

func TestNormalizeURL_QueryOrderIdempotent(t *testing.T) {
	a, err := NormalizeURL("https://example.com/search?page=2&q=go&utm_source=a")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	b, err := NormalizeURL("https://example.com/search/?q=go&fbclid=zzz&page=2")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if a.NormalizedURL != b.NormalizedURL {
		t.Errorf("expected identical normalized URLs, got %q vs %q", a.NormalizedURL, b.NormalizedURL)
	}
}

func TestNormalizeURL_IsRootURL(t *testing.T) {
	tests := []struct {
		raw      string
		wantRoot bool
	}{
		{raw: "github.com", wantRoot: true},
		{raw: "https://www.github.com/", wantRoot: true},
		{raw: "http://localhost:3000/?utm_source=test#", wantRoot: true},
		{raw: "https://github.com/egoist/mygo", wantRoot: false},
		{raw: "https://example.com/?q=1", wantRoot: false},
		{raw: "https://app.example.com/#/settings", wantRoot: false},
	}
	for _, tc := range tests {
		got, err := NormalizeURL(tc.raw)
		if err != nil {
			t.Fatalf("NormalizeURL(%q): %v", tc.raw, err)
		}
		if got.IsRootURL != tc.wantRoot {
			t.Errorf("NormalizeURL(%q).IsRootURL = %v, want %v", tc.raw, got.IsRootURL, tc.wantRoot)
		}
	}
}
