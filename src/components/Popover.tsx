import * as PopoverPrimitive from "@radix-ui/react-popover";
import type { ComponentPropsWithoutRef } from "react";
import { cn } from "./cn";

export const Popover = PopoverPrimitive.Root;
export const PopoverTrigger = PopoverPrimitive.Trigger;
export const PopoverAnchor = PopoverPrimitive.Anchor;

export type PopoverContentProps = ComponentPropsWithoutRef<
  typeof PopoverPrimitive.Content
>;

/** Accessible floating popover panel with flat 1px border and keyboard Escape handling. */
export function PopoverContent({
  className,
  align = "start",
  sideOffset = 6,
  ...rest
}: PopoverContentProps) {
  return (
    <PopoverPrimitive.Portal>
      <PopoverPrimitive.Content
        data-qs-floating=""
        align={align}
        sideOffset={sideOffset}
        className={cn(
          "z-40 rounded-[var(--radius-lg)] border border-border-default bg-popover p-2 text-fg shadow-[var(--shadow-popover)] outline-none",
          className,
        )}
        {...rest}
      />
    </PopoverPrimitive.Portal>
  );
}
