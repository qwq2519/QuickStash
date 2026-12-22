import { isMyGo } from "mygo-runtime";
import { SettingsService, type UIConfig } from "../mygo";

export type ThemeMode = "system" | "light" | "dark";
export type ColorPalette = "bamboo" | "paper" | "indigo";

export interface AppearanceSettings {
  theme: ThemeMode;
  palette: ColorPalette;
}

export const DEFAULT_APPEARANCE: AppearanceSettings = {
  theme: "system",
  palette: "bamboo",
};

function normalizeThemeMode(raw: string | undefined): ThemeMode {
  if (raw === "light" || raw === "dark" || raw === "system") {
    return raw;
  }
  return DEFAULT_APPEARANCE.theme;
}

function normalizePalette(raw: string | undefined): ColorPalette {
  if (raw === "bamboo" || raw === "paper" || raw === "indigo") {
    return raw;
  }
  return DEFAULT_APPEARANCE.palette;
}

function toAppearance(cfg: UIConfig): AppearanceSettings {
  return {
    theme: normalizeThemeMode(cfg.theme),
    palette: normalizePalette(cfg.palette),
  };
}

/** Reports whether the page is running inside a live MyGo desktop window. */
export function isDesktopRuntime(): boolean {
  return isMyGo();
}

/** Loads persisted appearance settings from Go config.toml, or defaults in browser dev mode. */
export async function fetchAppearanceSettings(): Promise<AppearanceSettings> {
  if (!isMyGo()) {
    return DEFAULT_APPEARANCE;
  }
  const cfg = await SettingsService.getUI();
  return toAppearance(cfg);
}

/** Persists appearance settings to Go config.toml when running in the desktop runtime. */
export async function saveAppearanceSettings(
  next: AppearanceSettings,
): Promise<AppearanceSettings> {
  if (!isMyGo()) {
    return next;
  }
  const updated = await SettingsService.updateUI({
    theme: next.theme,
    palette: next.palette,
  });
  return toAppearance(updated);
}
