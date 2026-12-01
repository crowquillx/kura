import { cloneElement, type ReactElement, useId, useState } from "react";
import { cx } from "../lib/format";

export interface TooltipProps {
  text: string;
  /** One focusable element; it receives aria-describedby. */
  children: ReactElement<{ "aria-describedby"?: string }>;
  side?: "top" | "bottom";
}

/** A text tooltip shown on hover and on keyboard focus; Escape hides it. */
export function Tooltip({ text, children, side = "top" }: TooltipProps) {
  const id = useId();
  const [open, setOpen] = useState(false);
  return (
    // The wrapper only observes hover and focus of the element inside it; that element is the interactive one.
    // eslint-disable-next-line jsx-a11y/no-static-element-interactions
    <span
      className="relative inline-flex"
      onMouseEnter={() => setOpen(true)}
      onMouseLeave={() => setOpen(false)}
      onFocus={() => setOpen(true)}
      onBlur={() => setOpen(false)}
      onKeyDown={(e) => {
        if (e.key === "Escape") setOpen(false);
      }}
    >
      {cloneElement(children, { "aria-describedby": open ? id : undefined })}
      {open ? (
        <span
          role="tooltip"
          id={id}
          className={cx(
            "pointer-events-none absolute left-1/2 z-40 w-max max-w-64 -translate-x-1/2 rounded-md border border-line-strong bg-raised px-2 py-1 text-xs text-fg shadow-pop",
            side === "top" ? "bottom-full mb-1.5" : "top-full mt-1.5",
          )}
        >
          {text}
        </span>
      ) : null}
    </span>
  );
}
