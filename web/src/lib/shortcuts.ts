import { useNavigate } from "@tanstack/react-router";
import { useEffect, useRef } from "react";

export type GoPath = "/" | "/library" | "/calendar" | "/wanted" | "/activity" | "/review" | "/settings";

/** The second key after `g`, and where it goes. The shortcut list shows them in this order. */
export const GO_KEYS: { key: string; to: GoPath; label: string }[] = [
  { key: "d", to: "/", label: "Dashboard" },
  { key: "l", to: "/library", label: "Library" },
  { key: "c", to: "/calendar", label: "Calendar" },
  { key: "w", to: "/wanted", label: "Wanted" },
  { key: "a", to: "/activity", label: "Activity" },
  { key: "r", to: "/review", label: "Review" },
  { key: "s", to: "/settings", label: "Settings" },
];

/** How long after `g` the second key still counts. */
export const SEQUENCE_MS = 1500;

/**
 * True when a key press belongs to what has focus: a text field, a select,
 * an editable element, or anything inside an open dialog.
 */
export function keyBelongsToField(target: EventTarget | null): boolean {
  if (typeof document !== "undefined" && document.querySelector("[data-kura-dialog]")) return true;
  if (!(target instanceof HTMLElement)) return false;
  if (target.isContentEditable) return true;
  const tag = target.tagName;
  if (tag === "TEXTAREA" || tag === "SELECT") return true;
  if (tag === "INPUT") {
    const type = (target as HTMLInputElement).type;
    return type !== "checkbox" && type !== "radio" && type !== "button" && type !== "submit" && type !== "reset";
  }
  return false;
}

export type ShortcutAction = { type: "go"; to: GoPath } | { type: "search" } | { type: "help" } | null;

export interface KeyLike {
  key: string;
  metaKey?: boolean;
  ctrlKey?: boolean;
  altKey?: boolean;
  repeat?: boolean;
}

/**
 * What a key press does, given when `g` was last pressed (null: not
 * pending). Pure, so that the rules are tested without a page. Returns the
 * action and the new pending time.
 */
export function shortcutOf(e: KeyLike, pendingAt: number | null, now: number): { action: ShortcutAction; pendingAt: number | null } {
  if (e.metaKey || e.ctrlKey || e.altKey) return { action: null, pendingAt: null };
  if (pendingAt !== null && now - pendingAt <= SEQUENCE_MS) {
    const go = GO_KEYS.find((g) => g.key === e.key);
    if (go) return { action: { type: "go", to: go.to }, pendingAt: null };
  }
  if (e.key === "g") return { action: null, pendingAt: now };
  if (e.key === "/") return { action: { type: "search" }, pendingAt: null };
  if (e.key === "?") return { action: { type: "help" }, pendingAt: null };
  return { action: null, pendingAt: null };
}

/**
 * The application's keyboard shortcuts: `g` and a letter goes to a page,
 * `/` focuses the search box, `?` shows the list. Nothing fires while a
 * text field or a dialog has the key.
 *
 * The listener runs in the capture phase on the window, so that the second
 * key of a `g` sequence is not also read by a page's own keys (Review uses
 * `r`). `?` is the opposite: a page with its own help (Review) answers it
 * first by preventing the default, and the list here is shown only when
 * nothing did.
 */
export function useGlobalShortcuts({ onSearch, onHelp }: { onSearch: () => void; onHelp: () => void }) {
  const navigate = useNavigate();
  const live = useRef({ onSearch, onHelp, navigate });
  useEffect(() => {
    live.current = { onSearch, onHelp, navigate };
  });
  useEffect(() => {
    let pendingAt: number | null = null;
    function onKeyDown(e: KeyboardEvent) {
      if (e.defaultPrevented || keyBelongsToField(e.target)) {
        pendingAt = null;
        return;
      }
      const next = shortcutOf(e, pendingAt, Date.now());
      pendingAt = next.pendingAt;
      const action = next.action;
      if (!action) return;
      if (action.type === "help") {
        // Decided after the page's own handlers had their turn.
        setTimeout(() => {
          if (!e.defaultPrevented) live.current.onHelp();
        }, 0);
        return;
      }
      e.preventDefault();
      e.stopPropagation();
      if (action.type === "search") live.current.onSearch();
      else void live.current.navigate({ to: action.to });
    }
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, []);
}
