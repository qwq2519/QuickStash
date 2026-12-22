import { X } from "lucide-react";
import { cn } from "./cn";

export type TagPillVariant = "default" | "and" | "or" | "not" | "inherited";

export interface TagPillProps {
  label: string;
  variant?: TagPillVariant;
  prefix?: string;
  onClick?: () => void;
  onRemove?: () => void;
  title?: string;
  className?: string;
}

const VARIANT_CLASSES: Record<TagPillVariant, string> = {
  default: "border-border-subtle bg-subtle text-fg-secondary",
  and: "border-accent-soft-border bg-accent-soft text-accent-soft-fg",
  or: "border-dashed border-border-strong bg-surface text-fg",
  not: "border-danger-border bg-danger-soft text-danger-fg line-through decoration-1",
  inherited: "border-dashed border-border-default bg-transparent text-fg-muted",
};

/** Square-corner (4px) tag badge supporting own, inherited, and 3-state filter semantics. */
export function TagPill({
  label,
  variant = "default",
  prefix,
  onClick,
  onRemove,
  title,
  className,
}: TagPillProps) {
  const interactive = Boolean(onClick);
  const content = (
    <>
      {prefix ? (
        <span className="font-mono text-[11px] font-bold no-underline">{prefix}</span>
      ) : null}
      <span className="truncate">{label}</span>
    </>
  );

  return (
    <span
      title={title}
      className={cn(
        "inline-flex h-[21px] max-w-full items-center gap-1 rounded-[var(--radius-tag)] border px-1.5 text-[11.5px] font-medium transition-colors duration-100",
        VARIANT_CLASSES[variant],
        interactive && "cursor-pointer hover:border-border-strong",
        className,
      )}
    >
      {onClick ? (
        <button
          type="button"
          onClick={onClick}
          className="inline-flex min-w-0 items-center gap-1 bg-transparent p-0 text-inherit cursor-pointer focus-visible:outline-none"
        >
          {content}
        </button>
      ) : (
        <span className="inline-flex min-w-0 items-center gap-1">{content}</span>
      )}
      {onRemove ? (
        <button
          type="button"
          aria-label={`移除标签 ${label}`}
          onClick={(e) => {
            e.stopPropagation();
            onRemove();
          }}
          className="ml-0.5 inline-flex h-3.5 w-3.5 items-center justify-center rounded-[2px] opacity-65 hover:bg-hover hover:opacity-100 cursor-pointer"
        >
          <X className="h-2.5 w-2.5" />
        </button>
      ) : null}
    </span>
  );
}
