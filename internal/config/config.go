package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	// DataDirEnvVar overrides the default portable data directory location.
	DataDirEnvVar = "QUICKSTASH_DATA_DIR"

	// DefaultDataDirName is created alongside the executable when DataDirEnvVar is unset.
	DefaultDataDirName = "QuickStashData"
)

// Paths holds the resolved absolute locations inside the portable data directory.
type Paths struct {
	Root       string
	DBFile     string
	ConfigFile string
	FilesDir   string
	IconsDir   string
	CacheDir   string
	ToolsDir   string
}

// Config represents user-editable settings persisted in config.toml.
type Config struct {
	UI    UIConfig    `toml:"ui" json:"ui"`
	Tools ToolsConfig `toml:"tools" json:"tools"`
}

// UIConfig stores appearance preferences.
type UIConfig struct {
	// Theme is one of "system", "light", or "dark".
	Theme string `toml:"theme" json:"theme"`
}

// ToolsConfig stores optional external binary paths (zero hard runtime dependency).
type ToolsConfig struct {
	FFmpegPath         string `toml:"ffmpeg_path" json:"ffmpegPath"`
	ExternalPlayerPath string `toml:"external_player_path" json:"externalPlayerPath"`
}

// DefaultConfig returns the baseline configuration used when config.toml does not exist yet.
func DefaultConfig() Config {
	return Config{
		UI: UIConfig{
			Theme: "system",
		},
	}
}

// ResolveDataDir determines the portable data directory root.
// If QUICKSTASH_DATA_DIR is set, that path is used; otherwise it defaults to
// <executable-dir>/QuickStashData.
func ResolveDataDir() (string, error) {
	return resolveDataDir(os.Getenv(DataDirEnvVar), os.Executable)
}

func resolveDataDir(envVal string, executablePath func() (string, error)) (string, error) {
	if trimmed := strings.TrimSpace(envVal); trimmed != "" {
		abs, err := filepath.Abs(trimmed)
		if err != nil {
			return "", fmt.Errorf("resolve %s path: %w", DataDirEnvVar, err)
		}
		return abs, nil
	}

	exePath, err := executablePath()
	if err != nil {
		return "", fmt.Errorf("locate executable path: %w", err)
	}
	absExe, err := filepath.Abs(exePath)
	if err != nil {
		return "", fmt.Errorf("resolve executable directory: %w", err)
	}
	return filepath.Join(filepath.Dir(absExe), DefaultDataDirName), nil
}

// NewPaths builds the portable directory layout rooted at root.
func NewPaths(root string) (Paths, error) {
	trimmed := strings.TrimSpace(root)
	if trimmed == "" {
		return Paths{}, errors.New("data directory root cannot be empty")
	}
	absRoot, err := filepath.Abs(trimmed)
	if err != nil {
		return Paths{}, fmt.Errorf("resolve data directory root: %w", err)
	}
	return Paths{
		Root:       absRoot,
		DBFile:     filepath.Join(absRoot, "quickstash.db"),
		ConfigFile: filepath.Join(absRoot, "config.toml"),
		FilesDir:   filepath.Join(absRoot, "files"),
		IconsDir:   filepath.Join(absRoot, "icons"),
		CacheDir:   filepath.Join(absRoot, "cache"),
		ToolsDir:   filepath.Join(absRoot, "tools"),
	}, nil
}

// EnsureDirs creates the portable root directory and its managed subdirectories if missing.
func (p Paths) EnsureDirs() error {
	dirs := []string{
		p.Root,
		p.FilesDir,
		p.IconsDir,
		p.CacheDir,
		p.ToolsDir,
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create directory %q: %w", dir, err)
		}
	}
	return nil
}

// Load reads config.toml from path. When the file does not exist, it returns DefaultConfig.
func Load(path string) (Config, error) {
	cfg := DefaultConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return Config{}, fmt.Errorf("read config %q: %w", path, err)
	}
	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %q: %w", path, err)
	}
	normalizeConfig(&cfg)
	return cfg, nil
}

// Save writes cfg to path atomically via a temporary file in the same directory.
func Save(path string, cfg Config) error {
	normalizeConfig(&cfg)

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create config directory %q: %w", dir, err)
	}

	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(cfg); err != nil {
		return fmt.Errorf("encode config: %w", err)
	}

	tmp, err := os.CreateTemp(dir, "config-*.toml.tmp")
	if err != nil {
		return fmt.Errorf("create temp config file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(buf.Bytes()); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp config file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp config file: %w", err)
	}

	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace config %q: %w", path, err)
	}
	cleanup = false
	return nil
}

// Bootstrap resolves the data directory (using rootOverride if non-empty),
// ensures required directories exist, and loads or initializes config.toml.
func Bootstrap(rootOverride string) (Paths, Config, error) {
	root := strings.TrimSpace(rootOverride)
	if root == "" {
		var err error
		root, err = ResolveDataDir()
		if err != nil {
			return Paths{}, Config{}, err
		}
	}

	paths, err := NewPaths(root)
	if err != nil {
		return Paths{}, Config{}, err
	}
	if err := paths.EnsureDirs(); err != nil {
		return Paths{}, Config{}, err
	}

	_, statErr := os.Stat(paths.ConfigFile)
	cfg, err := Load(paths.ConfigFile)
	if err != nil {
		return Paths{}, Config{}, err
	}
	if errors.Is(statErr, os.ErrNotExist) {
		if err := Save(paths.ConfigFile, cfg); err != nil {
			return Paths{}, Config{}, err
		}
	}
	return paths, cfg, nil
}

func normalizeConfig(cfg *Config) {
	switch strings.ToLower(strings.TrimSpace(cfg.UI.Theme)) {
	case "light", "dark", "system":
		cfg.UI.Theme = strings.ToLower(strings.TrimSpace(cfg.UI.Theme))
	default:
		cfg.UI.Theme = "system"
	}
	cfg.Tools.FFmpegPath = strings.TrimSpace(cfg.Tools.FFmpegPath)
	cfg.Tools.ExternalPlayerPath = strings.TrimSpace(cfg.Tools.ExternalPlayerPath)
}
