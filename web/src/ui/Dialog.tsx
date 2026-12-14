import { type ReactNode, useEffect, useId, useRef } from "react";
import { createPortal } from "react-dom";
import { cx } from "../lib/format";
import { IconX } from "./icons";
import { IconButton } from "./primitives";

const FOCUSABLE =
  'a[href],button:not([disabled]),input:not([disabled]):not([type="hidden"]),select:not([disabled]),textarea:not([disabled]),summary,[tabindex]:not([tabindex="-1"])';

function focusables(root: HTMLElement): HTMLElement[] {
  return [...root.querySelectorAll<HTMLElement>(FOCUSABLE)].filter(
    (el) => !el.hasAttribute("inert") && el.getClientRects().length > 0,
  );
}

let openCount = 0;

export interface DialogProps {
  open: boolean;
  onClose: () => void;
  title: ReactNode;
  description?: ReactNode;
  children: ReactNode;
  footer?: ReactNode;
  /** "modal" is centred; "drawer" slides in from the right edge. */
  variant?: "modal" | "drawer";
  size?: "sm" | "md" | "lg" | "xl";
}

const WIDTH = { sm: "max-w-md", md: "max-w-xl", lg: "max-w-3xl", xl: "max-w-5xl" };

/**
 * A modal dialog: focus moves in on open and back on close, Tab cycles
 * inside, Escape and the backdrop close it, and the page behind does not
 * scroll.
 */
export function Dialog(props: DialogProps) {
  if (!props.open) return null;
  return createPortal(<DialogBody {...props} />, document.body);
}

function DialogBody({ onClose, title, description, children, footer, variant = "modal", size = "md" }: DialogProps) {
  const panel = useRef<HTMLDivElement>(null);
  const titleId = useId();
  const descId = useId();
  const closeRef = useRef(onClose);
  useEffect(() => {
    closeRef.current = onClose;
  });

  useEffect(() => {
    const previous = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const node = panel.current;
    if (node) {
      const preferred = node.querySelector<HTMLElement>("[data-autofocus]");
      const first = preferred ?? focusables(node).find((el) => !el.hasAttribute("data-dialog-close")) ?? node;
      first.focus();
    }
    openCount++;
    const root = document.documentElement;
    const overflow = root.style.overflow;
    root.style.overflow = "hidden";
    return () => {
      openCount--;
      if (openCount === 0) root.style.overflow = overflow;
      previous?.focus();
    };
  }, []);

  function onKeyDown(e: React.KeyboardEvent<HTMLDivElement>) {
    if (e.key === "Escape") {
      e.stopPropagation();
      closeRef.current();
      return;
    }
    if (e.key !== "Tab" || !panel.current) return;
    const items = focusables(panel.current);
    const first = items[0];
    const last = items[items.length - 1];
    if (!first || !last) {
      e.preventDefault();
      return;
    }
    const active = document.activeElement;
    if (e.shiftKey && (active === first || active === panel.current)) {
      e.preventDefault();
      last.focus();
    } else if (!e.shiftKey && active === last) {
      e.preventDefault();
      first.focus();
    }
  }

  const drawer = variant === "drawer";
  return (
    // The backdrop is a pointer convenience; Escape and the close button are the keyboard paths.
    // eslint-disable-next-line jsx-a11y/no-static-element-interactions
    <div
      className={cx("fixed inset-0 z-50 flex bg-backdrop animate-fade-in", drawer ? "justify-end" : "items-center justify-center p-3 sm:p-6")}
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) closeRef.current();
      }}
      data-kura-dialog=""
    >
      {/* eslint-disable-next-line jsx-a11y/no-noninteractive-element-interactions */}
      <div
        ref={panel}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        aria-describedby={description ? descId : undefined}
        tabIndex={-1}
        onKeyDown={onKeyDown}
        className={cx(
          "flex min-h-0 w-full flex-col border-line bg-surface shadow-pop outline-none",
          drawer
            ? cx("h-full border-l animate-slide-in", size === "sm" ? "max-w-md" : size === "md" ? "max-w-2xl" : "max-w-4xl")
            : cx("max-h-full rounded-xl border", WIDTH[size]),
        )}
      >
        <div className="flex items-start justify-between gap-3 border-b border-line px-4 py-3">
          <div className="min-w-0">
            <h2 id={titleId} className="text-lg font-semibold wrap-anywhere">
              {title}
            </h2>
            {description ? (
              <p id={descId} className="mt-0.5 text-sm text-muted">
                {description}
              </p>
            ) : null}
          </div>
          <IconButton label="Close" size="sm" onClick={() => closeRef.current()} data-dialog-close="">
            <IconX />
          </IconButton>
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto px-4 py-4">{children}</div>
        {footer ? <div className="flex flex-wrap items-center justify-end gap-2 border-t border-line px-4 py-3">{footer}</div> : null}
      </div>
    </div>
  );
}
