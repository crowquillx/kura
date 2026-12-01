import { describe, expect, it } from "vitest";
import { invalidationKeys } from "./events";
import { qk } from "./queries";

describe("invalidationKeys", () => {
  it("refreshes the library families when an identification is decided", () => {
    const keys = invalidationKeys("identification.decided");
    for (const k of [qk.dashboard, qk.identifications, qk.anime, qk.assets]) expect(keys).toContainEqual(k);
    expect(keys).not.toContainEqual(qk.settings);
  });
  it("maps by family and always includes the dashboard", () => {
    expect(invalidationKeys("storage_root.created")).toContainEqual(qk.storage);
    expect(invalidationKeys("source_finding.detected")).toContainEqual(qk.findings);
    expect(invalidationKeys("match_rule.deleted")).toContainEqual(qk.rules);
    expect(invalidationKeys("something.new")).toEqual([qk.events, qk.dashboard]);
  });
});
