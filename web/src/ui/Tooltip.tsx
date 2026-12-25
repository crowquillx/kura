import { cloneElement, type ReactElement, type ReactNode, useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { cx } from "../lib/format";

export interface TooltipProps {
  text: ReactNode;
  /** One focusable element; it receives aria-describedby. */
  children: ReactElement<{ "aria-describedby"?: string; "aria-expanded"?: boolean; onClick?: (e: React.MouseEvent) => void }>;
  /**
   * The trigger does nothing else: a click or a tap pins the text open
   * until the next click, a tap elsewhere or Escape. Without it, a click is
   * left to the trigger and the text shows on hover and keyboard focus.
   */
  toggle?: boolean;
}

/** Half the widest tooltip (max-w-64) plus a margin: how close to the viewport edge its centre may come. */
const HALF = 136;

function placement(trigger: Element): { left: number; top: number; below: boolean } {
  const r = trigger.getBoundingClientRect();
  const vw = window.innerWidth || 1024;
  const below = r.top < 72;
  const left = Math.min(Math.max(r.left + r.width / 2, Math.min(HALF, vw / 2)), Math.max(vw - HALF, vw / 2));
  return { left, top: below ? r.bottom + 6 : r.top - 6, below };
}

function keyboardFocus(el: Element): boolean {
  try {
    return el.matches(":focus-visible");
  } catch {
    return true;
  }
}

/**
 * Text about an element, reachable by every way of pointing: mouse hover,
 * keyboard focus and, with `toggle`, a tap. The text is always in the
 * document and named by aria-describedby, so a screen reader reads it with
 * the element whether or not it is shown. Escape hides it. It lives at the
 * end of the body and is placed in the viewport, so a scrolling table or
 * drawer does not clip it and the text around the trigger does not include
 * it (a search of the page, a copy, a row's text content).
 */
export function Tooltip({ text, children, toggle = false }: TooltipProps) {
  const id = useId();
  const wrap = useRef<HTMLSpanElement>(null);
  const leave = useRef<number | undefined>(undefined);
  const tip = useRef<HTMLSpanElement>(null);
  const [hover, setHover] = useState(false);
  const [focus, setFocus] = useState(false);
  const [pinned, setPinned] = useState(false);
  const [pos, setPos] = useState<ReturnType<typeof placement> | null>(null);
  const open = hover || focus || pinned;

  useLayoutEffect(() => {
    if (!open || !wrap.current) return;
    setPos(placement(wrap.current));
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const hide = () => {
      setHover(false);
      setFocus(false);
      setPinned(false);
    };
    // Focus outlasts a scroll: the browser scrolls a newly focused trigger into view.
    const scrolled = () => {
      setHover(false);
      setPinned(false);
      if (wrap.current) setPos(placement(wrap.current));
    };
    const outside = (e: PointerEvent) => {
      const t = e.target as Node;
      if (wrap.current && !wrap.current.contains(t) && !tip.current?.contains(t)) hide();
    };
    window.addEventListener("scroll", scrolled, true);
    window.addEventListener("resize", hide);
    document.addEventListener("pointerdown", outside);
    return () => {
      window.removeEventListener("scroll", scrolled, true);
      window.removeEventListener("resize", hide);
      document.removeEventListener("pointerdown", outside);
    };
  }, [open]);

  useEffect(() => () => window.clearTimeout(leave.current), []);

  const child = children.props;
  return (
    // The wrapper observes hover, focus and Escape of the element inside it; that element is the interactive one.
    // eslint-disable-next-line jsx-a11y/no-static-element-interactions
    <span
      ref={wrap}
      className="inline-flex max-w-full"
      onPointerEnter={(e) => {
        if (e.pointerType !== "mouse") return;
        window.clearTimeout(leave.current);
        setHover(true);
      }}
      onPointerLeave={(e) => {
        if (e.pointerType !== "mouse") return;
        // A short grace, so the pointer can cross the gap onto the text.
        leave.current = window.setTimeout(() => setHover(false), 120);
      }}
      onFocus={(e) => {
        if (keyboardFocus(e.target)) setFocus(true);
      }}
      onBlur={() => {
        setFocus(false);
        setPinned(false);
      }}
      onKeyDown={(e) => {
        if (e.key === "Escape" && open) {
          // Hide the text first; a second Escape reaches a dialog around it.
          e.stopPropagation();
          setHover(false);
          setFocus(false);
          setPinned(false);
        }
      }}
    >
      {cloneElement(children, {
        "aria-describedby": id,
        ...(toggle
          ? {
              "aria-expanded": pinned,
              onClick: (e: React.MouseEvent) => {
                child.onClick?.(e);
                setPinned((p) => !p);
              },
            }
          : {}),
      })}
      {createPortal(
        // The text can be pointed at too, so the pointer can rest on it while reading:
        // React counts it as inside the wrapper, whose enter and leave cover it.
        <span
          ref={tip}
          role="tooltip"
          id={id}
          hidden={!open}
          style={pos ? { left: pos.left, top: pos.top } : undefined}
          className={cx(
            "fixed z-[60] w-max max-w-64 -translate-x-1/2 whitespace-normal rounded-md border border-line-strong bg-raised px-2 py-1 text-left text-xs font-normal leading-snug text-fg shadow-pop",
            pos && !pos.below && "-translate-y-full",
          )}
        >
          {text}
        </span>,
        document.body,
      )}
    </span>
  );
}
