import { useEffect, useRef, useState, type ReactNode } from "react";
import { cn } from "./cn";
import { Tooltip } from "./Tooltip";

export interface NavRailItem {
  id: string;
  label: string;
  icon: ReactNode;
  badge?: string;
}

export interface AppShellProps {
  primaryNav: readonly NavRailItem[];
  bottomNav: readonly NavRailItem[];
  activeNavId: string;
  onSelectNav: (id: string) => void;
  headerLeft?: ReactNode;
  headerRight?: ReactNode;
  sidebar?: ReactNode;
  sidebarOpen?: boolean;
  onCloseSidebar?: () => void;
  children: ReactNode;
  inspector?: ReactNode;
  inspectorOpen?: boolean;
  onCloseInspector?: () => void;
}

const RAIL_WIDTH = 48;
const SIDEBAR_WIDTH = 192;
const INSPECTOR_WIDTH = 312;
const MIN_CENTER_WIDTH = 420;
const SIDEBAR_DRAWER_BREAKPOINT = 680;

/**
 * Top-level desktop layout shell implementing the integrated titlebar (Scheme B):
 * full-height 48px left icon rail, draggable 36px unified header reserving OS window
 * control space, optional slim collapsible left sidebar, flexible main workspace,
 * and responsive right inspector panel.
 */
export function AppShell({
  primaryNav,
  bottomNav,
  activeNavId,
  onSelectNav,
  headerLeft,
  headerRight,
  sidebar,
  sidebarOpen = false,
  onCloseSidebar,
  children,
  inspector,
  inspectorOpen = false,
  onCloseInspector,
}: AppShellProps) {
  const shellRef = useRef<HTMLDivElement>(null);
  const [shellWidth, setShellWidth] = useState(960);

  useEffect(() => {
    const node = shellRef.current;
    if (!node) {
      return;
    }

    const updateWidth = () => {
      if (node.clientWidth > 0) {
        setShellWidth(node.clientWidth);
      }
    };
    updateWidth();

    const observer = new ResizeObserver(updateWidth);
    observer.observe(node);
    return () => observer.disconnect();
  }, []);

  const showSidebar = Boolean(sidebar && sidebarOpen);
  const isSidebarDrawer = shellWidth < SIDEBAR_DRAWER_BREAKPOINT;
  const dockedSidebarWidth = showSidebar && !isSidebarDrawer ? SIDEBAR_WIDTH : 0;

  const showInspector = Boolean(inspector && inspectorOpen);
  const isInspectorDrawer =
    shellWidth - RAIL_WIDTH - dockedSidebarWidth - INSPECTOR_WIDTH < MIN_CENTER_WIDTH;

  const renderRailButton = (item: NavRailItem) => {
    const active = item.id === activeNavId;
    return (
      <Tooltip
        key={item.id}
        content={item.badge ? `${item.label}（${item.badge}）` : item.label}
        side="right"
      >
        <button
          type="button"
          aria-label={item.label}
          aria-current={active ? "page" : undefined}
          onClick={() => onSelectNav(item.id)}
          className={cn(
            "app-no-drag relative inline-flex h-[34px] w-[34px] items-center justify-center rounded-[var(--radius-md)] border transition-colors duration-100 cursor-pointer",
            "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-soft-border",
            active
              ? "border-accent-soft-border bg-accent-soft text-accent-soft-fg"
              : "border-transparent bg-transparent text-fg-secondary hover:bg-hover hover:text-fg",
          )}
        >
          {active ? (
            <span
              aria-hidden="true"
              className="absolute -left-[7px] top-1.5 bottom-1.5 w-[3px] rounded-r-[2px] bg-accent"
            />
          ) : null}
          {item.icon}
        </button>
      </Tooltip>
    );
  };

  return (
    <div ref={shellRef} className="flex h-full w-full overflow-hidden bg-canvas text-fg">
      {/* Leftmost 48px full-height navigation rail */}
      <aside
        aria-label="主导航"
        className="app-drag flex w-12 shrink-0 flex-col items-center justify-between border-r border-border-subtle bg-canvas py-2"
      >
        <div className="flex flex-col items-center gap-1.5">
          <div
            title="QuickStash"
            className="mb-1.5 inline-flex h-[26px] w-[26px] items-center justify-center rounded-[var(--radius-md)] bg-accent text-xs font-bold text-accent-fg"
          >
            Q
          </div>
          {primaryNav.map(renderRailButton)}
        </div>
        <div className="flex flex-col items-center gap-1.5">
          {bottomNav.map(renderRailButton)}
        </div>
      </aside>

      {/* Right column: integrated 36px titlebar + sidebar/workspace/inspector body */}
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="app-drag titlebar-safe-pad flex h-9 shrink-0 items-center justify-between gap-2 border-b border-border-subtle bg-surface pl-3.5 pr-2">
          <div className="app-no-drag flex min-w-0 items-center gap-1.5">
            {headerLeft}
          </div>
          <div className="min-w-4 flex-1" aria-hidden="true" />
          {headerRight ? (
            <div className="app-no-drag flex shrink-0 items-center gap-1.5 pr-1">
              {headerRight}
            </div>
          ) : null}
        </header>

        <div className="relative flex min-h-0 flex-1 overflow-hidden">
          {showSidebar && !isSidebarDrawer ? (
            <aside
              aria-label="侧边导航栏"
              className="flex w-[192px] shrink-0 flex-col overflow-hidden border-r border-border-subtle bg-surface"
            >
              {sidebar}
            </aside>
          ) : null}

          {showSidebar && isSidebarDrawer ? (
            <>
              <div
                aria-hidden="true"
                onClick={onCloseSidebar}
                className="absolute inset-0 z-20 bg-black/20"
              />
              <aside
                aria-label="侧边导航栏"
                className="absolute top-0 bottom-0 left-0 z-30 flex w-[min(220px,78vw)] flex-col overflow-hidden border-r border-border-default bg-surface shadow-[var(--shadow-popover)]"
              >
                {sidebar}
              </aside>
            </>
          ) : null}

          <main className="flex min-w-0 flex-1 flex-col overflow-hidden bg-surface">
            {children}
          </main>

          {showInspector && !isInspectorDrawer ? (
            <aside
              aria-label="详情检查器"
              className="flex w-[312px] shrink-0 flex-col overflow-hidden border-l border-border-subtle bg-surface"
            >
              {inspector}
            </aside>
          ) : null}

          {showInspector && isInspectorDrawer ? (
            <>
              <div
                aria-hidden="true"
                onClick={onCloseInspector}
                className="absolute inset-0 z-20 bg-black/20"
              />
              <aside
                aria-label="详情检查器"
                className="absolute top-0 right-0 bottom-0 z-30 flex w-[min(312px,86vw)] flex-col overflow-hidden border-l border-border-default bg-surface shadow-[var(--shadow-popover)]"
              >
                {inspector}
              </aside>
            </>
          ) : null}
        </div>
      </div>
    </div>
  );
}
