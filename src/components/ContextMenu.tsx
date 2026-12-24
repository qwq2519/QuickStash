import * as ContextMenuPrimitive from "@radix-ui/react-context-menu";
import type { ComponentPropsWithoutRef } from "react";
import { cn } from "./cn";

export const ContextMenu = ContextMenuPrimitive.Root;
export const ContextMenuTrigger = ContextMenuPrimitive.Trigger;
export const ContextMenuGroup = ContextMenuPrimitive.Group;
export const ContextMenuSub = ContextMenuPrimitive.Sub;

export type ContextMenuContentProps = ComponentPropsWithoutRef<
  typeof ContextMenuPrimitive.Content
>;

/** Accessible right-click context menu panel styled with flat 1px desktop tokens. */
export function ContextMenuContent({
  className,
  ...rest
}: ContextMenuContentProps) {
  return (
    <ContextMenuPrimitive.Portal>
      <ContextMenuPrimitive.Content
        data-qs-floating=""
        className={cn(
          "z-50 min-w-[164px] overflow-hidden rounded-[var(--radius-lg)] border border-border-default bg-popover p-1 text-fg shadow-[var(--shadow-popover)] outline-none",
          className,
        )}
        {...rest}
      />
    </ContextMenuPrimitive.Portal>
  );
}

export interface ContextMenuItemProps
  extends ComponentPropsWithoutRef<typeof ContextMenuPrimitive.Item> {
  danger?: boolean;
}

/** Single actionable row inside a context menu, with optional danger styling. */
export function ContextMenuItem({
  danger = false,
  className,
  ...rest
}: ContextMenuItemProps) {
  return (
    <ContextMenuPrimitive.Item
      className={cn(
        "relative flex h-7 select-none items-center gap-2 rounded-[var(--radius-sm)] px-2 text-xs outline-none transition-colors duration-75 cursor-pointer",
        "data-[disabled]:pointer-events-none data-[disabled]:opacity-45",
        danger
          ? "text-danger-fg data-[highlighted]:bg-danger-soft"
          : "text-fg data-[highlighted]:bg-subtle",
        className,
      )}
      {...rest}
    />
  );
}

export type ContextMenuSeparatorProps = ComponentPropsWithoutRef<
  typeof ContextMenuPrimitive.Separator
>;

/** Hairline divider between logical groups inside a context menu. */
export function ContextMenuSeparator({
  className,
  ...rest
}: ContextMenuSeparatorProps) {
  return (
    <ContextMenuPrimitive.Separator
      className={cn("-mx-1 my-1 h-px bg-border-subtle", className)}
      {...rest}
    />
  );
}

export type ContextMenuLabelProps = ComponentPropsWithoutRef<
  typeof ContextMenuPrimitive.Label
>;

/** Muted section heading inside a context menu. */
export function ContextMenuLabel({
  className,
  ...rest
}: ContextMenuLabelProps) {
  return (
    <ContextMenuPrimitive.Label
      className={cn("px-2 py-1 text-[11px] font-medium text-fg-muted", className)}
      {...rest}
    />
  );
}
