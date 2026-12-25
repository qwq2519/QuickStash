package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
)

var (
	errSystemServiceUnavailable = errors.New("system service is not initialized")
	errMediaServerUnavailable   = errors.New("media server is not initialized")
	errInvalidExternalURL       = errors.New("invalid external url")
)

// SystemOptions configures runtime dependencies injected into SystemService.
// Zero values are permitted so `mygo generate` can inspect method signatures safely.
type SystemOptions struct {
	OpenExternal func(string) error
	MediaBaseURL string
}

// SystemService exposes safe desktop-shell actions and runtime endpoints to the frontend
// via MyGo RPC bindings. Platform dependencies are injected by bootstrap so this package
// stays pure Go and unit-testable without a running GUI.
//
// TODO(attachment): add OpenLocalPath / ShowInFolder methods constrained to managed QuickStashData paths.
type SystemService struct {
	openExternal func(string) error
	mediaBaseURL string
}

// NewSystemService creates a MyGo-bindable SystemService from injected runtime dependencies.
func NewSystemService(opts SystemOptions) *SystemService {
	return &SystemService{
		openExternal: opts.OpenExternal,
		mediaBaseURL: strings.TrimRight(strings.TrimSpace(opts.MediaBaseURL), "/"),
	}
}

// GetMediaBaseURL returns the session-scoped loopback base URL (http://127.0.0.1:<port>/<token>)
// for direct frontend loading of saved favicons and managed files.
func (s *SystemService) GetMediaBaseURL(_ context.Context) (string, error) {
	if s == nil || s.mediaBaseURL == "" {
		return "", errMediaServerUnavailable
	}
	return s.mediaBaseURL, nil
}

// OpenExternalURL validates that rawURL uses an http or https scheme with a valid host,
// then hands it off to the OS default browser via the injected shell opener.
func (s *SystemService) OpenExternalURL(_ context.Context, rawURL string) error {
	if s == nil || s.openExternal == nil {
		return errSystemServiceUnavailable
	}
	target, err := validateExternalURL(rawURL)
	if err != nil {
		return err
	}
	if err := s.openExternal(target); err != nil {
		slog.Error("system open external url failed", "url", target, "err", err)
		return fmt.Errorf("open external url: %w", err)
	}
	return nil
}

// validateExternalURL enforces an http/https scheme whitelist so WebView callers cannot
// invoke arbitrary local files or custom OS protocol handlers through OpenExternalURL.
func validateExternalURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", fmt.Errorf("%w: empty or control characters", errInvalidExternalURL)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errInvalidExternalURL, err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("%w: disallowed scheme %q", errInvalidExternalURL, parsed.Scheme)
	}
	if strings.TrimSpace(parsed.Host) == "" {
		return "", fmt.Errorf("%w: missing host", errInvalidExternalURL)
	}
	parsed.Scheme = scheme
	return parsed.String(), nil
}
