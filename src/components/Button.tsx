import type { ButtonHTMLAttributes, ReactNode } from "react";
import { cn } from "./cn";

export type ButtonVariant = "default" | "primary" | "ghost" | "danger";
export type ButtonSize = "sm" | "md";

export interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant;
  size?: ButtonSize;
  children: ReactNode;
}

const VARIANT_CLASSES: Record<ButtonVariant, string> = {
  default:
    "border border-border-default bg-surface text-fg hover:bg-subtle hover:border-border-strong",
  primary:
    "border border-accent bg-accent text-accent-fg hover:bg-accent-hover hover:border-accent-hover",
  ghost:
    "border border-transparent bg-transparent text-fg-secondary hover:bg-subtle hover:text-fg",
  danger:
    "border border-transparent bg-transparent text-danger-fg hover:bg-danger-soft hover:border-danger-border",
};

const SIZE_CLASSES: Record<ButtonSize, string> = {
  sm: "h-7 px-2 text-xs gap-1",
  md: "h-[30px] px-2.5 text-xs gap-1.5",
};

/** Compact desktop button following flat hairline styling. */
export function Button({
  variant = "default",
  size = "md",
  type = "button",
  className,
  children,
  ...rest
}: ButtonProps) {
  return (
    <button
      type={type}
      className={cn(
        "inline-flex items-center justify-center rounded-[var(--radius-md)] font-medium whitespace-nowrap transition-colors duration-100 cursor-pointer",
        "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-soft-border",
        "disabled:pointer-events-none disabled:opacity-45",
        VARIANT_CLASSES[variant],
        SIZE_CLASSES[size],
        className,
      )}
      {...rest}
    >
      {children}
    </button>
  );
}

export interface IconButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  active?: boolean;
  size?: "sm" | "md";
  children: ReactNode;
}

/** Square icon-only desktop button for toolbars, inspector headers, and rail actions. */
export function IconButton({
  active = false,
  size = "md",
  type = "button",
  className,
  children,
  ...rest
}: IconButtonProps) {
  return (
    <button
      type={type}
      className={cn(
        "inline-flex items-center justify-center rounded-[var(--radius-sm)] border transition-colors duration-100 cursor-pointer",
        "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-soft-border",
        "disabled:pointer-events-none disabled:opacity-45",
        size === "sm" ? "h-6 w-6" : "h-7 w-7",
        active
          ? "border-accent-soft-border bg-accent-soft text-accent-soft-fg"
          : "border-transparent bg-transparent text-fg-secondary hover:bg-subtle hover:text-fg",
        className,
      )}
      {...rest}
    >
      {children}
    </button>
  );
}
