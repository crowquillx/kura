import { cx } from "../lib/format";

export interface SegmentedProps<V extends string> {
  label: string;
  items: readonly (readonly [value: V, label: string])[];
  value: V;
  onChange: (v: V) => void;
}

/** A row of buttons of which one is pressed. */
export function Segmented<V extends string>({ label, items, value, onChange }: SegmentedProps<V>) {
  return (
    <div className="mb-4 flex rounded-md border border-line bg-raised p-0.5 sm:w-fit" role="group" aria-label={label}>
      {items.map(([v, text]) => (
        <button
          key={v}
          type="button"
          aria-pressed={value === v}
          onClick={() => onChange(v)}
          className={cx("h-7 flex-1 rounded-sm px-3 text-sm", value === v ? "bg-surface font-medium text-fg shadow-pop" : "text-muted hover:text-fg")}
        >
          {text}
        </button>
      ))}
    </div>
  );
}
