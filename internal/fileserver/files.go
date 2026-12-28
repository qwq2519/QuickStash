package fileserver

import (
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// serveIcon serves a single favicon file directly under iconsDir.
// Uses `Cache-Control: no-cache` so WebView revalidates via If-Modified-Since (304 on localhost)
// and immediately picks up refreshed icons even when the domain hash filename stays identical.
func (s *Server) serveIcon(w http.ResponseWriter, r *http.Request, key string) {
	if s.iconsDir == "" {
		http.NotFound(w, r)
		return
	}
	if !isSafeSingleFilename(key) {
		http.Error(w, "invalid icon key", http.StatusBadRequest)
		return
	}

	target, err := resolveContainedFile(s.iconsDir, key)
	if err != nil {
		writeResolveError(w, r, err)
		return
	}

	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	if strings.EqualFold(filepath.Ext(target), ".svg") {
		// Sandbox SVG so opening an icon URL directly in a tab can never execute embedded scripts.
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	}

	serveRegularFile(w, r, target)
}

// serveManagedFile serves a file under QuickStashData/files/ (e.g. YYYY/MM/doc.pdf)
// with Range support and strict anti-XSS headers for untrusted active document types.
func (s *Server) serveManagedFile(w http.ResponseWriter, r *http.Request, relPath string) {
	if s.filesDir == "" {
		http.NotFound(w, r)
		return
	}
	safeRel, ok := validateRelativeSubPath(relPath)
	if !ok {
		http.Error(w, "invalid file path", http.StatusBadRequest)
		return
	}

	target, err := resolveContainedFile(s.filesDir, safeRel)
	if err != nil {
		writeResolveError(w, r, err)
		return
	}

	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if isUntrustedActiveExt(filepath.Ext(target)) {
		disp := mime.FormatMediaType("attachment", map[string]string{
			"filename": filepath.Base(target),
		})
		if disp == "" {
			disp = "attachment"
		}
		w.Header().Set("Content-Disposition", disp)
	}

	serveRegularFile(w, r, target)
}

// serveRegularFile opens the file, streams it via http.ServeContent (supporting Range 206
// and If-Modified-Since 304), and closes the handle immediately on return so Windows never
// holds locks on managed or external directories.
func serveRegularFile(w http.ResponseWriter, r *http.Request, fullPath string) {
	f, err := os.Open(fullPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "failed to open file", http.StatusInternalServerError)
		return
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		http.Error(w, "failed to stat file", http.StatusInternalServerError)
		return
	}
	if !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}

	if ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(info.Name()))); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

// --- Path Containment & Safety Helpers ---

var errPathEscape = errors.New("path escapes root directory")

func isSafeSingleFilename(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\:`+"\x00") {
		return false
	}
	return filepath.Base(name) == name
}

func validateRelativeSubPath(raw string) (string, bool) {
	if raw == "" || strings.HasPrefix(raw, "/") || strings.ContainsAny(raw, `\:`+"\x00") {
		return "", false
	}
	segments := strings.Split(raw, "/")
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return "", false
		}
	}
	return filepath.Join(segments...), true
}

// resolveContainedFile verifies both lexical containment and symlink-resolved containment
// so a crafted relative path or symlink inside the data directory cannot escape baseDir.
func resolveContainedFile(baseDir, relPath string) (string, error) {
	baseResolved := baseDir
	if evalBase, err := filepath.EvalSymlinks(baseDir); err == nil {
		baseResolved = evalBase
	}

	candidate := filepath.Join(baseResolved, relPath)
	if !isWithinDir(baseResolved, candidate) {
		return "", errPathEscape
	}

	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", err
	}
	if !isWithinDir(baseResolved, resolved) {
		return "", errPathEscape
	}
	return resolved, nil
}

func isWithinDir(baseDir, targetPath string) bool {
	rel, err := filepath.Rel(baseDir, targetPath)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func writeResolveError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errPathEscape):
		http.Error(w, "forbidden", http.StatusForbidden)
	case errors.Is(err, fs.ErrNotExist):
		http.NotFound(w, r)
	default:
		http.Error(w, "failed to resolve file", http.StatusInternalServerError)
	}
}

// isUntrustedActiveExt identifies file extensions that could execute active scripts if
// navigated to directly inside a browser/WebView tab.
func isUntrustedActiveExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".html", ".htm", ".xhtml", ".svg", ".xml", ".js", ".mjs":
		return true
	default:
		return false
	}
}
