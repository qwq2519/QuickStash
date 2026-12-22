import { X } from "lucide-react";
import { cn } from "./cn";

export interface ToastMessage {
  id: number;
  message: string;
  tone: "info" | "error";
}

export interface ToastViewportProps {
  items: readonly ToastMessage[];
  onDismiss: (id: number) => void;
}

/** Pure presentational toast stack pinned to the bottom-right corner of the window. */
export function ToastViewport({ items, onDismiss }: ToastViewportProps) {
  if (items.length === 0) {
    return null;
  }

  return (
    <div
      aria-live="polite"
      className="pointer-events-none fixed right-3 bottom-3 z-50 flex w-72 flex-col gap-1.5"
    >
      {items.map((item) => (
        <div
          key={item.id}
          role={item.tone === "error" ? "alert" : "status"}
          className={cn(
            "pointer-events-auto flex items-center justify-between gap-2 rounded-[var(--radius-md)] border px-2.5 py-2 text-xs shadow-[var(--shadow-popover)]",
            item.tone === "error"
              ? "border-danger-border bg-danger-soft text-danger-fg"
              : "border-border-default bg-popover text-fg",
          )}
        >
          <span className="min-w-0 flex-1 break-words">{item.message}</span>
          <button
            type="button"
            aria-label="关闭提示"
            onClick={() => onDismiss(item.id)}
            className="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded-[var(--radius-sm)] opacity-70 hover:bg-hover hover:opacity-100 cursor-pointer"
          >
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      ))}
    </div>
  );
}
