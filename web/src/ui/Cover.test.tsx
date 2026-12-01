import { fireEvent, render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { Cover } from "./Cover";

describe("Cover", () => {
  it("shows the poster when there is one", () => {
    const { container } = render(<Cover aid={239} id={12} title="Naruto" src="/api/v1/anime/12/poster" />);
    expect(container.querySelector("img")).toHaveAttribute("src", "/api/v1/anime/12/poster");
    expect(container.querySelector("[data-cover-hue]")).toBeNull();
  });

  it("shows the generated cover when there is no poster", () => {
    const { container } = render(<Cover aid={239} id={12} title="Naruto" src={null} />);
    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector("[data-cover-hue]")).toHaveTextContent("NA");
  });

  it("falls back to the generated cover when the poster does not load", () => {
    const { container } = render(<Cover aid={239} id={12} title="Naruto" src="/api/v1/anime/12/poster" />);
    const img = container.querySelector("img");
    expect(img).not.toBeNull();
    if (img) fireEvent.error(img);
    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector("[data-cover-hue]")).toHaveTextContent("NA");
  });
});
