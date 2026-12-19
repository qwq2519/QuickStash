package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveDataDir_EnvOverride(t *testing.T) {
	customDir := filepath.Join(t.TempDir(), "custom-data")
	got, err := resolveDataDir(customDir, func() (string, error) {
		t.Fatal("executablePath should not be called when env var is set")
		return "", nil
	})
	if err != nil {
		t.Fatalf("resolveDataDir returned error: %v", err)
	}
	if got != customDir {
		t.Fatalf("got %q, want %q", got, customDir)
	}
}

func TestResolveDataDir_DefaultAdjacentToExecutable(t *testing.T) {
	fakeExeDir := t.TempDir()
	fakeExe := filepath.Join(fakeExeDir, "QuickStash.exe")

	got, err := resolveDataDir("   ", func() (string, error) {
		return fakeExe, nil
	})
	if err != nil {
		t.Fatalf("resolveDataDir returned error: %v", err)
	}
	want := filepath.Join(fakeExeDir, DefaultDataDirName)
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestResolveDataDir_ReadsProcessEnv(t *testing.T) {
	customDir := filepath.Join(t.TempDir(), "env-data")
	t.Setenv(DataDirEnvVar, customDir)

	got, err := ResolveDataDir()
	if err != nil {
		t.Fatalf("ResolveDataDir returned error: %v", err)
	}
	if got != customDir {
		t.Fatalf("got %q, want %q", got, customDir)
	}
}

func TestBootstrapAndSaveLoad(t *testing.T) {
	root := filepath.Join(t.TempDir(), "QuickStashData")

	paths, cfg, err := Bootstrap(root)
	if err != nil {
		t.Fatalf("Bootstrap returned error: %v", err)
	}

	// Verify all managed subdirectories and default config.toml were created.
	for _, dir := range []string{paths.Root, paths.FilesDir, paths.IconsDir, paths.CacheDir, paths.LogsDir, paths.ToolsDir} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("expected directory %q to exist: %v", dir, err)
		}
		if !info.IsDir() {
			t.Fatalf("expected %q to be a directory", dir)
		}
	}
	raw, err := os.ReadFile(paths.ConfigFile)
	if err != nil {
		t.Fatalf("expected default config.toml to be created: %v", err)
	}
	if strings.Contains(string(raw), "\n  ") {
		t.Fatalf("expected unindented config.toml, got:\n%s", string(raw))
	}
	if cfg.UI.Theme != "system" {
		t.Fatalf("got default theme %q, want %q", cfg.UI.Theme, "system")
	}
	if cfg.Log.Level != "info" || cfg.Log.RetentionDays != DefaultLogRetentionDays {
		t.Fatalf("got default log config %+v, want level=info retention=%d", cfg.Log, DefaultLogRetentionDays)
	}

	// Update config, save, and reload.
	cfg.UI.Theme = "dark"
	cfg.Log.Level = "debug"
	cfg.Log.RetentionDays = 14
	cfg.Tools.FFmpegPath = "/opt/tools/ffmpeg"
	cfg.Tools.ExternalPlayerPath = "C:\\Tools\\mpv.exe"
	if err := Save(paths.ConfigFile, cfg); err != nil {
		t.Fatalf("Save returned error: %v", err)
	}

	reloaded, err := Load(paths.ConfigFile)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if reloaded != cfg {
		t.Fatalf("reloaded config %+v != saved config %+v", reloaded, cfg)
	}
}

func TestLoad_MissingFileReturnsDefault(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist.toml")
	cfg, err := Load(missing)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg != DefaultConfig() {
		t.Fatalf("got %+v, want %+v", cfg, DefaultConfig())
	}
}
