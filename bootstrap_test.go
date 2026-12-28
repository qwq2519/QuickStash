package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"quickstash/internal/config"
	"quickstash/internal/db"
)

func TestBootstrapRuntime_StartupAndGracefulShutdown(t *testing.T) {
	prevDefault := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prevDefault) })

	dataDir := filepath.Join(t.TempDir(), "QuickStashData")

	app, err := bootstrapRuntime(dataDir)
	if err != nil {
		t.Fatalf("bootstrapRuntime returned error: %v", err)
	}

	logFile := app.logger.CurrentFile()
	if logFile == "" {
		t.Fatal("expected non-empty active log file path")
	}

	ver, err := app.db.SchemaVersion(context.Background())
	if err != nil {
		t.Fatalf("SchemaVersion: %v", err)
	}
	if ver != 1 {
		t.Fatalf("SchemaVersion = %d, want 1", ver)
	}
	if app.tags == nil {
		t.Fatal("expected initialized tag service")
	}
	if app.attachments == nil {
		t.Fatal("expected initialized attachment service")
	}
	if app.bookmarks == nil {
		t.Fatal("expected initialized bookmark service")
	}
	if app.fileServer == nil || app.fileServer.BaseURL() == "" {
		t.Fatal("expected running local file server with non-empty base URL")
	}
	if got := app.tags.ListTags(); len(got) != 0 {
		t.Fatalf("initial tag list len = %d, want 0", len(got))
	}

	// Verify the local file server serves files from QuickStashData/icons/.
	if err := os.WriteFile(filepath.Join(app.paths.IconsDir, "smoke.svg"), []byte(`<svg></svg>`), 0o644); err != nil {
		t.Fatalf("write smoke icon: %v", err)
	}
	smokeIconURL := app.fileServer.IconURL("smoke.svg")
	mediaBaseURL := app.fileServer.BaseURL()
	resp, err := http.Get(smokeIconURL)
	if err != nil {
		t.Fatalf("GET smoke icon: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET smoke icon status = %d, want 200", resp.StatusCode)
	}

	// Shut down in reverse order and verify repeated Close is safe.
	if err := app.Close(); err != nil {
		t.Fatalf("Close returned error: %v", err)
	}
	if err := app.Close(); err != nil {
		t.Fatalf("second Close returned error: %v", err)
	}
	if afterResp, err := http.Get(smokeIconURL); err == nil {
		_ = afterResp.Body.Close()
		t.Fatal("expected media server to refuse requests after Close")
	}

	// Verify expected portable files exist on disk.
	for _, path := range []string{app.paths.ConfigFile, app.paths.DBFile, logFile} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected %q to exist: %v", path, err)
		}
	}

	// Verify startup and shutdown records were flushed to the daily log file.
	rawLog, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	logText := string(rawLog)
	if !strings.Contains(logText, `msg="quickstash starting"`) {
		t.Fatalf("log missing startup entry: %s", logText)
	}
	if !strings.Contains(logText, `msg="database ready"`) {
		t.Fatalf("log missing database ready entry: %s", logText)
	}
	if !strings.Contains(logText, `msg="tag index ready"`) {
		t.Fatalf("log missing tag index ready entry: %s", logText)
	}
	if !strings.Contains(logText, `msg="attachment service ready"`) {
		t.Fatalf("log missing attachment service ready entry: %s", logText)
	}
	if !strings.Contains(logText, `msg="bookmark service ready"`) {
		t.Fatalf("log missing bookmark service ready entry: %s", logText)
	}
	if !strings.Contains(logText, `msg="file server ready"`) {
		t.Fatalf("log missing file server ready entry: %s", logText)
	}
	// Ensure the secret session token from mediaBaseURL is never written to disk logs.
	if strings.Contains(logText, mediaBaseURL) {
		t.Fatalf("log leaked full mediaBaseURL with session token")
	}
	if !strings.Contains(logText, `msg="quickstash stopped"`) {
		t.Fatalf("log missing shutdown entry: %s", logText)
	}

	// Verify the SQLite file cleanly reopens after WAL checkpoint.
	reopened, err := db.Open(app.paths.DBFile)
	if err != nil {
		t.Fatalf("reopen db after shutdown: %v", err)
	}
	_ = reopened.Close()
}

func TestWindowBackgroundColor(t *testing.T) {
	tests := []struct {
		name string
		ui   config.UIConfig
		want string
	}{
		{
			name: "default bamboo system",
			ui:   config.UIConfig{Theme: "system", Palette: "bamboo"},
			want: "light-dark(#fafdfb, #18221e)",
		},
		{
			name: "paper light",
			ui:   config.UIConfig{Theme: "light", Palette: "paper"},
			want: "#fcfaf4",
		},
		{
			name: "indigo dark",
			ui:   config.UIConfig{Theme: "dark", Palette: "indigo"},
			want: "#181c25",
		},
		{
			name: "unknown palette falls back to bamboo",
			ui:   config.UIConfig{Theme: "dark", Palette: "unknown"},
			want: "#18221e",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := windowBackgroundColor(tc.ui); got != tc.want {
				t.Fatalf("windowBackgroundColor(%+v) = %q, want %q", tc.ui, got, tc.want)
			}
		})
	}
}

func TestBootstrapRuntime_FailureRollsBackOpenedResources(t *testing.T) {
	prevDefault := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prevDefault) })

	dataDir := filepath.Join(t.TempDir(), "QuickStashData")
	// Blocking quickstash.db with a directory forces db.Open to fail after logger init.
	if err := os.MkdirAll(filepath.Join(dataDir, "quickstash.db"), 0o755); err != nil {
		t.Fatalf("mkdir blocker db dir: %v", err)
	}

	app, err := bootstrapRuntime(dataDir)
	if err == nil || app != nil {
		t.Fatalf("bootstrapRuntime = (%v, %v), want (nil, error)", app, err)
	}
}
