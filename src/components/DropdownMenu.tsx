import * as DropdownMenuPrimitive from "@radix-ui/react-dropdown-menu";
import { Check } from "lucide-react";
import type { ComponentPropsWithoutRef } from "react";
import { cn } from "./cn";

export const DropdownMenu = DropdownMenuPrimitive.Root;
export const DropdownMenuTrigger = DropdownMenuPrimitive.Trigger;
export const DropdownMenuGroup = DropdownMenuPrimitive.Group;
export const DropdownMenuRadioGroup = DropdownMenuPrimitive.RadioGroup;

export type DropdownMenuContentProps = ComponentPropsWithoutRef<
  typeof DropdownMenuPrimitive.Content
>;

/** Accessible dropdown menu panel styled with flat 1px desktop tokens. */
export function DropdownMenuContent({
  className,
  align = "end",
  sideOffset = 6,
  ...rest
}: DropdownMenuContentProps) {
  return (
    <DropdownMenuPrimitive.Portal>
      <DropdownMenuPrimitive.Content
        data-qs-floating=""
        align={align}
        sideOffset={sideOffset}
        className={cn(
          "z-50 min-w-[152px] overflow-hidden rounded-[var(--radius-lg)] border border-border-default bg-popover p-1 text-fg shadow-[var(--shadow-popover)] outline-none",
          className,
        )}
        {...rest}
      />
    </DropdownMenuPrimitive.Portal>
  );
}

export interface DropdownMenuItemProps
  extends ComponentPropsWithoutRef<typeof DropdownMenuPrimitive.Item> {
  danger?: boolean;
}

/** Single actionable row inside a dropdown menu, with optional danger styling. */
export function DropdownMenuItem({
  danger = false,
  className,
  ...rest
}: DropdownMenuItemProps) {
  return (
    <DropdownMenuPrimitive.Item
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

export type DropdownMenuRadioItemProps = ComponentPropsWithoutRef<
  typeof DropdownMenuPrimitive.RadioItem
>;

/** Selectable single-choice option inside a dropdown menu (e.g. sort order picker). */
export function DropdownMenuRadioItem({
  className,
  children,
  ...rest
}: DropdownMenuRadioItemProps) {
  return (
    <DropdownMenuPrimitive.RadioItem
      className={cn(
        "relative flex h-7 select-none items-center gap-2 rounded-[var(--radius-sm)] py-1 pr-2 pl-7 text-xs text-fg outline-none transition-colors duration-75 cursor-pointer",
        "data-[disabled]:pointer-events-none data-[disabled]:opacity-45 data-[highlighted]:bg-subtle",
        className,
      )}
      {...rest}
    >
      <span className="absolute left-2 inline-flex h-3.5 w-3.5 items-center justify-center text-accent">
        <DropdownMenuPrimitive.ItemIndicator>
          <Check className="h-3.5 w-3.5" />
        </DropdownMenuPrimitive.ItemIndicator>
      </span>
      {children}
    </DropdownMenuPrimitive.RadioItem>
  );
}

export type DropdownMenuSeparatorProps = ComponentPropsWithoutRef<
  typeof DropdownMenuPrimitive.Separator
>;

/** Hairline divider between logical groups inside a dropdown menu. */
export function DropdownMenuSeparator({
  className,
  ...rest
}: DropdownMenuSeparatorProps) {
  return (
    <DropdownMenuPrimitive.Separator
      className={cn("-mx-1 my-1 h-px bg-border-subtle", className)}
      {...rest}
    />
  );
}

export type DropdownMenuLabelProps = ComponentPropsWithoutRef<
  typeof DropdownMenuPrimitive.Label
>;

/** Muted section heading inside a dropdown menu. */
export function DropdownMenuLabel({
  className,
  ...rest
}: DropdownMenuLabelProps) {
  return (
    <DropdownMenuPrimitive.Label
      className={cn("px-2 py-1 text-[11px] font-medium text-fg-muted", className)}
      {...rest}
    />
  );
}
