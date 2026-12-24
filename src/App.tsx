import { Bookmark, Images, Settings } from "lucide-react";
import { useEffect } from "react";
import { AppShell, type NavRailItem } from "./components/AppShell";
import { ToastViewport } from "./components/ToastViewport";
import { TooltipProvider } from "./components/Tooltip";
import {
  BookmarksSkeletonInspector,
  BookmarksSkeletonView,
  BookmarksTagSidebar,
} from "./features/bookmarks/BookmarksSkeletonView";
import { GalleryPlaceholderView } from "./features/media/GalleryPlaceholderView";
import { SettingsView } from "./features/settings/SettingsView";
import { useToastStore } from "./stores/toastStore";
import { useUIStore, type AppTab } from "./stores/uiStore";

const PRIMARY_NAV: readonly NavRailItem[] = [
  { id: "bookmarks", label: "收藏", icon: <Bookmark className="h-4 w-4" /> },
  {
    id: "gallery",
    label: "图库",
    badge: "MVP 2",
    icon: <Images className="h-4 w-4" />,
  },
];

const BOTTOM_NAV: readonly NavRailItem[] = [
  { id: "settings", label: "设置", icon: <Settings className="h-4 w-4" /> },
];

const STATIC_TAB_TITLES: Record<Exclude<AppTab, "bookmarks">, string> = {
  gallery: "本地图库",
  settings: "设置 / 外观与主题",
};

function hasOpenFloatingLayer(): boolean {
  return document.querySelector('[data-qs-floating][data-state="open"]') !== null;
}

function isAppTab(id: string): id is AppTab {
  return id === "bookmarks" || id === "gallery" || id === "settings";
}

/** Root desktop shell coordinating appearance hydration, theme attributes, and tab routing. */
export function App() {
  const activeTab = useUIStore((s) => s.activeTab);
  const themeMode = useUIStore((s) => s.themeMode);
  const palette = useUIStore((s) => s.palette);
  const tagSidebarOpen = useUIStore((s) => s.tagSidebarOpen);
  const inspectorOpen = useUIStore((s) => s.inspectorOpen);
  const setActiveTab = useUIStore((s) => s.setActiveTab);
  const setTagSidebarOpen = useUIStore((s) => s.setTagSidebarOpen);
  const toggleTagSidebar = useUIStore((s) => s.toggleTagSidebar);
  const setInspectorOpen = useUIStore((s) => s.setInspectorOpen);
  const loadAppearance = useUIStore((s) => s.loadAppearance);

  const toasts = useToastStore((s) => s.items);
  const dismissToast = useToastStore((s) => s.dismissToast);

  useEffect(() => {
    void loadAppearance();
  }, [loadAppearance]);

  useEffect(() => {
    const root = document.documentElement;
    root.setAttribute("data-palette", palette);

    const media = window.matchMedia("(prefers-color-scheme: dark)");
    const syncResolvedMode = () => {
      const resolved =
        themeMode === "system" ? (media.matches ? "dark" : "light") : themeMode;
      root.setAttribute("data-resolved-mode", resolved);
    };
    syncResolvedMode();

    if (themeMode !== "system") {
      return;
    }
    media.addEventListener("change", syncResolvedMode);
    return () => media.removeEventListener("change", syncResolvedMode);
  }, [palette, themeMode]);

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented) {
        return;
      }
      if (event.key === "Escape") {
        // Let active Radix floating menus/popovers consume Escape before closing the inspector.
        if (hasOpenFloatingLayer()) {
          return;
        }
        if (useUIStore.getState().inspectorOpen) {
          setInspectorOpen(false);
        }
        return;
      }

      const target = event.target;
      const isEditable =
        target instanceof HTMLElement &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.isContentEditable);
      if (
        !isEditable &&
        !event.ctrlKey &&
        !event.metaKey &&
        !event.altKey &&
        (event.key === "t" || event.key === "T") &&
        useUIStore.getState().activeTab === "bookmarks"
      ) {
        event.preventDefault();
        toggleTagSidebar();
      }
    };
    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, [setInspectorOpen, toggleTagSidebar]);

  const handleSelectNav = (id: string) => {
    if (isAppTab(id)) {
      setActiveTab(id);
    }
  };

  const renderHeaderLeft = () => {
    if (activeTab === "bookmarks") {
      // Dedicated slot for dynamic Bookmark breadcrumbs once the live workspace replaces the skeleton.
      return <span className="truncate text-xs font-semibold text-fg">全部收藏</span>;
    }
    return (
      <span className="truncate text-xs font-semibold text-fg">
        {STATIC_TAB_TITLES[activeTab]}
      </span>
    );
  };

  const renderWorkspace = () => {
    switch (activeTab) {
      case "bookmarks":
        return <BookmarksSkeletonView />;
      case "gallery":
        return <GalleryPlaceholderView />;
      case "settings":
        return <SettingsView />;
    }
  };

  return (
    <TooltipProvider>
      <AppShell
        primaryNav={PRIMARY_NAV}
        bottomNav={BOTTOM_NAV}
        activeNavId={activeTab}
        onSelectNav={handleSelectNav}
        headerLeft={renderHeaderLeft()}
        sidebar={
          activeTab === "bookmarks" ? (
            <BookmarksTagSidebar onCollapse={() => setTagSidebarOpen(false)} />
          ) : undefined
        }
        sidebarOpen={activeTab === "bookmarks" && tagSidebarOpen}
        onCloseSidebar={() => setTagSidebarOpen(false)}
        inspector={
          activeTab === "bookmarks" ? (
            <BookmarksSkeletonInspector onClose={() => setInspectorOpen(false)} />
          ) : undefined
        }
        inspectorOpen={activeTab === "bookmarks" && inspectorOpen}
        onCloseInspector={() => setInspectorOpen(false)}
      >
        {renderWorkspace()}
      </AppShell>
      <ToastViewport items={toasts} onDismiss={dismissToast} />
    </TooltipProvider>
  );
}
