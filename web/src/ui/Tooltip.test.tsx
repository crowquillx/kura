import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { Badge } from "./primitives";
import { Term } from "./Term";
import { Tooltip } from "./Tooltip";

describe("Tooltip", () => {
  it("describes its trigger even while hidden, and shows on keyboard focus", async () => {
    render(
      <Tooltip text="What this does">
        <button type="button">Act</button>
      </Tooltip>,
    );
    const button = screen.getByRole("button", { name: "Act" });
    expect(button).toHaveAccessibleDescription("What this does");
    expect(screen.queryByRole("tooltip")).toBeNull();
    await userEvent.tab();
    expect(button).toHaveFocus();
    expect(screen.getByRole("tooltip")).toHaveTextContent("What this does");
  });

  it("hides on Escape without closing what is around it", async () => {
    let outer = 0;
    render(
      // eslint-disable-next-line jsx-a11y/no-static-element-interactions
      <div onKeyDown={() => (outer += 1)}>
        <Tooltip text="Help">
          <button type="button">Act</button>
        </Tooltip>
      </div>,
    );
    await userEvent.tab();
    expect(screen.getByRole("tooltip")).toBeVisible();
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("tooltip")).toBeNull();
    expect(outer).toBe(0);
    await userEvent.keyboard("{Escape}");
    expect(outer).toBe(1);
  });

  it("shows on mouse hover only, not on a touch's pointer events", () => {
    render(
      <Tooltip text="Help">
        <button type="button">Act</button>
      </Tooltip>,
    );
    const wrap = screen.getByRole("button", { name: "Act" }).parentElement as HTMLElement;
    fireEvent.pointerEnter(wrap, { pointerType: "touch" });
    expect(screen.queryByRole("tooltip")).toBeNull();
    fireEvent.pointerEnter(wrap, { pointerType: "mouse" });
    expect(screen.getByRole("tooltip")).toBeVisible();
  });

  it("with toggle, a tap pins it open and a tap elsewhere closes it, and the trigger's own click still runs", async () => {
    let clicks = 0;
    render(
      <>
        <Tooltip toggle text="Pinned help">
          <button type="button" onClick={() => (clicks += 1)}>
            Info
          </button>
        </Tooltip>
        <p>elsewhere</p>
      </>,
    );
    const button = screen.getByRole("button", { name: "Info" });
    fireEvent.click(button);
    expect(clicks).toBe(1);
    expect(button).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("tooltip")).toHaveTextContent("Pinned help");
    fireEvent.pointerDown(screen.getByText("elsewhere"));
    expect(screen.queryByRole("tooltip")).toBeNull();
  });
});

describe("Badge with help", () => {
  it("is a focusable button described by its help", () => {
    render(<Badge help="The library already holds this release.">Already have</Badge>);
    const b = screen.getByRole("button", { name: "Already have" });
    expect(b).toHaveAccessibleDescription("The library already holds this release.");
  });

  it("stays a plain badge without help", () => {
    render(<Badge title="hint">Plain</Badge>);
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.getByText("Plain")).toHaveAttribute("title", "hint");
  });
});

describe("Term", () => {
  it("names the term and defines it from the glossary", () => {
    render(
      <p>
        Every <Term term="presentation" /> is a folder of links.
      </p>,
    );
    const t = screen.getByRole("button", { name: "presentation" });
    expect(t).toHaveAccessibleDescription(/One way of laying out the library/);
    fireEvent.click(t);
    expect(screen.getByRole("tooltip")).toHaveTextContent(/^Presentation\./);
  });

  it("takes other words for the same term", () => {
    render(
      <>
        <Term term="anidb_numbering">AniDB numbers</Term> <Term term="seadex" />
      </>,
    );
    expect(screen.getByRole("button", { name: "SeaDex" })).toHaveAccessibleDescription(/community list/);
    expect(screen.getByRole("button", { name: "AniDB numbers" })).toHaveAccessibleDescription(/Episode numbers as AniDB counts them/);
  });
});
