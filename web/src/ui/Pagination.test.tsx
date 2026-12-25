import { render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { Pagination } from "./Pagination";

describe("Pagination", () => {
  it("replaces an offset past the end with the last page, once the total is known", () => {
    const onChange = vi.fn();
    const pager = (total: number, stale: boolean) => <Pagination total={total} limit={50} offset={150} stale={stale} onChange={onChange} />;
    const { rerender } = render(pager(60, true));
    expect(onChange).not.toHaveBeenCalled();
    rerender(pager(60, false));
    expect(onChange).toHaveBeenLastCalledWith(50, true);
    rerender(pager(0, false));
    expect(onChange).toHaveBeenLastCalledWith(0, true);
  });
});
