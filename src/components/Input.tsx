import type { InputHTMLAttributes, ReactNode, TextareaHTMLAttributes } from "react";
import { cn } from "./cn";

export interface InputProps extends InputHTMLAttributes<HTMLInputElement> {
  leftIcon?: ReactNode;
  rightSlot?: ReactNode;
  wrapperClassName?: string;
}

/** Compact desktop text input with subtle flat fill and crisp focus ring. */
export function Input({
  leftIcon,
  rightSlot,
  wrapperClassName,
  className,
  ...rest
}: InputProps) {
  return (
    <div
      className={cn(
        "flex h-[30px] items-center gap-1.5 rounded-[var(--radius-md)] border border-transparent bg-subtle px-2.5 text-fg-muted transition-colors duration-100",
        "focus-within:border-accent focus-within:bg-surface focus-within:ring-2 focus-within:ring-accent-soft",
        wrapperClassName,
      )}
    >
      {leftIcon ? <span className="shrink-0 text-fg-muted">{leftIcon}</span> : null}
      <input
        className={cn(
          "min-w-0 flex-1 bg-transparent text-[12.5px] text-fg placeholder:text-fg-muted focus:outline-none",
          className,
        )}
        {...rest}
      />
      {rightSlot ? <span className="shrink-0">{rightSlot}</span> : null}
    </div>
  );
}

export type TextareaProps = TextareaHTMLAttributes<HTMLTextAreaElement>;

/** Compact desktop multi-line text input for notes and inline descriptions. */
export function Textarea({ className, ...rest }: TextareaProps) {
  return (
    <textarea
      className={cn(
        "w-full resize-none rounded-[var(--radius-md)] border border-border-subtle bg-subtle/60 px-2.5 py-2 text-xs leading-relaxed text-fg placeholder:text-fg-muted transition-colors duration-100",
        "focus:border-accent focus:bg-surface focus:outline-none focus:ring-2 focus:ring-accent-soft",
        className,
      )}
      {...rest}
    />
  );
}
