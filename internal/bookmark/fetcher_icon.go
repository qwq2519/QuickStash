package bookmark

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// FetchFavicon resolves and atomically saves a site/page favicon under IconsDir using
// three-tier fallback (page <link> -> /favicon.ico -> public-domain external services).
// Failures populate FetchError instead of returning a hard error.
func (f *HTMLFetcher) FetchFavicon(ctx context.Context, parsed ParsedURL) (FaviconResult, error) {
	res := FaviconResult{
		NormalizedURL: parsed.NormalizedURL,
		Domain:        parsed.Domain,
	}
	if f.iconsDir == "" {
		res.FetchError = "icons directory is not configured"
		return res, nil
	}

	pageMeta, finalURL, headErr := f.fetchPageHead(ctx, parsed.NormalizedURL)
	baseURL := finalURL
	if baseURL == nil {
		baseURL, _ = url.Parse(parsed.NormalizedURL)
	}

	if key := f.fetchAndSaveFavicon(ctx, parsed.Domain, baseURL, pageMeta.iconLinks); key != "" {
		res.FaviconKey = key
		return res, nil
	}

	if headErr != nil {
		res.FetchError = headErr.Error()
	} else {
		res.FetchError = "favicon not found"
	}
	return res, nil
}

// --- Three-Tier Favicon Fetching & Atomic Disk Save ---

func (f *HTMLFetcher) fetchAndSaveFavicon(ctx context.Context, domain string, baseURL *url.URL, pageIcons []iconCandidate) string {
	directURLs := buildDirectIconURLs(baseURL, pageIcons)
	for _, iconURL := range directURLs {
		if key := f.tryDownloadAndSaveIcon(ctx, domain, iconURL, f.timeout); key != "" {
			return key
		}
	}

	// Tier 3: external public icon fallbacks (strictly skipped for localhost, IPs, and intranet hosts).
	host := extractHostname(domain)
	if !isPublicDomainHost(host) {
		return ""
	}
	escapedHost := url.QueryEscape(host)
	for _, tmpl := range f.iconFallbackURLs {
		fallbackURL := fmt.Sprintf(tmpl, escapedHost)
		if key := f.tryDownloadAndSaveIcon(ctx, domain, fallbackURL, f.fallbackTimeout); key != "" {
			return key
		}
	}
	return ""
}

func buildDirectIconURLs(baseURL *url.URL, pageIcons []iconCandidate) []string {
	if baseURL == nil {
		return nil
	}
	var (
		urls []string
		seen = make(map[string]struct{})
	)
	add := func(raw string) {
		ref, err := url.Parse(raw)
		if err != nil {
			return
		}
		resolved := baseURL.ResolveReference(ref)
		if resolved.Scheme != "http" && resolved.Scheme != "https" {
			return
		}
		str := resolved.String()
		if _, dup := seen[str]; dup {
			return
		}
		seen[str] = struct{}{}
		urls = append(urls, str)
	}

	// Standard <link rel="icon"> candidates first, then apple-touch-icon, then /favicon.ico.
	for _, prio := range []int{0, 1} {
		for _, c := range pageIcons {
			if c.priority == prio {
				add(c.href)
			}
		}
	}
	add("/favicon.ico")
	return urls
}

func (f *HTMLFetcher) tryDownloadAndSaveIcon(ctx context.Context, domain, iconURL string, timeout time.Duration) string {
	data, ext, ok := f.downloadIcon(ctx, iconURL, timeout)
	if !ok {
		return ""
	}
	key := buildFaviconKey(domain, ext)
	if err := writeFileAtomic(filepath.Join(f.iconsDir, key), data); err != nil {
		return ""
	}
	return key
}

func (f *HTMLFetcher) downloadIcon(ctx context.Context, iconURL string, timeout time.Duration) ([]byte, string, bool) {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, iconURL, nil)
	if err != nil {
		return nil, "", false
	}
	req.Header.Set("User-Agent", fetcherUserAgent)

	resp, err := f.client.Do(req)
	if err != nil {
		return nil, "", false
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", false
	}

	// Read 1 extra byte to reject oversized icon files cleanly instead of saving truncated bytes.
	data, err := io.ReadAll(io.LimitReader(resp.Body, f.maxIconBytes+1))
	if err != nil || len(data) == 0 || int64(len(data)) > f.maxIconBytes {
		return nil, "", false
	}

	ext, ok := detectIconExt(resp.Header.Get("Content-Type"), data)
	if !ok {
		return nil, "", false
	}
	return data, ext, true
}

func detectIconExt(contentType string, data []byte) (string, bool) {
	baseCT, _, _ := strings.Cut(contentType, ";")
	ct := strings.ToLower(strings.TrimSpace(baseCT))
	sniff := strings.ToLower(http.DetectContentType(data))

	// Reject HTML error pages returned with 200 OK.
	if ct == "text/html" || strings.HasPrefix(sniff, "text/html") {
		return "", false
	}

	switch sniff {
	case "image/png":
		return ".png", true
	case "image/webp":
		return ".webp", true
	case "image/jpeg":
		return ".jpg", true
	case "image/gif":
		return ".gif", true
	case "image/x-icon", "image/vnd.microsoft.icon":
		return ".ico", true
	}

	if ct == "image/svg+xml" || looksLikeSVG(data) {
		return ".svg", true
	}
	if ct == "image/x-icon" || ct == "image/vnd.microsoft.icon" || looksLikeICO(data) {
		return ".ico", true
	}
	return "", false
}

func looksLikeSVG(data []byte) bool {
	head := bytes.ToLower(bytes.TrimSpace(data[:min(len(data), 512)]))
	return bytes.Contains(head, []byte("<svg"))
}

func looksLikeICO(data []byte) bool {
	// ICO header: 00 00 01 00; CUR header: 00 00 02 00.
	return len(data) >= 4 && data[0] == 0x00 && data[1] == 0x00 && (data[2] == 0x01 || data[2] == 0x02) && data[3] == 0x00
}

// buildFaviconKey hashes the normalized domain to produce a deterministic, path-safe
// filename that works cleanly on Windows even when domains contain ports (e.g. "localhost:3000").
func buildFaviconKey(domain, ext string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(domain)))
	return hex.EncodeToString(sum[:8]) + ext
}

// writeFileAtomic writes data via a temporary file in the target directory, syncs and closes
// the handle immediately before renaming so Windows Explorer never sees a locked handle.
func writeFileAtomic(dstPath string, data []byte) error {
	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "icon-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// --- Host Safety Helpers ---

func extractHostname(domain string) string {
	if host, _, err := net.SplitHostPort(domain); err == nil {
		return strings.Trim(host, "[]")
	}
	return strings.Trim(domain, "[]")
}

// isPublicDomainHost ensures local/private/intranet hosts are never leaked to external
// favicon services (DuckDuckGo / Google S2).
func isPublicDomainHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" || h == "localhost" {
		return false
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".lan", ".home.arpa"} {
		if strings.HasSuffix(h, suffix) {
			return false
		}
	}
	if net.ParseIP(h) != nil {
		return false
	}
	return strings.Contains(h, ".")
}
