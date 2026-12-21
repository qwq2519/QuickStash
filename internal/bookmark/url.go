package bookmark

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

// ErrInvalidURL indicates a URL is empty, malformed, or uses a disallowed scheme.
var ErrInvalidURL = errors.New("invalid url")

// ParsedURL holds the lossless normalized bookmark URL alongside its canonical
// site domain and default homepage URL used for automatic site attribution.
type ParsedURL struct {
	NormalizedURL string
	Domain        string
	SiteURL       string
}

// trackingQueryParams lists widely agreed ad/analytics parameters that never affect
// page identity and can be stripped safely during lossless URL normalization.
var trackingQueryParams = map[string]struct{}{
	"fbclid":  {},
	"gclid":   {},
	"msclkid": {},
	"yclid":   {},
	"mc_cid":  {},
	"mc_eid":  {},
	"spm":     {},
}

// NormalizeURL validates and losslessly normalizes raw into a canonical bookmark URL,
// its attribution domain (stripping a leading "www." for multi-label domains), and
// the default homepage URL used when auto-creating a site.
func NormalizeURL(raw string) (ParsedURL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ParsedURL{}, fmt.Errorf("%w: url cannot be empty", ErrInvalidURL)
	}
	if hasControlRune(trimmed) {
		return ParsedURL{}, fmt.Errorf("%w: url contains control characters", ErrInvalidURL)
	}

	candidate, explicitScheme := prepareURLCandidate(trimmed)
	u, err := url.Parse(candidate)
	if err != nil {
		return ParsedURL{}, fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ParsedURL{}, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidURL, u.Scheme)
	}
	if u.Opaque != "" {
		return ParsedURL{}, fmt.Errorf("%w: opaque url is not supported", ErrInvalidURL)
	}

	hostname := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if err := validateHostname(hostname, explicitScheme); err != nil {
		return ParsedURL{}, err
	}

	port, err := normalizePort(scheme, u.Port())
	if err != nil {
		return ParsedURL{}, err
	}

	// Keep the original host (lowercased, default port stripped) in NormalizedURL so
	// sites without bare-domain redirects still open reliably, while merging "www."
	// in Domain for site attribution.
	u.Scheme = scheme
	u.Host = formatHostPort(hostname, port)
	normalizePath(u)
	u.RawQuery = cleanQuery(u.RawQuery)
	u.ForceQuery = false

	domainHost := stripWWWPrefix(hostname)
	domain := formatHostPort(domainHost, port)
	siteURL := scheme + "://" + domain

	return ParsedURL{
		NormalizedURL: u.String(),
		Domain:        domain,
		SiteURL:       siteURL,
	}, nil
}

// prepareURLCandidate adds a default "https://" scheme only when raw omits a scheme,
// while leaving explicit non-HTTP schemes (e.g. "javascript:", "mailto:", "ftp://")
// untouched so the scheme check rejects them cleanly.
func prepareURLCandidate(raw string) (candidate string, explicitScheme bool) {
	if strings.Contains(raw, "://") {
		return raw, true
	}
	if strings.HasPrefix(raw, "//") {
		return "https:" + raw, false
	}
	if strings.HasPrefix(raw, "[") {
		// Bracketed IPv6 literal without scheme, e.g. "[::1]:8080/path".
		return "https://" + raw, false
	}

	authority := raw
	if idx := strings.IndexAny(authority, "/?#"); idx >= 0 {
		authority = authority[:idx]
	}

	before, after, hasColon := strings.Cut(authority, ":")
	if !hasColon {
		return "https://" + raw, false
	}
	if before != "" && isAllDigits(after) {
		// Host with explicit port (e.g. "localhost:3000/app"), not a URI scheme.
		return "https://" + raw, false
	}

	// Looks like an explicit opaque scheme (e.g. "javascript:alert(1)", "mailto:a@b").
	return raw, true
}

func validateHostname(hostname string, explicitScheme bool) error {
	if hostname == "" {
		return fmt.Errorf("%w: missing host", ErrInvalidURL)
	}
	if strings.ContainsAny(hostname, " \t") {
		return fmt.Errorf("%w: host contains whitespace", ErrInvalidURL)
	}
	if net.ParseIP(hostname) != nil {
		return nil
	}
	if strings.HasPrefix(hostname, ".") || strings.Contains(hostname, "..") {
		return fmt.Errorf("%w: malformed host %q", ErrInvalidURL, hostname)
	}
	for _, r := range hostname {
		if !isAllowedHostRune(r) {
			return fmt.Errorf("%w: invalid character %q in host %q", ErrInvalidURL, r, hostname)
		}
	}
	// Reject bare single words typed without a scheme (e.g. "hello") unless it is localhost,
	// while still permitting intranet hostnames when the user writes an explicit http(s)://.
	if !explicitScheme && hostname != "localhost" && !strings.Contains(hostname, ".") {
		return fmt.Errorf("%w: host %q must include a domain or explicit scheme", ErrInvalidURL, hostname)
	}
	return nil
}

func normalizePort(scheme, rawPort string) (string, error) {
	if rawPort == "" {
		return "", nil
	}
	n, err := strconv.Atoi(rawPort)
	if err != nil || n <= 0 || n > 65535 {
		return "", fmt.Errorf("%w: invalid port %q", ErrInvalidURL, rawPort)
	}
	if (scheme == "http" && n == 80) || (scheme == "https" && n == 443) {
		return "", nil
	}
	return strconv.Itoa(n), nil
}

func formatHostPort(hostname, port string) string {
	if port != "" {
		return net.JoinHostPort(hostname, port)
	}
	if strings.Contains(hostname, ":") {
		return "[" + hostname + "]"
	}
	return hostname
}

// stripWWWPrefix merges "www.<domain>" into "<domain>" only when the remainder
// still contains a dot (preserving edge cases like "www.com" or bare "www").
func stripWWWPrefix(host string) string {
	if !strings.HasPrefix(host, "www.") {
		return host
	}
	rest := strings.TrimPrefix(host, "www.")
	if strings.Contains(rest, ".") && !strings.HasPrefix(rest, ".") {
		return rest
	}
	return host
}

func normalizePath(u *url.URL) {
	trimmed := strings.TrimRight(u.Path, "/")
	if trimmed == "" {
		u.Path = ""
		u.RawPath = ""
		return
	}
	u.Path = trimmed
	if u.RawPath != "" {
		u.RawPath = strings.TrimRight(u.RawPath, "/")
	}
}

func cleanQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		// Preserve legacy or non-standard query strings (e.g. semicolon-delimited)
		// rather than rejecting a valid real-world page the user wants to save.
		return rawQuery
	}
	for key := range values {
		if isTrackingParam(key) {
			delete(values, key)
		}
	}
	return values.Encode()
}

func isTrackingParam(key string) bool {
	lower := strings.ToLower(key)
	if strings.HasPrefix(lower, "utm_") {
		return true
	}
	_, ok := trackingQueryParams[lower]
	return ok
}

func isAllowedHostRune(r rune) bool {
	return unicode.IsLetter(r) || (r >= '0' && r <= '9') || r == '-' || r == '.'
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}
