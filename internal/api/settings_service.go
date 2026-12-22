package api

import (
	"errors"
	"log/slog"
	"strings"

	"quickstash/internal/config"
)

var errSettingsServiceUnavailable = errors.New("settings service is not initialized")

// SettingsService exposes appearance settings persistence to the frontend via MyGo RPC bindings.
// It reads and updates config.toml directly without caching stale config state in memory.
type SettingsService struct {
	configPath string
}

// NewSettingsService creates a MyGo-bindable SettingsService backed by configPath.
// An empty configPath is permitted so `mygo generate` can inspect method signatures without
// bootstrapping runtime directories.
func NewSettingsService(configPath string) *SettingsService {
	return &SettingsService{configPath: strings.TrimSpace(configPath)}
}

// GetUI reads the active theme mode and color palette from config.toml.
func (a *SettingsService) GetUI() (config.UIConfig, error) {
	if a == nil || a.configPath == "" {
		return config.UIConfig{}, errSettingsServiceUnavailable
	}
	cfg, err := config.Load(a.configPath)
	if err != nil {
		slog.Error("settings api failure", "op", "get ui", "err", err)
		return config.UIConfig{}, err
	}
	return cfg.UI, nil
}

// UpdateUI validates and atomically persists the selected theme mode and color palette.
func (a *SettingsService) UpdateUI(ui config.UIConfig) (config.UIConfig, error) {
	if a == nil || a.configPath == "" {
		return config.UIConfig{}, errSettingsServiceUnavailable
	}
	updated, err := config.UpdateUI(a.configPath, ui)
	if err != nil {
		if !errors.Is(err, config.ErrInvalidTheme) && !errors.Is(err, config.ErrInvalidPalette) {
			slog.Error("settings api failure", "op", "update ui", "err", err)
		}
		return config.UIConfig{}, err
	}
	return updated, nil
}
