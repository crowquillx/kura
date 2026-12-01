import { useSyncExternalStore } from "react";
import { readPref, writePref } from "./prefs";

export type ThemeChoice = "system" | "dark" | "light";

/** Also read by public/theme-boot.js, before the application loads. */
export const THEME_KEY = "kura.theme";

const listeners = new Set<() => void>();

export function getTheme(): ThemeChoice {
  const v = readPref(THEME_KEY);
  return v === "dark" || v === "light" ? v : "system";
}

/** Sets `data-theme` on the root element; "system" removes it. */
export function applyTheme(choice: ThemeChoice): void {
  const root = document.documentElement;
  if (choice === "system") root.removeAttribute("data-theme");
  else root.setAttribute("data-theme", choice);
}

export function setTheme(choice: ThemeChoice): void {
  writePref(THEME_KEY, choice === "system" ? null : choice);
  applyTheme(choice);
  for (const fn of listeners) fn();
}

function currentChoice(): ThemeChoice {
  const v = document.documentElement.getAttribute("data-theme");
  return v === "dark" || v === "light" ? v : "system";
}

export function useTheme(): [ThemeChoice, (c: ThemeChoice) => void] {
  const choice = useSyncExternalStore(
    (fn) => {
      listeners.add(fn);
      return () => listeners.delete(fn);
    },
    currentChoice,
    () => "system" as const,
  );
  return [choice, setTheme];
}
