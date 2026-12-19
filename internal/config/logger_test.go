package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInitLogger_WritesDailyFileAndSetsDefault(t *testing.T) {
	prevDefault := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prevDefault) })

	logDir := filepath.Join(t.TempDir(), "cache", "logs")
	fixedTime := time.Date(2026, 12, 19, 20, 10, 0, 0, time.Local)

	logger, err := InitLogger(LogOptions{
		Dir:           logDir,
		Level:         "info",
		RetentionDays: 7,
		Now:           func() time.Time { return fixedTime },
	})
	if err != nil {
		t.Fatalf("InitLogger returned error: %v", err)
	}

	// Callers in other packages only import stdlib log/slog and write via slog.Default.
	slog.Debug("debug message should be filtered out")
	slog.Info("app started", "pid", 1234)
	ModuleLogger("db").Warn("slow query", "ms", 42)

	if err := logger.Close(); err != nil {
		t.Fatalf("Close returned error: %v", err)
	}
	// Closing twice must remain safe and idempotent.
	if err := logger.Close(); err != nil {
		t.Fatalf("second Close returned error: %v", err)
	}

	wantFile := filepath.Join(logDir, "quickstash-2026-12-19.log")
	if logger.CurrentFile() != wantFile {
		t.Fatalf("CurrentFile() = %q, want %q", logger.CurrentFile(), wantFile)
	}

	raw, err := os.ReadFile(wantFile)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	content := string(raw)
	if strings.Contains(content, "debug message should be filtered out") {
		t.Fatalf("debug log should not appear at info level: %s", content)
	}
	if !strings.Contains(content, `msg="app started"`) || !strings.Contains(content, "pid=1234") {
		t.Fatalf("missing slog.Info record in log file: %s", content)
	}
	if !strings.Contains(content, "module=db") || !strings.Contains(content, `msg="slow query"`) {
		t.Fatalf("missing ModuleLogger record in log file: %s", content)
	}
}

func TestInitLogger_RotatesAcrossMidnight(t *testing.T) {
	prevDefault := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prevDefault) })

	logDir := t.TempDir()
	current := time.Date(2026, 12, 19, 23, 59, 50, 0, time.Local)

	logger, err := InitLogger(LogOptions{
		Dir:           logDir,
		Level:         "debug",
		RetentionDays: 7,
		Now:           func() time.Time { return current },
	})
	if err != nil {
		t.Fatalf("InitLogger returned error: %v", err)
	}
	defer logger.Close()

	slog.Debug("day one entry")

	// Advance clock past midnight and emit another entry.
	current = time.Date(2026, 12, 20, 0, 0, 5, 0, time.Local)
	slog.Info("day two entry")

	day1Raw, err := os.ReadFile(filepath.Join(logDir, "quickstash-2026-12-19.log"))
	if err != nil {
		t.Fatalf("read day 1 log: %v", err)
	}
	day2Raw, err := os.ReadFile(filepath.Join(logDir, "quickstash-2026-12-20.log"))
	if err != nil {
		t.Fatalf("read day 2 log: %v", err)
	}

	if !strings.Contains(string(day1Raw), "day one entry") {
		t.Fatalf("day 1 log missing expected entry: %s", string(day1Raw))
	}
	if strings.Contains(string(day1Raw), "day two entry") {
		t.Fatalf("day 1 log unexpectedly contains day 2 entry: %s", string(day1Raw))
	}
	if !strings.Contains(string(day2Raw), "day two entry") {
		t.Fatalf("day 2 log missing expected entry: %s", string(day2Raw))
	}
}

func TestInitLogger_PrunesExpiredLogsOnly(t *testing.T) {
	prevDefault := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prevDefault) })

	logDir := t.TempDir()
	today := time.Date(2026, 12, 19, 10, 0, 0, 0, time.Local)

	// With RetentionDays=7 on 2026-12-19, valid window is 2026-12-13..2026-12-19.
	seedFiles := map[string]bool{
		"quickstash-2026-12-09.log": false, // 10 days old -> delete
		"quickstash-2026-12-12.log": false, // 7 days old (outside 7-day window) -> delete
		"quickstash-2026-12-13.log": true,  // boundary day -> keep
		"quickstash-2026-12-18.log": true,  // yesterday -> keep
		"keep-unrelated.txt":        true,  // non-matching name -> never touch
		"quickstash-not-a-date.log": true,  // malformed date -> never touch
	}
	for name := range seedFiles {
		if err := os.WriteFile(filepath.Join(logDir, name), []byte("old"), 0o644); err != nil {
			t.Fatalf("seed file %q: %v", name, err)
		}
	}

	logger, err := InitLogger(LogOptions{
		Dir:           logDir,
		Level:         "info",
		RetentionDays: 7,
		Now:           func() time.Time { return today },
	})
	if err != nil {
		t.Fatalf("InitLogger returned error: %v", err)
	}
	defer logger.Close()

	for name, wantExist := range seedFiles {
		_, statErr := os.Stat(filepath.Join(logDir, name))
		exists := statErr == nil
		if exists != wantExist {
			t.Fatalf("file %q exists=%v, want %v", name, exists, wantExist)
		}
	}
}
