package config

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func initTestLogger(t *testing.T, opts LogOptions) *Logger {
	t.Helper()
	prevDefault := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prevDefault) })

	logger, err := InitLogger(opts)
	if err != nil {
		t.Fatalf("InitLogger returned error: %v", err)
	}
	t.Cleanup(func() { _ = logger.Close() })
	return logger
}

func TestInitLogger_WritesDailyFileAndSetsDefault(t *testing.T) {
	logDir := filepath.Join(t.TempDir(), "cache", "logs")
	fixedTime := time.Date(2026, 12, 19, 20, 10, 0, 0, time.Local)

	logger := initTestLogger(t, LogOptions{
		Dir:           logDir,
		Level:         "info",
		RetentionDays: 7,
		Now:           func() time.Time { return fixedTime },
	})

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
	logDir := t.TempDir()
	var clock atomic.Value
	clock.Store(time.Date(2026, 12, 19, 23, 59, 50, 0, time.Local))

	initTestLogger(t, LogOptions{
		Dir:           logDir,
		Level:         "debug",
		RetentionDays: 7,
		Now:           func() time.Time { return clock.Load().(time.Time) },
	})

	slog.Debug("day one entry")

	// Advance clock past midnight and emit concurrent entries to exercise unlocked pruning.
	clock.Store(time.Date(2026, 12, 20, 0, 0, 5, 0, time.Local))
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			slog.Info("day two entry", "worker", id)
		}(i)
	}
	wg.Wait()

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

	initTestLogger(t, LogOptions{
		Dir:           logDir,
		Level:         "info",
		RetentionDays: 7,
		Now:           func() time.Time { return today },
	})

	for name, wantExist := range seedFiles {
		_, statErr := os.Stat(filepath.Join(logDir, name))
		exists := statErr == nil
		if exists != wantExist {
			t.Fatalf("file %q exists=%v, want %v", name, exists, wantExist)
		}
	}
}

func TestParseLogLevel(t *testing.T) {
	tests := []struct {
		raw  string
		want slog.Level
	}{
		{raw: "debug", want: slog.LevelDebug},
		{raw: " DEBUG ", want: slog.LevelDebug},
		{raw: "info", want: slog.LevelInfo},
		{raw: "warn", want: slog.LevelWarn},
		{raw: "WARNING", want: slog.LevelWarn},
		{raw: "error", want: slog.LevelError},
		{raw: "unknown", want: slog.LevelInfo},
		{raw: "", want: slog.LevelInfo},
	}
	for _, tc := range tests {
		if got := ParseLogLevel(tc.raw); got != tc.want {
			t.Fatalf("ParseLogLevel(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestDailyFileWriter_RotationFailureClearsStalePath(t *testing.T) {
	logDir := t.TempDir()
	var clock atomic.Value
	clock.Store(time.Date(2026, 12, 19, 23, 59, 50, 0, time.Local))

	logger := initTestLogger(t, LogOptions{
		Dir:           logDir,
		Level:         "info",
		RetentionDays: 0, // also exercises fallback to DefaultLogRetentionDays
		Now:           func() time.Time { return clock.Load().(time.Time) },
	})
	if logger.writer.retentionDays != DefaultLogRetentionDays {
		t.Fatalf("retentionDays = %d, want %d", logger.writer.retentionDays, DefaultLogRetentionDays)
	}

	// Block next day's log file path with a directory so os.OpenFile fails deterministically.
	blockerDir := filepath.Join(logDir, "quickstash-2026-12-20.log")
	if err := os.Mkdir(blockerDir, 0o755); err != nil {
		t.Fatalf("create blocker directory: %v", err)
	}

	clock.Store(time.Date(2026, 12, 20, 0, 0, 1, 0, time.Local))
	if _, err := logger.writer.Write([]byte("day two\n")); err == nil {
		t.Fatal("expected Write to fail when rotation target is a directory")
	}
	if got := logger.CurrentFile(); got != "" {
		t.Fatalf("CurrentFile() after failed rotation = %q, want empty", got)
	}
}

func TestDailyFileWriter_WriteAfterCloseReturnsErrClosed(t *testing.T) {
	logger := initTestLogger(t, LogOptions{
		Dir:   t.TempDir(),
		Level: "info",
	})
	if err := logger.Close(); err != nil {
		t.Fatalf("Close returned error: %v", err)
	}
	if _, err := logger.writer.Write([]byte("after close\n")); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("Write after Close error = %v, want os.ErrClosed", err)
	}
}
