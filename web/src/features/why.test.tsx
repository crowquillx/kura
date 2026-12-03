import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Evidence, Identification } from "../api/types";
import { EvidenceTable, IdentificationHeader } from "./why";

const ident = (over: Partial<Identification> = {}): Identification =>
  ({
    id: 1,
    asset_id: 1,
    status: "auto",
    tier: "inferred",
    tier_label: "Inferred from names and mappings",
    content_verified: false,
    confidence: 0.87,
    manual: false,
    reason: "",
    summary: "release name and link agree",
    candidates: [],
    evidence: [],
    episodes: [],
    ...over,
  }) as Identification;

describe("IdentificationHeader", () => {
  it("says the tier and confidence in words, and keeps the raw values as detail", () => {
    render(<IdentificationHeader ident={ident()} />);
    expect(screen.getByTestId("identification-sentence")).toHaveTextContent("Inferred from names and mappings — 87 % sure");
    const raw = screen.getByTestId("identification-raw");
    expect(raw).toHaveTextContent("auto");
    expect(raw).toHaveTextContent("0.87");
    expect(within(raw).getByRole("button", { name: "inferred" })).toHaveAccessibleDescription(/mapping datasets/);
    expect(within(raw).getByRole("button", { name: "tier" })).toHaveAccessibleDescription(/How strongly an identification is backed/);
  });

  it("explains a review reason in a sentence", () => {
    render(<IdentificationHeader ident={ident({ status: "review", tier: "weak", confidence: 0.4, reason: "unmapped_numbering" })} />);
    expect(screen.getByTestId("identification-sentence")).toHaveTextContent("A guess — 40 % sure");
    expect(screen.getByTestId("reason-text")).toHaveTextContent("Number not in AniDB: The numbers were read");
    expect(screen.getByRole("button", { name: "Number not in AniDB" })).toHaveAccessibleDescription(/unmapped_numbering/);
  });

  it("says a person decided, instead of a percentage", () => {
    render(<IdentificationHeader ident={ident({ status: "confirmed", manual: true, confidence: 1 })} />);
    expect(screen.getByTestId("identification-sentence")).toHaveTextContent(/^Decided by a person$/);
  });
});

describe("EvidenceTable", () => {
  it("names the kind, the origin and the reading method in words", () => {
    const ev: Evidence[] = [
      {
        id: 1,
        kind: "library_numbering",
        provenance: "link:anime/Show/Season 01/Show - S01E03.mkv",
        verdict: "supports",
        weight: 1,
        detail: null,
        readings: [{ via: "provider_season_episode", refs: [{ aid: 239, kind: "R", number: 3 }], mapping_confidence: "agreed" }],
      } as Evidence,
    ];
    render(<EvidenceTable evidence={ev} />);
    const table = screen.getByTestId("evidence-table");
    expect(table).toHaveTextContent("Library link's episode number");
    expect(within(table).getByRole("button", { name: "Library link" })).toHaveAccessibleDescription("Recorded as “link”.");
    expect(table).toHaveTextContent("by season and episode through the mapping data · mapping data agreed");
  });
});
