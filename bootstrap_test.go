package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	if app.bookmarks == nil {
		t.Fatal("expected initialized bookmark service")
	}
	if got := app.tags.ListTags(); len(got) != 0 {
		t.Fatalf("initial tag list len = %d, want 0", len(got))
	}

	// Shut down in reverse order and verify repeated Close is safe.
	if err := app.Close(); err != nil {
		t.Fatalf("Close returned error: %v", err)
	}
	if err := app.Close(); err != nil {
		t.Fatalf("second Close returned error: %v", err)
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
	if !strings.Contains(logText, `msg="bookmark service ready"`) {
		t.Fatalf("log missing bookmark service ready entry: %s", logText)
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
