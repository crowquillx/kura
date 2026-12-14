import { describe, expect, it } from "vitest";
import { addDays, addMonths, isISODate, monthGrid, startOfWeek, todayISO, weekday } from "./dates";

describe("dates", () => {
  it("counts days on UTC midnights, so a daylight-saving change moves nothing", () => {
    expect(addDays("2026-03-28", 2)).toBe("2026-03-30");
    expect(addDays("2026-10-24", 2)).toBe("2026-10-26");
    expect(addDays("2026-12-31", 1)).toBe("2027-01-01");
    expect(addDays("2026-03-01", -1)).toBe("2026-02-28");
  });
  it("starts a week on Monday and a month grid on the Monday before the first", () => {
    expect(weekday("2026-11-30")).toBe(0);
    expect(weekday("2026-12-06")).toBe(6);
    expect(startOfWeek("2026-12-03")).toBe("2026-11-30");
    expect(startOfWeek("2026-11-30")).toBe("2026-11-30");
    const grid = monthGrid("2026-12-17");
    expect(grid).toHaveLength(42);
    expect(grid[0]).toBe("2026-11-30");
    expect(grid[41]).toBe("2027-01-10");
  });
  it("moves by months from the first of the month", () => {
    expect(addMonths("2026-01-31", 1)).toBe("2026-02-01");
    expect(addMonths("2026-01-15", -1)).toBe("2025-12-01");
  });
  it("takes today from the local clock and checks a date", () => {
    expect(todayISO(new Date(2026, 11, 3, 23, 30))).toBe("2026-12-03");
    expect(isISODate("2026-12-03")).toBe(true);
    expect(isISODate("2026-13-03")).toBe(false);
    expect(isISODate("2026-02-30")).toBe(false);
    expect(isISODate("yesterday")).toBe(false);
  });
});
