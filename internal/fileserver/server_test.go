package fileserver

import (
	"bytes"
	"context"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var testPNG = []byte{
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

func startTestServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	root := t.TempDir()
	iconsDir := filepath.Join(root, "icons")
	filesDir := filepath.Join(root, "files")
	if err := os.MkdirAll(iconsDir, 0o755); err != nil {
		t.Fatalf("mkdir icons: %v", err)
	}
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		t.Fatalf("mkdir files: %v", err)
	}

	srv, err := Start(Options{
		IconsDir: iconsDir,
		FilesDir: filesDir,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		_ = srv.Close(context.Background())
	})
	return srv, iconsDir, filesDir
}

func TestServer_TokenAndMethodIsolation(t *testing.T) {
	srv, iconsDir, _ := startTestServer(t)
	if err := os.WriteFile(filepath.Join(iconsDir, "site.png"), testPNG, 0o644); err != nil {
		t.Fatalf("write icon: %v", err)
	}

	if !strings.HasPrefix(srv.Addr(), "127.0.0.1:") {
		t.Fatalf("Addr = %q, want 127.0.0.1:<port>", srv.Addr())
	}
	if strings.Contains(srv.Addr(), srv.token) {
		t.Fatalf("Addr must not contain secret token")
	}

	client := &http.Client{}
	t.Cleanup(client.CloseIdleConnections)

	// Wrong or missing token must be rejected with 403.
	for _, target := range []string{
		"http://" + srv.Addr() + "/icons/site.png",
		"http://" + srv.Addr() + "/wrong-token/icons/site.png",
		"http://" + srv.Addr() + "/" + strings.Repeat("a", len(srv.token)) + "/icons/site.png",
	} {
		resp, err := client.Get(target)
		if err != nil {
			t.Fatalf("GET %s: %v", target, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("GET %s status = %d, want 403", target, resp.StatusCode)
		}
	}

	// Disallowed HTTP methods must be rejected with 405.
	req, _ := http.NewRequest(http.MethodPost, srv.IconURL("site.png"), nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST icon: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", resp.StatusCode)
	}

	// HEAD must succeed on valid icon URL.
	headReq, _ := http.NewRequest(http.MethodHead, srv.IconURL("site.png"), nil)
	headResp, err := client.Do(headReq)
	if err != nil {
		t.Fatalf("HEAD icon: %v", err)
	}
	_ = headResp.Body.Close()
	if headResp.StatusCode != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", headResp.StatusCode)
	}
}

func TestServer_IconsServingCachingAndSecurity(t *testing.T) {
	srv, iconsDir, _ := startTestServer(t)
	if err := os.WriteFile(filepath.Join(iconsDir, "a1b2.png"), testPNG, 0o644); err != nil {
		t.Fatalf("write png: %v", err)
	}
	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><circle r="4"/></svg>`)
	if err := os.WriteFile(filepath.Join(iconsDir, "a1b2.svg"), svgBytes, 0o644); err != nil {
		t.Fatalf("write svg: %v", err)
	}

	client := &http.Client{}
	t.Cleanup(client.CloseIdleConnections)

	// Serve PNG with nosniff + no-cache and verify byte parity.
	resp, err := client.Get(srv.IconURL("a1b2.png"))
	if err != nil {
		t.Fatalf("GET png: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, testPNG) {
		t.Fatalf("GET png = (status=%d, len=%d), want 200/%d", resp.StatusCode, len(body), len(testPNG))
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", resp.Header.Get("X-Content-Type-Options"))
	}
	if resp.Header.Get("Cache-Control") != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", resp.Header.Get("Cache-Control"))
	}
	lastMod := resp.Header.Get("Last-Modified")
	if lastMod == "" {
		t.Fatal("expected Last-Modified header")
	}

	// Conditional revalidation returns 304 Not Modified.
	condReq, _ := http.NewRequest(http.MethodGet, srv.IconURL("a1b2.png"), nil)
	condReq.Header.Set("If-Modified-Since", lastMod)
	condResp, err := client.Do(condReq)
	if err != nil {
		t.Fatalf("conditional GET: %v", err)
	}
	_ = condResp.Body.Close()
	if condResp.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional GET status = %d, want 304", condResp.StatusCode)
	}

	// SVG icons include CSP sandbox header.
	svgResp, err := client.Get(srv.IconURL("a1b2.svg"))
	if err != nil {
		t.Fatalf("GET svg: %v", err)
	}
	_ = svgResp.Body.Close()
	if svgResp.StatusCode != http.StatusOK || !strings.Contains(svgResp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("GET svg = (status=%d, csp=%q), want 200 with sandbox CSP", svgResp.StatusCode, svgResp.Header.Get("Content-Security-Policy"))
	}

	// Missing icon returns 404.
	missResp, err := client.Get(srv.IconURL("does-not-exist.png"))
	if err != nil {
		t.Fatalf("GET missing: %v", err)
	}
	_ = missResp.Body.Close()
	if missResp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing icon status = %d, want 404", missResp.StatusCode)
	}

	// Traversal / nested paths under /icons/ must be rejected (never 200).
	for _, bad := range []string{
		srv.BaseURL() + "/icons/sub/a1b2.png",
		srv.BaseURL() + "/icons/%2e%2e/a1b2.png",
		srv.BaseURL() + "/icons/..%5ca1b2.png",
	} {
		r, err := client.Get(bad)
		if err != nil {
			t.Fatalf("GET %s: %v", bad, err)
		}
		_ = r.Body.Close()
		if r.StatusCode == http.StatusOK {
			t.Errorf("GET %s unexpectedly returned 200", bad)
		}
	}
}

func TestServer_ManagedFilesRangeUntrustedHTMLAndSymlinkEscape(t *testing.T) {
	srv, _, filesDir := startTestServer(t)

	nestedDir := filepath.Join(filesDir, "2026", "12")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	payload := []byte("0123456789abcdef")
	if err := os.WriteFile(filepath.Join(nestedDir, "sample.bin"), payload, 0o644); err != nil {
		t.Fatalf("write sample.bin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nestedDir, "saved.html"), []byte("<html><script>alert(1)</script></html>"), 0o644); err != nil {
		t.Fatalf("write saved.html: %v", err)
	}

	// Create an outside file and symlink inside filesDir to verify symlink escape blocking.
	outsideFile := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret"), 0o644); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	escapeLink := filepath.Join(nestedDir, "escape.txt")
	symlinkCreated := os.Symlink(outsideFile, escapeLink) == nil

	client := &http.Client{}
	t.Cleanup(client.CloseIdleConnections)

	// Range request returns 206 Partial Content with exact byte slice.
	rangeReq, _ := http.NewRequest(http.MethodGet, srv.FileURL("2026/12/sample.bin"), nil)
	rangeReq.Header.Set("Range", "bytes=4-9")
	rangeResp, err := client.Do(rangeReq)
	if err != nil {
		t.Fatalf("Range GET: %v", err)
	}
	part, _ := io.ReadAll(rangeResp.Body)
	_ = rangeResp.Body.Close()
	if rangeResp.StatusCode != http.StatusPartialContent || string(part) != "456789" {
		t.Fatalf("Range GET = (status=%d, body=%q), want 206/'456789'", rangeResp.StatusCode, string(part))
	}

	// Untrusted HTML attachment must include CSP sandbox + Content-Disposition: attachment.
	htmlResp, err := client.Get(srv.FileURL("2026/12/saved.html"))
	if err != nil {
		t.Fatalf("GET html: %v", err)
	}
	_ = htmlResp.Body.Close()
	if htmlResp.StatusCode != http.StatusOK {
		t.Fatalf("GET html status = %d, want 200", htmlResp.StatusCode)
	}
	if !strings.Contains(htmlResp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("html CSP = %q, want sandbox", htmlResp.Header.Get("Content-Security-Policy"))
	}
	if !strings.HasPrefix(htmlResp.Header.Get("Content-Disposition"), "attachment;") {
		t.Errorf("html Content-Disposition = %q, want attachment", htmlResp.Header.Get("Content-Disposition"))
	}

	// Directory request must return 404.
	dirResp, err := client.Get(srv.FileURL("2026/12"))
	if err != nil {
		t.Fatalf("GET dir: %v", err)
	}
	_ = dirResp.Body.Close()
	if dirResp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET dir status = %d, want 404", dirResp.StatusCode)
	}

	// Symlink escaping filesDir must be blocked with 403.
	if symlinkCreated {
		escResp, err := client.Get(srv.FileURL("2026/12/escape.txt"))
		if err != nil {
			t.Fatalf("GET symlink escape: %v", err)
		}
		_ = escResp.Body.Close()
		if escResp.StatusCode != http.StatusForbidden {
			t.Fatalf("symlink escape status = %d, want 403", escResp.StatusCode)
		}
	}
}

func TestServer_IdempotentGracefulClose(t *testing.T) {
	srv, iconsDir, _ := startTestServer(t)
	if err := os.WriteFile(filepath.Join(iconsDir, "ok.png"), testPNG, 0o644); err != nil {
		t.Fatalf("write icon: %v", err)
	}

	if err := srv.Close(context.Background()); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := srv.Close(context.Background()); err != nil {
		t.Fatalf("second Close: %v", err)
	}

	resp, err := http.Get(srv.IconURL("ok.png"))
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("expected request after Close to fail")
	}
}

func TestServer_NilReceiverSafe(t *testing.T) {
	var srv *Server
	if srv.Addr() != "" {
		t.Fatalf("nil Addr = %q, want empty", srv.Addr())
	}
	if srv.BaseURL() != "" {
		t.Fatalf("nil BaseURL = %q, want empty", srv.BaseURL())
	}
	if srv.IconURL("a.png") != "" {
		t.Fatalf("nil IconURL = %q, want empty", srv.IconURL("a.png"))
	}
	if srv.FileURL("2026/12/a.pdf") != "" {
		t.Fatalf("nil FileURL = %q, want empty", srv.FileURL("2026/12/a.pdf"))
	}
	if err := srv.Close(context.Background()); err != nil {
		t.Fatalf("nil Close = %v, want nil", err)
	}
}

func TestServer_NonASCIIContentDispositionAndFilePathGuards(t *testing.T) {
	srv, _, filesDir := startTestServer(t)

	nestedDir := filepath.Join(filesDir, "2026", "12")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	const nonASCIIName = "测试报告.html"
	if err := os.WriteFile(filepath.Join(nestedDir, nonASCIIName), []byte("<html>ok</html>"), 0o644); err != nil {
		t.Fatalf("write non-ASCII html: %v", err)
	}

	client := &http.Client{}
	t.Cleanup(client.CloseIdleConnections)

	resp, err := client.Get(srv.FileURL("2026/12/" + nonASCIIName))
	if err != nil {
		t.Fatalf("GET non-ASCII html: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET non-ASCII html status = %d, want 200", resp.StatusCode)
	}

	cd := resp.Header.Get("Content-Disposition")
	mediaType, params, err := mime.ParseMediaType(cd)
	if err != nil {
		t.Fatalf("ParseMediaType(%q): %v", cd, err)
	}
	if mediaType != "attachment" || params["filename"] != nonASCIIName {
		t.Fatalf("Content-Disposition = (%q, %v), want attachment with filename=%q", mediaType, params, nonASCIIName)
	}

	// Encoded backslash (%5c), traversal, and NTFS ADS (:) must all be rejected with 400.
	for _, bad := range []string{
		srv.BaseURL() + "/files/2026%5c12/sample.bin",
		srv.BaseURL() + "/files/%2e%2e/secret.txt",
		srv.BaseURL() + "/files/2026/12/file.txt:stream",
	} {
		r, err := client.Get(bad)
		if err != nil {
			t.Fatalf("GET %s: %v", bad, err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Errorf("GET %s status = %d, want 400", bad, r.StatusCode)
		}
	}
}

func TestServer_EmptyRootsReturn404(t *testing.T) {
	srv, err := Start(Options{})
	if err != nil {
		t.Fatalf("Start empty roots: %v", err)
	}
	t.Cleanup(func() {
		_ = srv.Close(context.Background())
	})

	client := &http.Client{}
	t.Cleanup(client.CloseIdleConnections)

	for _, target := range []string{
		srv.IconURL("a.png"),
		srv.FileURL("2026/12/a.pdf"),
	} {
		resp, err := client.Get(target)
		if err != nil {
			t.Fatalf("GET %s: %v", target, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s status = %d, want 404", target, resp.StatusCode)
		}
	}
}
