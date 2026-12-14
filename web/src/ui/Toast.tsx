import { useSyncExternalStore } from "react";
import { describeError } from "../api/client";
import { cx } from "../lib/format";
import { IconAlert, IconCheck, IconInfo, IconX } from "./icons";

export interface ToastItem {
  id: number;
  tone: "ok" | "error" | "info";
  message: string;
  detail?: string | undefined;
  /** One thing a person can do about the message, such as undo. Using it dismisses the notification. */
  action?: ToastAction | undefined;
}

export interface ToastAction {
  label: string;
  onClick: () => void;
}

let items: ToastItem[] = [];
let nextId = 1;
const listeners = new Set<() => void>();
const timers = new Map<number, ReturnType<typeof setTimeout>>();

function emit() {
  for (const fn of listeners) fn();
}

function dismiss(id: number) {
  const t = timers.get(id);
  if (t) clearTimeout(t);
  timers.delete(id);
  items = items.filter((i) => i.id !== id);
  emit();
}

function push(tone: ToastItem["tone"], message: string, detail?: string, action?: ToastAction): number {
  const id = nextId++;
  items = [...items.slice(-3), { id, tone, message, detail, action }];
  timers.set(
    id,
    // A notification with something to press stays long enough to be pressed.
    setTimeout(() => dismiss(id), tone === "error" ? 9000 : action ? 10_000 : 4500),
  );
  emit();
  return id;
}

export const toast = {
  ok: (message: string, detail?: string, action?: ToastAction) => push("ok", message, detail, action),
  info: (message: string, detail?: string) => push("info", message, detail),
  error: (message: string, cause?: unknown) => push("error", message, cause === undefined ? undefined : describeError(cause)),
  dismiss,
  /** For tests. */
  clear: () => {
    for (const t of timers.values()) clearTimeout(t);
    timers.clear();
    items = [];
    emit();
  },
};

const ICON = { ok: IconCheck, error: IconAlert, info: IconInfo };
const COLOUR = { ok: "text-ok", error: "text-danger", info: "text-info" };

/** The live region. Mounted once, near the root. */
export function Toaster() {
  const list = useSyncExternalStore(
    (fn) => {
      listeners.add(fn);
      return () => listeners.delete(fn);
    },
    () => items,
  );
  return (
    <div
      role="region"
      aria-label="Notifications"
      className="pointer-events-none fixed inset-x-0 bottom-0 z-[60] flex flex-col items-center gap-2 p-3 sm:items-end sm:p-5"
    >
      <ol aria-live="polite" aria-relevant="additions text" className="flex w-full max-w-sm flex-col gap-2">
        {list.map((t) => {
          const Icon = ICON[t.tone];
          return (
            <li
              key={t.id}
              role={t.tone === "error" ? "alert" : "status"}
              className="pointer-events-auto flex items-start gap-2.5 rounded-lg border border-line-strong bg-raised px-3 py-2.5 text-sm shadow-pop animate-fade-in"
            >
              <Icon className={cx("mt-0.5 shrink-0", COLOUR[t.tone])} />
              <div className="min-w-0 flex-1">
                <p className="font-medium wrap-anywhere">{t.message}</p>
                {t.detail ? <p className="mt-0.5 text-xs text-muted wrap-anywhere">{t.detail}</p> : null}
              </div>
              {t.action ? (
                <button
                  type="button"
                  className="shrink-0 rounded-md border border-line-strong bg-surface px-2 py-0.5 text-xs font-medium text-accent hover:bg-hover"
                  onClick={() => {
                    const act = t.action;
                    dismiss(t.id);
                    act?.onClick();
                  }}
                >
                  {t.action.label}
                </button>
              ) : null}
              <button
                type="button"
                aria-label="Dismiss notification"
                className="shrink-0 rounded-sm p-0.5 text-faint hover:text-fg"
                onClick={() => dismiss(t.id)}
              >
                <IconX size={14} />
              </button>
            </li>
          );
        })}
      </ol>
    </div>
  );
}
