import { create } from "zustand";
import {
  DEFAULT_APPEARANCE,
  fetchAppearanceSettings,
  saveAppearanceSettings,
  type AppearanceSettings,
  type ColorPalette,
  type ThemeMode,
} from "../services/settings";

export type AppTab = "bookmarks" | "gallery" | "settings";

interface UIStoreState {
  activeTab: AppTab;
  themeMode: ThemeMode;
  palette: ColorPalette;
  appearanceLoaded: boolean;
  appearanceSaving: boolean;
  appearanceError: string | null;
  tagSidebarOpen: boolean;
  inspectorOpen: boolean;

  setActiveTab: (tab: AppTab) => void;
  setTagSidebarOpen: (open: boolean) => void;
  toggleTagSidebar: () => void;
  setInspectorOpen: (open: boolean) => void;
  toggleInspector: () => void;
  loadAppearance: () => Promise<void>;
  updateAppearance: (patch: Partial<AppearanceSettings>) => Promise<void>;
  clearAppearanceError: () => void;
}

/**
 * Shared shell UI state: active navigation tab, appearance settings hydrated from
 * config.toml, and collapsible right inspector visibility.
 */
export const useUIStore = create<UIStoreState>((set, get) => ({
  activeTab: "bookmarks",
  themeMode: DEFAULT_APPEARANCE.theme,
  palette: DEFAULT_APPEARANCE.palette,
  appearanceLoaded: false,
  appearanceSaving: false,
  appearanceError: null,
  tagSidebarOpen: true,
  inspectorOpen: false,

  setActiveTab: (tab) => set({ activeTab: tab }),
  setTagSidebarOpen: (open) => set({ tagSidebarOpen: open }),
  toggleTagSidebar: () => set((s) => ({ tagSidebarOpen: !s.tagSidebarOpen })),
  setInspectorOpen: (open) => set({ inspectorOpen: open }),
  toggleInspector: () => set((s) => ({ inspectorOpen: !s.inspectorOpen })),
  clearAppearanceError: () => set({ appearanceError: null }),

  loadAppearance: async () => {
    try {
      const cfg = await fetchAppearanceSettings();
      set({
        themeMode: cfg.theme,
        palette: cfg.palette,
        appearanceLoaded: true,
        appearanceError: null,
      });
    } catch (err) {
      const message = err instanceof Error ? err.message : "读取外观配置失败";
      set({
        appearanceLoaded: true,
        appearanceError: message,
      });
    }
  },

  updateAppearance: async (patch) => {
    const prev: AppearanceSettings = {
      theme: get().themeMode,
      palette: get().palette,
    };
    const next: AppearanceSettings = {
      theme: patch.theme ?? prev.theme,
      palette: patch.palette ?? prev.palette,
    };

    // Apply immediately for responsive theme switching, then reconcile with Go persistence.
    set({
      themeMode: next.theme,
      palette: next.palette,
      appearanceSaving: true,
      appearanceError: null,
    });

    try {
      const saved = await saveAppearanceSettings(next);
      set({
        themeMode: saved.theme,
        palette: saved.palette,
        appearanceSaving: false,
        appearanceError: null,
      });
    } catch (err) {
      const message = err instanceof Error ? err.message : "保存外观配置失败";
      set({
        themeMode: prev.theme,
        palette: prev.palette,
        appearanceSaving: false,
        appearanceError: message,
      });
    }
  },
}));
