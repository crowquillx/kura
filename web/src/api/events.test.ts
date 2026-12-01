import { describe, expect, it } from "vitest";
import { EVENT_KINDS, invalidationKeys } from "./events";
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
  it("listens for every acquisition event kind the server writes", () => {
    for (const kind of [
      "acquisition.transition",
      "acquisition.imported",
      "acquisition.candidate_skipped",
      "monitor.searched",
      "monitor.changed",
      "rss.synced",
      "blocklist.added",
      "blocklist.removed",
      "backend.destructive_call",
      "indexer.changed",
      "backend.changed",
      "quality_profile.changed",
    ])
      expect(EVENT_KINDS).toContain(kind);
    expect(new Set(EVENT_KINDS).size).toBe(EVENT_KINDS.length);
  });
  it("refreshes acquisitions and what monitors want when an acquisition moves", () => {
    const keys = invalidationKeys("acquisition.transition");
    for (const k of [qk.acquisitions, qk.monitors, qk.blocklist, qk.dashboard]) expect(keys).toContainEqual(k);
    expect(keys).not.toContainEqual(qk.anime);
    // An import adds files and episodes to the library.
    for (const k of [qk.acquisitions, qk.anime, qk.assets]) expect(invalidationKeys("acquisition.imported")).toContainEqual(k);
  });
  it("maps the other acquisition families", () => {
    expect(invalidationKeys("monitor.changed")).toContainEqual(qk.monitors);
    expect(invalidationKeys("rss.synced")).toContainEqual(qk.rss);
    expect(invalidationKeys("blocklist.removed")).toContainEqual(qk.blocklist);
    expect(invalidationKeys("indexer.changed")).toContainEqual(qk.indexers);
    expect(invalidationKeys("backend.changed")).toContainEqual(qk.backends);
    expect(invalidationKeys("backend.changed")).not.toContainEqual(qk.backendAudit);
    expect(invalidationKeys("backend.destructive_call")).toContainEqual(qk.backendAudit);
    expect(invalidationKeys("quality_profile.changed")).toContainEqual(qk.profiles);
    expect(invalidationKeys("settings.changed")).toContainEqual(qk.seadex);
  });
});
