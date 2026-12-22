import { Check, Monitor, Moon, Sun } from "lucide-react";
import { cn } from "../../components/cn";
import { SegmentedControl, type SegmentedOption } from "../../components/SegmentedControl";
import { TagPill } from "../../components/TagPill";
import {
  isDesktopRuntime,
  type ColorPalette,
  type ThemeMode,
} from "../../services/settings";
import { useToastStore } from "../../stores/toastStore";
import { useUIStore } from "../../stores/uiStore";

interface PaletteOption {
  id: ColorPalette;
  name: string;
  desc: string;
  lightChips: readonly [string, string, string];
  darkChips: readonly [string, string, string];
}

const PALETTE_OPTIONS: readonly PaletteOption[] = [
  {
    id: "bamboo",
    name: "青竹素雅",
    desc: "淡雅青瓷底色，默认主题",
    lightChips: ["#fafdfb", "#eaf1ed", "#2d705c"],
    darkChips: ["#18221e", "#202d28", "#52a88d"],
  },
  {
    id: "paper",
    name: "素黄宣纸",
    desc: "温润书卷纸感，护眼耐看",
    lightChips: ["#fcfaf4", "#f1ebde", "#9a6332"],
    darkChips: ["#221f19", "#2b2720", "#cf9555"],
  },
  {
    id: "indigo",
    name: "静谧蓝紫",
    desc: "中性冷灰与靛蓝，高效利落",
    lightChips: ["#ffffff", "#f1f2f6", "#4f46e5"],
    darkChips: ["#181c25", "#202532", "#6366f1"],
  },
];

const MODE_OPTIONS: readonly SegmentedOption<ThemeMode>[] = [
  { value: "system", label: "跟随系统", icon: <Monitor className="h-3.5 w-3.5" /> },
  { value: "light", label: "浅色", icon: <Sun className="h-3.5 w-3.5" /> },
  { value: "dark", label: "深色", icon: <Moon className="h-3.5 w-3.5" /> },
];

/** Settings tab view providing multi-palette and light/dark appearance switching. */
export function SettingsView() {
  const palette = useUIStore((s) => s.palette);
  const themeMode = useUIStore((s) => s.themeMode);
  const saving = useUIStore((s) => s.appearanceSaving);
  const error = useUIStore((s) => s.appearanceError);
  const updateAppearance = useUIStore((s) => s.updateAppearance);
  const pushToast = useToastStore((s) => s.pushToast);

  const desktop = isDesktopRuntime();

  const handleSelectPalette = async (nextPalette: ColorPalette) => {
    if (nextPalette === palette) {
      return;
    }
    await updateAppearance({ palette: nextPalette });
    const latestError = useUIStore.getState().appearanceError;
    if (latestError) {
      pushToast(`切换主题失败：${latestError}`, "error");
    }
  };

  const handleSelectMode = async (nextMode: ThemeMode) => {
    if (nextMode === themeMode) {
      return;
    }
    await updateAppearance({ theme: nextMode });
    const latestError = useUIStore.getState().appearanceError;
    if (latestError) {
      pushToast(`切换明暗模式失败：${latestError}`, "error");
    }
  };

  return (
    <div className="qs-scroll flex-1 overflow-y-auto px-6 py-5">
      <div className="mx-auto flex max-w-[640px] flex-col gap-5">
        <header className="flex items-end justify-between gap-4 border-b border-border-subtle pb-3">
          <div>
            <h1 className="text-[15px] font-semibold text-fg">外观与主题</h1>
            <p className="mt-0.5 text-xs text-fg-secondary">
              扁平细线与小方角标签骨架，配色修改立即生效。
            </p>
          </div>
          <span className="font-mono text-[11px] text-fg-muted">
            {saving
              ? "正在保存…"
              : desktop
                ? "持久化至 config.toml"
                : "浏览器预览模式"}
          </span>
        </header>

        {error ? (
          <div
            role="alert"
            className="rounded-[var(--radius-md)] border border-danger-border bg-danger-soft px-3 py-2 text-xs text-danger-fg"
          >
            配置同步异常：{error}
          </div>
        ) : null}

        {/* Palette selection */}
        <section className="flex flex-col gap-2.5">
          <div>
            <h2 className="text-[13px] font-medium text-fg">配色主题</h2>
            <p className="text-[11.5px] text-fg-muted">
              所有主题均提供浅色与深色双色阶，启动底色与所选主题自动对齐。
            </p>
          </div>

          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
            {PALETTE_OPTIONS.map((option) => {
              const active = option.id === palette;
              return (
                <button
                  key={option.id}
                  type="button"
                  onClick={() => void handleSelectPalette(option.id)}
                  className={cn(
                    "flex flex-col gap-2 rounded-[var(--radius-lg)] border p-3 text-left transition-colors duration-100 cursor-pointer",
                    "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-soft-border",
                    active
                      ? "border-accent bg-selected"
                      : "border-border-default bg-surface hover:border-border-strong hover:bg-subtle/60",
                  )}
                >
                  <div className="flex w-full items-center gap-1">
                    {option.lightChips.map((hex, i) => (
                      <span
                        key={`${option.id}-l-${i}`}
                        className="h-3.5 flex-1 rounded-[3px] border border-black/10"
                        style={{ backgroundColor: hex }}
                      />
                    ))}
                    {option.darkChips.map((hex, i) => (
                      <span
                        key={`${option.id}-d-${i}`}
                        className="h-3.5 w-3.5 rounded-[3px] border border-black/15"
                        style={{ backgroundColor: hex }}
                      />
                    ))}
                  </div>

                  <div className="flex items-center justify-between gap-1">
                    <span className="text-[12.5px] font-semibold text-fg">
                      {option.name}
                    </span>
                    {active ? (
                      <Check className="h-3.5 w-3.5 text-accent" />
                    ) : null}
                  </div>
                  <p className="text-[11px] leading-snug text-fg-secondary">
                    {option.desc}
                  </p>
                </button>
              );
            })}
          </div>
        </section>

        {/* Light / Dark mode */}
        <section className="flex flex-wrap items-center justify-between gap-3 border-t border-border-subtle pt-4">
          <div>
            <h2 className="text-[13px] font-medium text-fg">明暗模式</h2>
            <p className="text-[11.5px] text-fg-muted">
              默认跟随 Windows 系统浅色 / 深色偏好。
            </p>
          </div>
          <SegmentedControl
            ariaLabel="明暗模式"
            value={themeMode}
            options={MODE_OPTIONS}
            onChange={(next) => void handleSelectMode(next)}
          />
        </section>

        {/* Compact token swatch preview */}
        <section className="flex flex-col gap-2 border-t border-border-subtle pt-4">
          <div className="text-[12px] font-medium text-fg-secondary">
            当前主题语义元素预览（小方角标签与三态筛选）
          </div>
          <div className="flex flex-wrap items-center gap-1.5 rounded-[var(--radius-md)] border border-border-subtle bg-subtle/40 p-2.5">
            <TagPill label="dev::go" variant="and" prefix="+" />
            <TagPill label="灵感设计" variant="or" prefix="~" />
            <TagPill label="已归档" variant="not" prefix="-" />
            <TagPill label="继承标签" variant="inherited" />
            <TagPill label="普通标签" variant="default" />
          </div>
        </section>
      </div>
    </div>
  );
}
