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
	if cfg.UI.Theme != "system" || cfg.UI.Palette != "bamboo" {
		t.Fatalf("got default UI config %+v, want theme=system palette=bamboo", cfg.UI)
	}
	if cfg.Log.Level != "info" || cfg.Log.RetentionDays != DefaultLogRetentionDays {
		t.Fatalf("got default log config %+v, want level=info retention=%d", cfg.Log, DefaultLogRetentionDays)
	}

	// Update config, save, and reload.
	cfg.UI.Theme = "dark"
	cfg.UI.Palette = "paper"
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

func TestUpdateUI_PreservesOtherFieldsAndValidates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	initial := DefaultConfig()
	initial.Log.Level = "debug"
	initial.Tools.FFmpegPath = "/custom/ffmpeg"
	if err := Save(path, initial); err != nil {
		t.Fatalf("Save initial config: %v", err)
	}

	updated, err := UpdateUI(path, UIConfig{Theme: "DARK", Palette: "Paper"})
	if err != nil {
		t.Fatalf("UpdateUI returned error: %v", err)
	}
	if updated.Theme != "dark" || updated.Palette != "paper" {
		t.Fatalf("updated = %+v, want dark/paper", updated)
	}

	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load after UpdateUI: %v", err)
	}
	if reloaded.UI != updated {
		t.Fatalf("reloaded.UI = %+v, want %+v", reloaded.UI, updated)
	}
	if reloaded.Log.Level != "debug" || reloaded.Tools.FFmpegPath != "/custom/ffmpeg" {
		t.Fatalf("UpdateUI clobbered non-UI sections: %+v", reloaded)
	}

	if _, err := UpdateUI(path, UIConfig{Theme: "neon", Palette: "bamboo"}); err == nil {
		t.Fatal("expected error for invalid theme")
	}
	if _, err := UpdateUI(path, UIConfig{Theme: "light", Palette: "unknown"}); err == nil {
		t.Fatal("expected error for invalid palette")
	}
}

func TestNewPaths_RejectsEmptyRoot(t *testing.T) {
	for _, raw := range []string{"", "   "} {
		if _, err := NewPaths(raw); err == nil {
			t.Fatalf("NewPaths(%q) expected error, got nil", raw)
		}
	}
}

func TestBootstrap_CorruptConfigPreservesOriginalFile(t *testing.T) {
	root := filepath.Join(t.TempDir(), "QuickStashData")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	cfgPath := filepath.Join(root, "config.toml")
	corrupt := "[ui\ntheme = \"dark\"\n"
	if err := os.WriteFile(cfgPath, []byte(corrupt), 0o644); err != nil {
		t.Fatalf("write corrupt config: %v", err)
	}

	if _, _, err := Bootstrap(root); err == nil {
		t.Fatal("Bootstrap expected parse error on corrupt config.toml")
	}

	after, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config after failed Bootstrap: %v", err)
	}
	if string(after) != corrupt {
		t.Fatalf("corrupt config was overwritten: got %q, want %q", string(after), corrupt)
	}
}

func TestNormalizeConfig_LevelsAndFallbacks(t *testing.T) {
	tests := []struct {
		name string
		in   Config
		want Config
	}{
		{
			name: "warning alias normalizes to warn",
			in: Config{
				UI:    UIConfig{Theme: " LIGHT ", Palette: " Indigo "},
				Log:   LogConfig{Level: " WARNING ", RetentionDays: 10},
				Tools: ToolsConfig{FFmpegPath: "  /bin/ffmpeg  ", ExternalPlayerPath: "  mpv  "},
			},
			want: Config{
				UI:    UIConfig{Theme: "light", Palette: "indigo"},
				Log:   LogConfig{Level: "warn", RetentionDays: 10},
				Tools: ToolsConfig{FFmpegPath: "/bin/ffmpeg", ExternalPlayerPath: "mpv"},
			},
		},
		{
			name: "invalid values fall back to defaults",
			in: Config{
				UI:  UIConfig{Theme: "neon", Palette: "rainbow"},
				Log: LogConfig{Level: "verbose", RetentionDays: 0},
			},
			want: DefaultConfig(),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.in
			normalizeConfig(&cfg)
			if cfg != tc.want {
				t.Fatalf("normalizeConfig(%+v) = %+v, want %+v", tc.in, cfg, tc.want)
			}
		})
	}
}
