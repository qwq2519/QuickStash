package bookmark

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const (
	defaultFetchTimeout    = 8 * time.Second
	defaultFallbackTimeout = 2500 * time.Millisecond
	defaultMaxHTMLBytes    = 512 << 10 // 512 KiB
	defaultMaxIconBytes    = 256 << 10 // 256 KiB
	defaultMaxRedirects    = 5
	maxTitleRunes          = 300
	maxBaseDescRunes       = 600
	maxKeywordItems        = 8
	maxKeywordsRunes       = 200
	fetcherUserAgent       = "Mozilla/5.0 (compatible; QuickStash/1.0)"
)

// defaultIconFallbackURLs are queried only when direct icon fetches fail on public domains.
var defaultIconFallbackURLs = []string{
	"https://icons.duckduckgo.com/ip3/%s.ico",
	"https://www.google.com/s2/favicons?domain=%s&sz=64",
}

// FetcherOptions configures the built-in lightweight HTML metadata and favicon fetcher.
type FetcherOptions struct {
	// IconsDir is QuickStashData/icons/. Leaving it empty skips saving favicons to disk.
	IconsDir        string
	Timeout         time.Duration
	FallbackTimeout time.Duration
	MaxHTMLBytes    int64
	MaxIconBytes    int64
	HTTPClient      *http.Client
	// IconFallbackURLs overrides external fallback templates (each expects one %s host).
	// Nil uses the built-in DuckDuckGo -> Google S2 fallbacks; an empty slice disables them.
	IconFallbackURLs []string
}

// HTMLFetcher implements MetaFetcher using streaming <head> parsing and three-tier
// favicon resolution (page <link> -> /favicon.ico -> public-domain external fallback).
type HTMLFetcher struct {
	iconsDir         string
	timeout          time.Duration
	fallbackTimeout  time.Duration
	maxHTMLBytes     int64
	maxIconBytes     int64
	client           *http.Client
	iconFallbackURLs []string
}

// NewHTMLFetcher constructs a lightweight HTTP MetaFetcher with safe resource limits.
func NewHTMLFetcher(opts FetcherOptions) *HTMLFetcher {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultFetchTimeout
	}
	fallbackTimeout := opts.FallbackTimeout
	if fallbackTimeout <= 0 {
		fallbackTimeout = defaultFallbackTimeout
	}
	maxHTML := opts.MaxHTMLBytes
	if maxHTML <= 0 {
		maxHTML = defaultMaxHTMLBytes
	}
	maxIcon := opts.MaxIconBytes
	if maxIcon <= 0 {
		maxIcon = defaultMaxIconBytes
	}

	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{
			CheckRedirect: func(_ *http.Request, via []*http.Request) error {
				if len(via) >= defaultMaxRedirects {
					return errors.New("stopped after too many redirects")
				}
				return nil
			},
		}
	}

	var fallbacks []string
	if opts.IconFallbackURLs == nil {
		fallbacks = slices.Clone(defaultIconFallbackURLs)
	} else {
		fallbacks = slices.Clone(opts.IconFallbackURLs)
	}

	return &HTMLFetcher{
		iconsDir:         strings.TrimSpace(opts.IconsDir),
		timeout:          timeout,
		fallbackTimeout:  fallbackTimeout,
		maxHTMLBytes:     maxHTML,
		maxIconBytes:     maxIcon,
		client:           client,
		iconFallbackURLs: fallbacks,
	}
}

// FetchPageMeta extracts title and rich description from the page's HTML <head>
// without downloading favicons or writing to disk. Network or parse failures populate
// FetchError instead of returning a hard error so saving is never blocked.
func (f *HTMLFetcher) FetchPageMeta(ctx context.Context, parsed ParsedURL) (PageMeta, error) {
	meta := PageMeta{
		NormalizedURL: parsed.NormalizedURL,
		Domain:        parsed.Domain,
		SiteURL:       parsed.SiteURL,
	}

	pageMeta, _, fetchErr := f.fetchPageHead(ctx, parsed.NormalizedURL)
	if fetchErr != nil {
		meta.FetchError = fetchErr.Error()
		return meta, nil
	}

	meta.Title = truncateRunes(collapseSpaces(cmp.Or(pageMeta.title, pageMeta.ogTitle, pageMeta.twitterTitle)), maxTitleRunes)
	meta.Description = composeDescription(meta.Title, pageMeta)
	return meta, nil
}

// --- Service Entry Points ---

// FetchPageMeta validates rawURL and performs best-effort HTML <head> title/description extraction.
func (s *Service) FetchPageMeta(ctx context.Context, rawURL string) (PageMeta, error) {
	parsed, err := NormalizeURL(rawURL)
	if err != nil {
		return PageMeta{}, err
	}
	if s.fetcher == nil {
		return PageMeta{
			NormalizedURL: parsed.NormalizedURL,
			Domain:        parsed.Domain,
			SiteURL:       parsed.SiteURL,
			FetchError:    "metadata fetcher is not configured",
		}, nil
	}
	return s.fetcher.FetchPageMeta(ctx, parsed)
}

// --- HTML Head Fetching & Streaming Parse ---

type headMetadata struct {
	title        string
	ogTitle      string
	twitterTitle string
	description  string
	ogDesc       string
	twitterDesc  string
	siteName     string
	author       string
	published    string
	keywords     string
	iconLinks    []iconCandidate
}

type iconCandidate struct {
	href     string
	priority int // lower is higher priority (0: standard icon, 1: apple-touch-icon)
}

func (f *HTMLFetcher) fetchPageHead(ctx context.Context, rawURL string) (headMetadata, *url.URL, error) {
	reqCtx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return headMetadata{}, nil, err
	}
	req.Header.Set("User-Agent", fetcherUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.1")

	resp, err := f.client.Do(req)
	if err != nil {
		return headMetadata{}, nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return headMetadata{}, resp.Request.URL, fmt.Errorf("http status %d", resp.StatusCode)
	}
	if ct := strings.ToLower(resp.Header.Get("Content-Type")); ct != "" &&
		!strings.Contains(ct, "text/html") &&
		!strings.Contains(ct, "application/xhtml+xml") {
		return headMetadata{}, resp.Request.URL, fmt.Errorf("non-html content type %q", resp.Header.Get("Content-Type"))
	}

	limited := io.LimitReader(resp.Body, f.maxHTMLBytes)
	// Decode legacy encodings (e.g. GBK/GB2312/Shift-JIS) into UTF-8 while keeping raw reads bounded.
	var reader io.Reader = limited
	if decoded, err := charset.NewReader(limited, resp.Header.Get("Content-Type")); err == nil {
		reader = decoded
	}
	parsed := parseHeadMetadata(reader)
	return parsed, resp.Request.URL, nil
}

// parseHeadMetadata streams tokens from <head> and stops as soon as </head> or <body>
// is reached, avoiding full DOM construction for large pages.
func parseHeadMetadata(r io.Reader) headMetadata {
	var (
		meta    headMetadata
		inTitle bool
		titleSb strings.Builder
	)
	z := html.NewTokenizer(r)

	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			if inTitle && meta.title == "" {
				meta.title = titleSb.String()
			}
			return meta

		case html.TextToken:
			if inTitle {
				titleSb.Write(z.Text())
			}

		case html.EndTagToken:
			nameBytes, _ := z.TagName()
			switch string(nameBytes) {
			case "title":
				if inTitle {
					inTitle = false
					if meta.title == "" {
						meta.title = titleSb.String()
					}
				}
			case "head":
				return meta
			}

		case html.StartTagToken, html.SelfClosingTagToken:
			nameBytes, hasAttr := z.TagName()
			tagName := string(nameBytes)
			switch tagName {
			case "body":
				return meta
			case "title":
				if tt == html.StartTagToken && meta.title == "" {
					inTitle = true
					titleSb.Reset()
				}
			case "meta":
				if hasAttr {
					consumeMetaTag(&meta, readTagAttrs(z))
				}
			case "link":
				if hasAttr {
					consumeLinkTag(&meta, readTagAttrs(z))
				}
			}
		}
	}
}

func readTagAttrs(z *html.Tokenizer) map[string]string {
	attrs := make(map[string]string, 4)
	for {
		k, v, more := z.TagAttr()
		if len(k) > 0 {
			attrs[strings.ToLower(string(k))] = string(v)
		}
		if !more {
			return attrs
		}
	}
}

func consumeMetaTag(meta *headMetadata, attrs map[string]string) {
	content := strings.TrimSpace(attrs["content"])
	if content == "" {
		return
	}
	key := strings.ToLower(cmp.Or(attrs["property"], attrs["name"]))
	switch key {
	case "og:title":
		meta.ogTitle = cmp.Or(meta.ogTitle, content)
	case "twitter:title":
		meta.twitterTitle = cmp.Or(meta.twitterTitle, content)
	case "description":
		meta.description = cmp.Or(meta.description, content)
	case "og:description":
		meta.ogDesc = cmp.Or(meta.ogDesc, content)
	case "twitter:description":
		meta.twitterDesc = cmp.Or(meta.twitterDesc, content)
	case "og:site_name":
		meta.siteName = cmp.Or(meta.siteName, content)
	case "author", "article:author":
		meta.author = cmp.Or(meta.author, content)
	case "article:published_time", "date":
		meta.published = cmp.Or(meta.published, content)
	case "keywords":
		meta.keywords = cmp.Or(meta.keywords, content)
	}
}

func consumeLinkTag(meta *headMetadata, attrs map[string]string) {
	href := strings.TrimSpace(attrs["href"])
	if href == "" {
		return
	}
	rel := strings.ToLower(attrs["rel"])
	for token := range strings.FieldsSeq(rel) {
		switch token {
		case "icon":
			meta.iconLinks = append(meta.iconLinks, iconCandidate{href: href, priority: 0})
			return
		case "apple-touch-icon", "apple-touch-icon-precomposed":
			meta.iconLinks = append(meta.iconLinks, iconCandidate{href: href, priority: 1})
			return
		}
	}
}

// composeDescription combines the core description with optional structured <head>
// extras so the user can review and trim them directly inside the description field.
func composeDescription(title string, meta headMetadata) string {
	baseDesc := truncateRunes(collapseSpaces(cmp.Or(meta.description, meta.ogDesc, meta.twitterDesc)), maxBaseDescRunes)

	var summaryParts []string
	if siteName := collapseSpaces(meta.siteName); siteName != "" && !strings.EqualFold(siteName, title) {
		summaryParts = append(summaryParts, "站点: "+truncateRunes(siteName, 80))
	}
	if author := collapseSpaces(meta.author); author != "" {
		summaryParts = append(summaryParts, "作者: "+truncateRunes(author, 80))
	}
	if date := extractDatePrefix(meta.published); date != "" {
		summaryParts = append(summaryParts, "日期: "+date)
	}

	var extraLines []string
	if len(summaryParts) > 0 {
		extraLines = append(extraLines, strings.Join(summaryParts, " | "))
	}
	if kw := formatKeywords(meta.keywords); kw != "" {
		extraLines = append(extraLines, "关键词: "+kw)
	}

	if len(extraLines) == 0 {
		return baseDesc
	}
	extraBlock := strings.Join(extraLines, "\n")
	if baseDesc == "" {
		return extraBlock
	}
	return baseDesc + "\n\n" + extraBlock
}

// --- Small Text Helpers ---

func extractDatePrefix(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) < 10 {
		return ""
	}
	date := s[:10]
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return ""
	}
	return date
}

func formatKeywords(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	seen := make(map[string]struct{}, maxKeywordItems)
	parts := make([]string, 0, maxKeywordItems)
	for seg := range strings.SplitSeq(raw, ",") {
		kw := collapseSpaces(seg)
		if kw == "" {
			continue
		}
		lower := strings.ToLower(kw)
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		parts = append(parts, kw)
		if len(parts) >= maxKeywordItems {
			break
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return truncateRunes(strings.Join(parts, ", "), maxKeywordsRunes)
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var count int
	for i := range s {
		if count == maxRunes {
			return strings.TrimSpace(s[:i])
		}
		count++
	}
	return s
}
