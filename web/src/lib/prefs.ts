/**
 * Per-browser conveniences in localStorage. Storage can be absent or throw
 * (private windows, blocked site data), so every access is guarded and the
 * interface works without it.
 */
export function readPref(key: string): string | null {
  try {
    return window.localStorage.getItem(key);
  } catch {
    return null;
  }
}

export function writePref(key: string, value: string | null): void {
  try {
    if (value === null) window.localStorage.removeItem(key);
    else window.localStorage.setItem(key, value);
  } catch {
    // Nothing to do: the preference lasts for this page only.
  }
}

/** "1": the person chose a library-only setup, so the dashboard and the setup steps leave out what only downloads need. */
export const LIBRARY_ONLY_PREF = "kura.dashboard.library-only";
