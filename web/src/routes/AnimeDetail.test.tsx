import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { EpisodeStill } from "./AnimeDetail";

describe("EpisodeStill", () => {
  it("shows the cached still lazily in a fixed box", () => {
    render(<EpisodeStill src="/api/v1/episodes/12/still" />);
    const box = screen.getByTestId("episode-still");
    expect(box.className).toContain("aspect-video");
    const img = box.querySelector("img");
    expect(img).toHaveAttribute("src", "/api/v1/episodes/12/still");
    expect(img).toHaveAttribute("loading", "lazy");
    expect(box).not.toHaveAttribute("data-empty");
  });

  it("keeps the box and shows nothing when the episode has no still or the image fails", () => {
    const { rerender } = render(<EpisodeStill src={null} />);
    expect(screen.getByTestId("episode-still")).toHaveAttribute("data-empty", "true");
    expect(screen.getByTestId("episode-still").querySelector("img")).toBeNull();
    rerender(<EpisodeStill src="/api/v1/episodes/13/still" />);
    fireEvent.error(screen.getByTestId("episode-still").querySelector("img") as HTMLImageElement);
    expect(screen.getByTestId("episode-still").querySelector("img")).toBeNull();
    expect(screen.getByTestId("episode-still")).toHaveAttribute("data-empty", "true");
  });
});
