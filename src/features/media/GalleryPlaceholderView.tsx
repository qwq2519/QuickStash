import { Images } from "lucide-react";

/** MVP 2 placeholder workspace for the local image/meme/video gallery tab. */
export function GalleryPlaceholderView() {
  return (
    <div className="flex flex-1 flex-col items-center justify-center px-6 py-10 text-center">
      <div className="flex max-w-sm flex-col items-center gap-3">
        <div className="inline-flex h-10 w-10 items-center justify-center rounded-[var(--radius-lg)] border border-border-default bg-subtle text-fg-secondary">
          <Images className="h-5 w-5" />
        </div>
        <div className="space-y-1">
          <h2 className="text-[14px] font-semibold text-fg">本地图库（MVP 2 规划）</h2>
          <p className="text-xs leading-relaxed text-fg-secondary">
            将在书签核心闭环完成后接入，复用当前多主题扁平骨架与右栏检查器，支持万级图片虚拟滚动、目录树折叠与表情包一键复制。
          </p>
        </div>
      </div>
    </div>
  );
}
