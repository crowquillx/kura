import { type KeyboardEvent, type ReactNode, useId, useRef } from "react";
import { cx } from "../lib/format";

export interface TabItem<V extends string> {
  value: V;
  label: ReactNode;
  count?: number | undefined;
}

export interface TabsProps<V extends string> {
  items: TabItem<V>[];
  value: V;
  onChange: (v: V) => void;
  label: string;
  /** The panel for the selected tab. */
  children: ReactNode;
  className?: string;
}

/** Tabs with the roving-tabindex keyboard pattern (arrows, Home, End). */
export function Tabs<V extends string>({ items, value, onChange, label, children, className }: TabsProps<V>) {
  const base = useId();
  const list = useRef<HTMLDivElement>(null);

  function onKeyDown(e: KeyboardEvent<HTMLDivElement>) {
    const i = items.findIndex((t) => t.value === value);
    let next: number;
    if (e.key === "ArrowRight") next = (i + 1) % items.length;
    else if (e.key === "ArrowLeft") next = (i - 1 + items.length) % items.length;
    else if (e.key === "Home") next = 0;
    else if (e.key === "End") next = items.length - 1;
    else return;
    e.preventDefault();
    const item = items[next];
    if (!item) return;
    onChange(item.value);
    list.current?.querySelector<HTMLElement>(`[data-tab="${item.value}"]`)?.focus();
  }

  return (
    <div className={className}>
      <div
        ref={list}
        role="tablist"
        aria-label={label}
        tabIndex={-1}
        onKeyDown={onKeyDown}
        className="-mx-1 flex gap-1 overflow-x-auto border-b border-line px-1"
      >
        {items.map((t) => {
          const selected = t.value === value;
          return (
            <button
              key={t.value}
              type="button"
              role="tab"
              id={`${base}-tab-${t.value}`}
              data-tab={t.value}
              aria-selected={selected}
              aria-controls={`${base}-panel`}
              tabIndex={selected ? 0 : -1}
              onClick={() => onChange(t.value)}
              className={cx(
                "-mb-px flex shrink-0 items-center gap-1.5 border-b-2 px-2.5 py-2 text-sm transition-colors",
                selected ? "border-accent font-medium text-fg" : "border-transparent text-muted hover:text-fg",
              )}
            >
              {t.label}
              {t.count !== undefined ? (
                <span className="rounded-full bg-raised px-1.5 text-2xs text-muted tnum">{t.count}</span>
              ) : null}
            </button>
          );
        })}
      </div>
      <div role="tabpanel" id={`${base}-panel`} aria-labelledby={`${base}-tab-${value}`} className="pt-4">
        {children}
      </div>
    </div>
  );
}
