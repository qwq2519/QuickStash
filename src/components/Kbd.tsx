import type { ReactNode } from "react";
import { cn } from "./cn";

export interface KbdProps {
  children: ReactNode;
  className?: string;
}

/** Compact monospace keyboard shortcut hint badge. */
export function Kbd({ children, className }: KbdProps) {
  return (
    <kbd
      className={cn(
        "inline-flex h-[18px] min-w-[18px] items-center justify-center rounded-[var(--radius-sm)] border border-border-default bg-surface px-1 font-mono text-[10.5px] leading-none text-fg-muted",
        className,
      )}
    >
      {children}
    </kbd>
  );
}
