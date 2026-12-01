import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { applyTheme, getTheme, setTheme, THEME_KEY, useTheme } from "./theme";

function Probe() {
  const [theme, set] = useTheme();
  return (
    <button type="button" onClick={() => set(theme === "dark" ? "light" : "dark")}>
      {theme}
    </button>
  );
}

afterEach(() => {
  vi.restoreAllMocks();
  window.localStorage.clear();
  document.documentElement.removeAttribute("data-theme");
});

describe("theme", () => {
  it("stores a manual choice and sets data-theme", () => {
    setTheme("light");
    expect(window.localStorage.getItem(THEME_KEY)).toBe("light");
    expect(document.documentElement.getAttribute("data-theme")).toBe("light");
    expect(getTheme()).toBe("light");
  });

  it("system removes both the attribute and the stored value", () => {
    setTheme("dark");
    setTheme("system");
    expect(window.localStorage.getItem(THEME_KEY)).toBeNull();
    expect(document.documentElement.hasAttribute("data-theme")).toBe(false);
    expect(getTheme()).toBe("system");
  });

  it("ignores a stored value it does not know", () => {
    window.localStorage.setItem(THEME_KEY, "sepia");
    expect(getTheme()).toBe("system");
  });

  it("keeps working when storage throws", () => {
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new DOMException("denied", "SecurityError");
    });
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new DOMException("denied", "SecurityError");
    });
    expect(() => setTheme("dark")).not.toThrow();
    expect(document.documentElement.getAttribute("data-theme")).toBe("dark");
    expect(getTheme()).toBe("system");
  });

  it("the hook follows changes", async () => {
    applyTheme("system");
    render(<Probe />);
    const button = screen.getByRole("button");
    expect(button).toHaveTextContent("system");
    await userEvent.click(button);
    expect(button).toHaveTextContent("dark");
    act(() => setTheme("light"));
    expect(button).toHaveTextContent("light");
    expect(window.localStorage.getItem(THEME_KEY)).toBe("light");
  });
});
