import {
  Bookmark,
  ChevronDown,
  ChevronRight,
  LayoutGrid,
  List,
  PanelLeft,
  PanelRight,
  Plus,
  Search,
  Tag,
  X,
} from "lucide-react";
import { useState } from "react";
import { Button, IconButton } from "../../components/Button";
import { cn } from "../../components/cn";
import { Input, Textarea } from "../../components/Input";
import { Kbd } from "../../components/Kbd";
import { SegmentedControl, type SegmentedOption } from "../../components/SegmentedControl";
import { TagPill } from "../../components/TagPill";
import { Tooltip } from "../../components/Tooltip";
import { useUIStore } from "../../stores/uiStore";

type BrowseViewMode = "grouped" | "flat";

const VIEW_OPTIONS: readonly SegmentedOption<BrowseViewMode>[] = [
  { value: "grouped", label: "分组", icon: <LayoutGrid className="h-3.5 w-3.5" /> },
  { value: "flat", label: "平铺", icon: <List className="h-3.5 w-3.5" /> },
];

interface SampleTagNode {
  id: string;
  label: string;
  count: number;
  children?: readonly { id: string; label: string; count: number }[];
}

const SAMPLE_TAG_TREE: readonly SampleTagNode[] = [
  {
    id: "dev",
    label: "dev",
    count: 8,
    children: [
      { id: "dev::go", label: "go", count: 4 },
      { id: "dev::db", label: "db", count: 4 },
    ],
  },
  { id: "前端参考", label: "前端参考", count: 5 },
  { id: "灵感设计", label: "灵感设计", count: 3 },
  { id: "开源工具", label: "开源工具", count: 4 },
];

/**
 * Slim left tag tree sidebar skeleton for quick tag browsing and filtering.
 * Replaced with live TagService data in the next Bookmarks integration step.
 */
export function BookmarksTagSidebar({ onCollapse }: { onCollapse: () => void }) {
  const [filterText, setFilterText] = useState("");
  const [expanded, setExpanded] = useState<Record<string, boolean>>({ dev: true });
  const [selectedTagId, setSelectedTagId] = useState<string | null>(null);

  const query = filterText.trim().toLowerCase();

  return (
    <div className="flex h-full flex-col">
      <div className="flex h-11 shrink-0 items-center justify-between border-b border-border-subtle px-2.5">
        <div className="flex items-center gap-1.5 text-xs font-semibold text-fg">
          <Tag className="h-3.5 w-3.5 text-fg-secondary" />
          <span>标签</span>
          <span className="font-mono text-[10.5px] font-normal text-fg-muted">
            (示例)
          </span>
        </div>
        <Tooltip content="收起标签栏 (T)" side="bottom">
          <IconButton size="sm" aria-label="收起标签栏" onClick={onCollapse}>
            <PanelLeft className="h-3.5 w-3.5" />
          </IconButton>
        </Tooltip>
      </div>

      <div className="border-b border-border-subtle p-2">
        <Input
          value={filterText}
          onChange={(e) => setFilterText(e.target.value)}
          placeholder="筛选标签..."
          leftIcon={<Search className="h-3 w-3" />}
          wrapperClassName="h-[26px] px-2"
          className="text-xs"
        />
      </div>

      <div className="qs-scroll flex-1 overflow-y-auto px-1.5 py-1.5">
        <div className="flex flex-col gap-0.5">
          {SAMPLE_TAG_TREE.map((node) => {
            const matchingChildren = node.children?.filter(
              (c) =>
                !query ||
                c.label.toLowerCase().includes(query) ||
                c.id.toLowerCase().includes(query),
            );
            const nodeMatches =
              !query ||
              node.label.toLowerCase().includes(query) ||
              (matchingChildren && matchingChildren.length > 0);
            if (!nodeMatches) {
              return null;
            }

            const hasChildren = Boolean(node.children && node.children.length > 0);
            const isOpen = query ? true : Boolean(expanded[node.id]);

            return (
              <div key={node.id} className="flex flex-col gap-0.5">
                <button
                  type="button"
                  onClick={() => {
                    if (hasChildren) {
                      setExpanded((prev) => ({ ...prev, [node.id]: !isOpen }));
                    }
                    setSelectedTagId((prev) => (prev === node.id ? null : node.id));
                  }}
                  className={cn(
                    "flex h-7 w-full items-center gap-1 rounded-[var(--radius-sm)] px-1.5 text-left text-xs transition-colors duration-100 cursor-pointer",
                    selectedTagId === node.id
                      ? "bg-accent-soft font-medium text-accent-soft-fg"
                      : "text-fg hover:bg-subtle",
                  )}
                >
                  <span className="inline-flex h-3.5 w-3.5 shrink-0 items-center justify-center text-fg-muted">
                    {hasChildren ? (
                      isOpen ? (
                        <ChevronDown className="h-3 w-3" />
                      ) : (
                        <ChevronRight className="h-3 w-3" />
                      )
                    ) : (
                      <span className="h-1 w-1 rounded-full bg-border-strong" />
                    )}
                  </span>
                  <span className="min-w-0 flex-1 truncate">{node.label}</span>
                  <span className="font-mono text-[10.5px] text-fg-muted">
                    {node.count}
                  </span>
                </button>

                {hasChildren && isOpen && matchingChildren ? (
                  <div className="ml-3 flex flex-col gap-0.5 border-l border-border-subtle pl-1.5">
                    {matchingChildren.map((child) => (
                      <button
                        key={child.id}
                        type="button"
                        onClick={() =>
                          setSelectedTagId((prev) => (prev === child.id ? null : child.id))
                        }
                        className={cn(
                          "flex h-[26px] w-full items-center justify-between gap-1 rounded-[var(--radius-sm)] px-1.5 text-left text-xs transition-colors duration-100 cursor-pointer",
                          selectedTagId === child.id
                            ? "bg-accent-soft font-medium text-accent-soft-fg"
                            : "text-fg-secondary hover:bg-subtle hover:text-fg",
                        )}
                      >
                        <span className="min-w-0 flex-1 truncate">{child.label}</span>
                        <span className="font-mono text-[10.5px] text-fg-muted">
                          {child.count}
                        </span>
                      </button>
                    ))}
                  </div>
                ) : null}
              </div>
            );
          })}
        </div>
      </div>

      <div className="flex items-center justify-between border-t border-border-subtle px-2.5 py-2 text-[11px] text-fg-muted">
        <span>支持 :: 多级树</span>
        <span className="font-mono">T</span>
      </div>
    </div>
  );
}

/**
 * Base layout skeleton for the Bookmarks tab before full bookmark CRUD and search
 * workflows are wired in. Features a compact search bar, slim left tag tree toggle,
 * icon-only create button, and collapsible right inspector preview.
 */
export function BookmarksSkeletonView() {
  const [viewMode, setViewMode] = useState<BrowseViewMode>("grouped");
  const [searchDraft, setSearchDraft] = useState("");
  const tagSidebarOpen = useUIStore((s) => s.tagSidebarOpen);
  const toggleTagSidebar = useUIStore((s) => s.toggleTagSidebar);
  const inspectorOpen = useUIStore((s) => s.inspectorOpen);
  const toggleInspector = useUIStore((s) => s.toggleInspector);
  const setActiveTab = useUIStore((s) => s.setActiveTab);

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {/* Compact balanced toolbar aligned with the 44px tag sidebar header */}
      <div className="flex h-11 shrink-0 items-center justify-between gap-2 border-b border-border-subtle px-3.5">
        <div className="flex min-w-0 items-center gap-1.5">
          {!tagSidebarOpen ? (
            <Tooltip content="展开标签栏 (T)" side="bottom">
              <IconButton
                aria-label="展开标签栏"
                onClick={toggleTagSidebar}
                className="h-[30px] w-[30px] border-border-subtle"
              >
                <PanelLeft className="h-3.5 w-3.5" />
              </IconButton>
            </Tooltip>
          ) : null}

          <Input
            value={searchDraft}
            onChange={(e) => setSearchDraft(e.target.value)}
            placeholder="搜索书签..."
            leftIcon={<Search className="h-3.5 w-3.5" />}
            rightSlot={<Kbd>/</Kbd>}
            wrapperClassName="w-[180px] sm:w-[230px]"
          />
        </div>

        <div className="flex items-center gap-1.5">
          <SegmentedControl
            ariaLabel="浏览视角"
            value={viewMode}
            options={VIEW_OPTIONS}
            onChange={setViewMode}
          />

          <Tooltip
            content={inspectorOpen ? "收起右侧详情栏" : "预览右侧详情栏"}
            side="bottom"
          >
            <IconButton
              active={inspectorOpen}
              aria-label={inspectorOpen ? "收起详情栏" : "展开详情栏"}
              onClick={toggleInspector}
              className="h-[30px] w-[30px]"
            >
              <PanelRight className="h-3.5 w-3.5" />
            </IconButton>
          </Tooltip>

          <Tooltip content="新建收藏（Ctrl+N，下一步接入）" side="bottom">
            <Button
              variant="primary"
              aria-label="新建收藏"
              disabled
              className="h-[30px] w-[30px] px-0"
            >
              <Plus className="h-4 w-4" />
            </Button>
          </Tooltip>
        </div>
      </div>

      {/* Main workspace skeleton canvas */}
      <div className="qs-scroll flex flex-1 flex-col items-center justify-center overflow-y-auto px-6 py-10 text-center">
        <div className="flex max-w-md flex-col items-center gap-3">
          <div className="inline-flex h-10 w-10 items-center justify-center rounded-[var(--radius-lg)] border border-border-default bg-subtle text-accent">
            <Bookmark className="h-5 w-5" />
          </div>
          <div className="space-y-1">
            <h2 className="text-[14px] font-semibold text-fg">
              收藏工作区骨架已就绪（{viewMode === "grouped" ? "按网站分组" : "平铺列表"}）
            </h2>
            <p className="text-xs leading-relaxed text-fg-secondary">
              左侧新增可折叠窄标签栏（快捷键 <Kbd>T</Kbd>），顶栏搜索框已收窄克制，新建按钮已精简为纯{" "}
              <code className="font-mono text-fg">+</code> 图标。
            </p>
          </div>
          <div className="mt-1 flex flex-wrap items-center justify-center gap-2">
            <Button variant="default" onClick={toggleInspector}>
              <PanelRight className="h-3.5 w-3.5" />
              <span>{inspectorOpen ? "收起右栏检查器" : "预览右栏检查器"}</span>
            </Button>
            <Button variant="ghost" onClick={() => setActiveTab("settings")}>
              前往外观设置切换主题
            </Button>
          </div>
        </div>
      </div>
    </div>
  );
}

/** Placeholder content rendered inside the collapsible right inspector during skeleton stage. */
export function BookmarksSkeletonInspector({ onClose }: { onClose: () => void }) {
  return (
    <div className="flex h-full flex-col">
      <div className="flex items-start justify-between gap-2 border-b border-border-subtle px-3.5 py-3">
        <div className="min-w-0">
          <div className="truncate text-[13.5px] font-semibold text-fg">
            详情检查器（骨架占位）
          </div>
          <div className="mt-0.5 truncate font-mono text-[11px] text-fg-muted">
            选中网站或网页后在此原地编辑
          </div>
        </div>
        <IconButton size="sm" aria-label="收起右栏" onClick={onClose}>
          <X className="h-3.5 w-3.5" />
        </IconButton>
      </div>

      <div className="qs-scroll flex flex-1 flex-col gap-4 overflow-y-auto px-3.5 py-3">
        <div className="space-y-1.5">
          <div className="text-[11px] font-semibold text-fg-muted">备注预览</div>
          <Textarea
            rows={3}
            readOnly
            value="窗口剩余主区不足 420px 时，此检查器会自动退化为右侧覆盖抽屉，避免挤压主工作区。按 Esc 可随时收起。"
          />
        </div>

        <div className="space-y-1.5">
          <div className="text-[11px] font-semibold text-fg-muted">自身与继承标签样式</div>
          <div className="flex flex-wrap gap-1.5">
            <TagPill label="dev::go" variant="and" />
            <TagPill label="开源工具" variant="default" />
            <TagPill label="继承自网站" variant="inherited" />
          </div>
        </div>
      </div>

      <div className="flex items-center justify-between border-t border-border-subtle px-3.5 py-2.5 text-[11px] text-fg-muted">
        <span>宽 312px · 按需展开</span>
        <Kbd>Esc</Kbd>
      </div>
    </div>
  );
}
