package api

import (
	"errors"
	"path/filepath"
	"testing"

	"quickstash/internal/config"
)

func TestSettingsService_Unavailable(t *testing.T) {
	svc := NewSettingsService("")
	if _, err := svc.GetUI(); !errors.Is(err, errSettingsServiceUnavailable) {
		t.Fatalf("GetUI err = %v, want %v", err, errSettingsServiceUnavailable)
	}
	if _, err := svc.UpdateUI(config.UIConfig{Theme: "light", Palette: "bamboo"}); !errors.Is(err, errSettingsServiceUnavailable) {
		t.Fatalf("UpdateUI err = %v, want %v", err, errSettingsServiceUnavailable)
	}
}

func TestSettingsService_GetAndUpdateUI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	svc := NewSettingsService(path)

	got, err := svc.GetUI()
	if err != nil {
		t.Fatalf("GetUI: %v", err)
	}
	if got.Theme != "system" || got.Palette != "bamboo" {
		t.Fatalf("GetUI = %+v, want system/bamboo", got)
	}

	updated, err := svc.UpdateUI(config.UIConfig{Theme: "light", Palette: "indigo"})
	if err != nil {
		t.Fatalf("UpdateUI: %v", err)
	}
	if updated.Theme != "light" || updated.Palette != "indigo" {
		t.Fatalf("updated = %+v, want light/indigo", updated)
	}

	if _, err := svc.UpdateUI(config.UIConfig{Theme: "bad", Palette: "indigo"}); !errors.Is(err, config.ErrInvalidTheme) {
		t.Fatalf("invalid theme err = %v, want ErrInvalidTheme", err)
	}
	if _, err := svc.UpdateUI(config.UIConfig{Theme: "dark", Palette: "bad"}); !errors.Is(err, config.ErrInvalidPalette) {
		t.Fatalf("invalid palette err = %v, want ErrInvalidPalette", err)
	}
}
