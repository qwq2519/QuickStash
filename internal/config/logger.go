package config

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultLogRetentionDays is the default number of daily log files to retain.
	DefaultLogRetentionDays = 7

	logFilePrefix = "quickstash-"
	logFileExt    = ".log"
	logDateLayout = "2006-01-02"
)

// LogOptions configures daily file logging built on top of Go's standard log/slog.
type LogOptions struct {
	// Dir is the directory where daily quickstash-YYYY-MM-DD.log files are written.
	Dir string
	// Level is one of "debug", "info", "warn", or "error" (defaults to "info").
	Level string
	// RetentionDays controls how many days of daily logs are kept (defaults to 7 when <= 0).
	RetentionDays int
	// AlsoStderr tees log records to os.Stderr in addition to the log file (useful during CLI dev).
	AlsoStderr bool
	// Now overrides time.Now for deterministic rotation and retention tests.
	Now func() time.Time
}

// Logger owns the daily log file handle and exposes the configured *slog.Logger.
// Call Close on application shutdown so the OS file handle is released cleanly.
type Logger struct {
	slog   *slog.Logger
	writer *dailyFileWriter
}

// InitLogger initializes daily file logging under opts.Dir, prunes expired log files,
// and installs the resulting logger as slog.Default so other packages can log directly
// via standard library log/slog without importing internal/config.
func InitLogger(opts LogOptions) (*Logger, error) {
	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		return nil, errors.New("log directory cannot be empty")
	}

	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve log directory: %w", err)
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return nil, fmt.Errorf("create log directory %q: %w", absDir, err)
	}

	retention := opts.RetentionDays
	if retention <= 0 {
		retention = DefaultLogRetentionDays
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	fw := &dailyFileWriter{
		dir:           absDir,
		retentionDays: retention,
		now:           nowFn,
	}
	// Open today's log file and prune expired files eagerly on startup so permission
	// errors fail fast and retention stays bounded even on quiet runs.
	// Safe to call unlocked before fw is exposed to slog or returned to callers.
	now := nowFn()
	if _, err := fw.ensureOpenLocked(now); err != nil {
		return nil, err
	}
	fw.pruneOldFiles(now)

	var output io.Writer = fw
	if opts.AlsoStderr {
		output = io.MultiWriter(fw, os.Stderr)
	}

	handler := slog.NewTextHandler(output, &slog.HandlerOptions{
		Level: ParseLogLevel(opts.Level),
	})
	slogger := slog.New(handler)
	slog.SetDefault(slogger)

	return &Logger{
		slog:   slogger,
		writer: fw,
	}, nil
}

// Slog returns the underlying *slog.Logger instance.
func (l *Logger) Slog() *slog.Logger {
	if l == nil {
		return slog.Default()
	}
	return l.slog
}

// CurrentFile returns the absolute path of the currently open daily log file.
func (l *Logger) CurrentFile() string {
	if l == nil || l.writer == nil {
		return ""
	}
	return l.writer.currentPath()
}

// Close flushes and closes the active log file handle so Windows never keeps the
// cache/logs directory locked after exit. Safe to call multiple times.
func (l *Logger) Close() error {
	if l == nil || l.writer == nil {
		return nil
	}
	return l.writer.Close()
}

// ModuleLogger returns a child logger derived from slog.Default with a fixed "module"
// attribute so log entries can be filtered by subsystem (e.g. "db", "bookmark").
func ModuleLogger(module string) *slog.Logger {
	return slog.Default().With("module", strings.TrimSpace(module))
}

// ParseLogLevel maps a case-insensitive level string to slog.Level, defaulting to slog.LevelInfo.
func ParseLogLevel(raw string) slog.Level {
	_, level := parseLogLevel(raw)
	return level
}

// parseLogLevel is the single source of truth shared by config normalization and slog setup.
func parseLogLevel(raw string) (string, slog.Level) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return "debug", slog.LevelDebug
	case "warn", "warning":
		return "warn", slog.LevelWarn
	case "error":
		return "error", slog.LevelError
	default:
		return "info", slog.LevelInfo
	}
}

type dailyFileWriter struct {
	mu            sync.Mutex
	dir           string
	retentionDays int
	now           func() time.Time

	currentDate string
	filePath    string
	file        *os.File
	closed      bool
}

func (w *dailyFileWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return 0, os.ErrClosed
	}

	now := w.now()
	rotated, err := w.ensureOpenLocked(now)
	if err != nil {
		w.mu.Unlock()
		return 0, err
	}
	n, writeErr := w.file.Write(p)
	w.mu.Unlock()

	if rotated {
		// Prune expired files outside w.mu so directory scans never block concurrent log writes.
		w.pruneOldFiles(now)
	}
	return n, writeErr
}

func (w *dailyFileWriter) currentPath() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.filePath
}

func (w *dailyFileWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.closed = true
	if w.file == nil {
		return nil
	}
	syncErr := w.file.Sync()
	closeErr := w.file.Close()
	w.file = nil
	w.currentDate = ""
	return errors.Join(syncErr, closeErr)
}

func (w *dailyFileWriter) ensureOpenLocked(now time.Time) (bool, error) {
	today := now.Format(logDateLayout)
	if w.file != nil && w.currentDate == today {
		return false, nil
	}

	if w.file != nil {
		_ = w.file.Sync()
		_ = w.file.Close()
		w.file = nil
		w.currentDate = ""
		w.filePath = ""
	}

	target := filepath.Join(w.dir, logFilePrefix+today+logFileExt)
	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return false, fmt.Errorf("open daily log file %q: %w", target, err)
	}
	w.file = f
	w.filePath = target
	w.currentDate = today
	return true, nil
}

// pruneOldFiles removes only daily log files strictly matching quickstash-YYYY-MM-DD.log
// whose date falls before the configured retention window; unrelated files are never touched.
// Reads only immutable writer fields (dir, retentionDays) so it is safe to call unlocked.
func (w *dailyFileWriter) pruneOldFiles(now time.Time) {
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		return
	}

	loc := now.Location()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	cutoff := todayStart.AddDate(0, 0, -(w.retentionDays - 1))

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		afterPrefix, ok := strings.CutPrefix(entry.Name(), logFilePrefix)
		if !ok {
			continue
		}
		datePart, ok := strings.CutSuffix(afterPrefix, logFileExt)
		if !ok {
			continue
		}
		fileDate, err := time.ParseInLocation(logDateLayout, datePart, loc)
		if err != nil {
			continue
		}
		if fileDate.Before(cutoff) {
			_ = os.Remove(filepath.Join(w.dir, entry.Name()))
		}
	}
}
