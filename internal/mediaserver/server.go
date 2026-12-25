package mediaserver

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	sessionTokenBytes  = 24 // 192 bits of entropy -> 48 hex chars
	defaultReadTimeout = 10 * time.Second
	defaultIdleTimeout = 60 * time.Second
	defaultStopTimeout = 2 * time.Second
)

// Options configures directories exposed by the local loopback media server.
// Only configured non-empty directories are served; empty roots return 404.
type Options struct {
	IconsDir string
	FilesDir string
	// TODO(media-gallery): add CacheDir for content-addressed immutable thumbnails
	// and a MediaResolver interface for external linked library files.
}

// Server serves local icons and managed files over a loopback-only HTTP listener
// protected by a per-session random URL token. It is pure Go with zero GUI coupling.
type Server struct {
	addr     string
	token    string
	iconsDir string
	filesDir string

	listener net.Listener
	httpSrv  *http.Server

	closeOnce sync.Once
	closeErr  error
}

// Start binds an ephemeral 127.0.0.1:0 TCP listener and starts serving immediately.
func Start(opts Options) (*Server, error) {
	token, err := generateSessionToken()
	if err != nil {
		return nil, fmt.Errorf("generate media server token: %w", err)
	}

	iconsDir, err := normalizeOptionalDir(opts.IconsDir)
	if err != nil {
		return nil, fmt.Errorf("resolve icons dir: %w", err)
	}
	filesDir, err := normalizeOptionalDir(opts.FilesDir)
	if err != nil {
		return nil, fmt.Errorf("resolve files dir: %w", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen loopback media server: %w", err)
	}

	srv := &Server{
		addr:     ln.Addr().String(),
		token:    token,
		iconsDir: iconsDir,
		filesDir: filesDir,
		listener: ln,
	}
	srv.httpSrv = &http.Server{
		Handler:           http.HandlerFunc(srv.serveHTTP),
		ReadHeaderTimeout: defaultReadTimeout,
		IdleTimeout:       defaultIdleTimeout,
	}

	go func() {
		if serveErr := srv.httpSrv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			slog.Error("media server exited unexpectedly", "addr", srv.addr, "err", serveErr)
		}
	}()

	return srv, nil
}

// Addr returns the bound loopback host:port without exposing the session token.
// Prefer Addr() over BaseURL() when writing diagnostic logs.
func (s *Server) Addr() string {
	if s == nil {
		return ""
	}
	return s.addr
}

// BaseURL returns the session-scoped loopback base URL (without trailing slash)
// handed to the trusted WebView frontend for direct <img>/<video> loading.
func (s *Server) BaseURL() string {
	if s == nil || s.addr == "" || s.token == "" {
		return ""
	}
	return fmt.Sprintf("http://%s/%s", s.addr, s.token)
}

// IconURL builds the full loopback URL for a saved favicon filename under icons/.
func (s *Server) IconURL(faviconKey string) string {
	if s == nil || strings.TrimSpace(faviconKey) == "" {
		return ""
	}
	return s.BaseURL() + "/icons/" + url.PathEscape(faviconKey)
}

// FileURL builds the full loopback URL for a slash-separated path relative to files/.
func (s *Server) FileURL(relPath string) string {
	if s == nil {
		return ""
	}
	cleaned := strings.TrimPrefix(strings.TrimSpace(relPath), "/")
	if cleaned == "" {
		return ""
	}
	parts := strings.Split(cleaned, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return s.BaseURL() + "/files/" + strings.Join(parts, "/")
}

// Close gracefully drains in-flight requests and stops the loopback listener.
// Repeated calls are safe and return the first shutdown result.
func (s *Server) Close(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		if ctx == nil {
			ctx = context.Background()
		}
		stopCtx := ctx
		var cancel context.CancelFunc
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			stopCtx, cancel = context.WithTimeout(ctx, defaultStopTimeout)
			defer cancel()
		}
		if err := s.httpSrv.Shutdown(stopCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			_ = s.httpSrv.Close()
			s.closeErr = err
		}
	})
	return s.closeErr
}

// --- Routing & Token Verification ---

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Reject malformed raw paths containing traversal segments before routing.
	rawPath := r.URL.RawPath
	if rawPath == "" {
		rawPath = r.URL.Path
	}
	if strings.ContainsRune(r.URL.Path, '\x00') || strings.ContainsRune(rawPath, '\\') {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}

	trimmed := strings.TrimPrefix(r.URL.Path, "/")
	tokenSeg, rest, ok := strings.Cut(trimmed, "/")
	if !ok || !s.validToken(tokenSeg) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	route, subPath, ok := strings.Cut(rest, "/")
	if !ok || subPath == "" {
		http.NotFound(w, r)
		return
	}

	switch route {
	case "icons":
		s.serveIcon(w, r, subPath)
	case "files":
		s.serveManagedFile(w, r, subPath)
	// TODO(media-gallery): add "cache" (immutable thumbnails) and "media" (external linked files) routes.
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) validToken(candidate string) bool {
	if len(candidate) != len(s.token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(s.token)) == 1
}

func generateSessionToken() (string, error) {
	buf := make([]byte, sessionTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func normalizeOptionalDir(dir string) (string, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return "", nil
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", err
	}
	// Resolve symlinked temp dirs (e.g. macOS /var -> /private/var) when the dir already exists.
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved, nil
	}
	return filepath.Clean(abs), nil
}
