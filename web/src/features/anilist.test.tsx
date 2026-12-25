import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { profilesQuery } from "../api/queries";
import type { AniListSettings, AniListSuggestion, AniListSyncReport, QualityProfile } from "../api/types";
import { type Call, refusal, renderWithQuery, stubApi } from "../test/server";
import { toast } from "../ui/Toast";
import { AniListConnection, AniListInbound, AniListOutboundControl, AniListScreen, AniListSuggestionList, AniListSync, AniListUnmapped, effective, OutcomeBanner, quickMode, SyncReportView } from "./anilist";

const REASON = "Kura has no watch data yet, so there is no progress it could send to AniList.";
const REDIRECT = "https://kura.example/api/v1/anilist/oauth/callback";
const OUTBOUND = { enabled: false, available: false, sent: 0, reason: REASON };
const STATUSES = ["CURRENT", "PLANNING", "COMPLETED", "DROPPED", "PAUSED", "REPEATING"];

const settings = (extra: Partial<AniListSettings> = {}): AniListSettings => ({
  available: true,
  client_id: "",
  client_secret_set: false,
  connected: false,
  user: "",
  user_id: 0,
  connected_at: "",
  token_expires_at: "",
  token_refused: false,
  inbound_enabled: false,
  outbound: OUTBOUND,
  rules: {},
  lists: STATUSES.map((key) => ({ key, name: key, custom: false, entries: 0, rule: { action: "ignore" as const } })),
  statuses: STATUSES,
  last_sync: null,
  sync_interval_hours: 6,
  auto_monitor_sequels: false,
  rule_monitors: 0,
  redirect_uri: REDIRECT,
  ...extra,
});

const CONFIGURED = settings({ client_id: "12345", client_secret_set: true });
const CONNECTED = settings({
  client_id: "12345",
  client_secret_set: true,
  connected: true,
  user: "watcher",
  user_id: 77,
  connected_at: "2026-11-30T10:00:00Z",
  token_expires_at: "2027-11-30T10:00:00Z",
  inbound_enabled: true,
  lists: [
    { key: "custom:Seasonal", name: "Seasonal", custom: true, entries: 4, rule: { action: "ignore" } },
    { key: "PLANNING", name: "PLANNING", custom: false, entries: 12, rule: { action: "ignore" } },
    { key: "CURRENT", name: "CURRENT", custom: false, entries: 3, rule: { action: "monitor", profile_id: 1, mode: "all" } },
  ],
  rules: { CURRENT: { action: "monitor", profile_id: 1, mode: "all" } },
  rule_monitors: 3,
});

const profile = (id: number, name: string) => ({ id, name, schema_version: 1, document: {}, created_at: "", updated_at: "" }) as unknown as QualityProfile;
const PROFILES = [profile(1, "Default"), profile(2, "Small")];

const writes = (calls: Call[]) => calls.filter((c) => c.method !== "GET");

beforeEach(() => toast.clear());
afterEach(() => vi.unstubAllGlobals());

describe("AniList connection", () => {
  it("lists the steps with the redirect URL, and does not offer Connect before a client is saved", () => {
    stubApi(() => undefined);
    renderWithQuery(<AniListConnection settings={settings()} />);
    expect(screen.getByTestId("anilist-redirect-uri")).toHaveTextContent(REDIRECT);
    expect(screen.getByTestId("anilist-secret-state")).toHaveTextContent("No secret is set.");
    expect(screen.getByTestId("anilist-not-connected")).toHaveTextContent("Save the client ID and the client secret first.");
    expect(screen.getByTestId("anilist-connect")).toBeDisabled();
    expect(screen.queryByRole("checkbox", { name: "Remove the stored secret" })).not.toBeInTheDocument();
  });

  it("says that the server needs --base-url when it has no redirect URL", () => {
    stubApi(() => undefined);
    renderWithQuery(<AniListConnection settings={{ ...CONFIGURED, redirect_uri: null }} />);
    expect(screen.getByTestId("anilist-no-base-url")).toHaveTextContent("--base-url");
    expect(screen.queryByTestId("anilist-redirect-uri")).not.toBeInTheDocument();
    expect(screen.getByTestId("anilist-connect")).toBeDisabled();
    expect(screen.getByTestId("anilist-not-connected")).toHaveTextContent("The server must be started with --base-url first.");
  });

  it("says that a build without an AniList address cannot connect", () => {
    stubApi(() => undefined);
    renderWithQuery(<AniListConnection settings={{ ...CONFIGURED, available: false }} />);
    expect(screen.getByTestId("anilist-unavailable")).toHaveTextContent("This build was given no AniList address");
    expect(screen.getByTestId("anilist-connect")).toBeDisabled();
  });

  it("saves the client with a write-only secret, then sends the browser to the address the server answers", async () => {
    const calls = stubApi((c) => {
      if (c.method === "PUT") return { status: 200, body: CONFIGURED };
      if (c.path === "/settings/anilist/connect") return { status: 200, body: { authorize_url: "https://anilist.example/oauth/authorize?state=abc", redirect_uri: REDIRECT, expires_at: "2026-12-01T10:10:00Z" } };
      return undefined;
    });
    const user = userEvent.setup();
    const go = vi.fn();
    const { rerender } = renderWithQuery(<AniListConnection settings={settings()} go={go} />);
    await user.type(screen.getByLabelText("Client ID"), "12345");
    await user.type(screen.getByLabelText("Client secret"), "s3cret-value");
    await user.click(screen.getByRole("button", { name: "Save client" }));
    await waitFor(() => expect(writes(calls)).toHaveLength(1));
    expect(writes(calls)[0]).toEqual({ method: "PUT", path: "/settings/anilist", body: { client_id: "12345", client_secret: "s3cret-value" } });
    // The screen remounts the form on the stored client; the secret is never shown again.
    rerender(<AniListConnection key="saved" settings={CONFIGURED} go={go} />);
    expect(screen.getByLabelText("Client secret")).toHaveValue("");
    expect(screen.getByTestId("anilist-secret-state")).toHaveTextContent("A secret is set. Leave empty to keep it.");
    const connect = screen.getByTestId("anilist-connect");
    expect(connect).toBeEnabled();
    await user.click(connect);
    await waitFor(() => expect(go).toHaveBeenCalledWith("https://anilist.example/oauth/authorize?state=abc"));
  });

  it("explains a refused connect and shows field errors of the client", async () => {
    stubApi((c) => (c.method === "PUT" ? refusal(422, "validation_failed", "invalid", { client_id: "digits only" }) : refusal(409, "base_url_required", "start the server with --base-url")));
    const user = userEvent.setup();
    renderWithQuery(<AniListConnection settings={CONFIGURED} go={() => {}} />);
    await user.click(screen.getByTestId("anilist-connect"));
    expect(await screen.findByTestId("anilist-connect-refused")).toHaveTextContent("Start it with --base-url");
    await user.type(screen.getByLabelText("Client ID"), "x");
    await user.click(screen.getByRole("button", { name: "Save client" }));
    expect(await screen.findByText("digits only")).toBeInTheDocument();
  });

  it("shows the connected account, and disconnects only after saying what stays", async () => {
    const calls = stubApi((c) => (c.path === "/settings/anilist/disconnect" ? { status: 200, body: CONFIGURED } : undefined));
    const user = userEvent.setup();
    renderWithQuery(<AniListConnection settings={CONNECTED} />);
    const account = screen.getByTestId("anilist-account");
    expect(account).toHaveTextContent("watcher");
    expect(account).toHaveTextContent("Connected since");
    expect(account).toHaveTextContent("the token expires");
    expect(within(account).getByText("connected")).toBeInTheDocument();
    expect(screen.queryByTestId("anilist-token-refused")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Disconnect" }));
    const dialog = screen.getByRole("dialog", { name: "Disconnect the AniList account?" });
    expect(dialog).toHaveTextContent("The rules, the entries read so far and every monitor stay as they are.");
    expect(writes(calls)).toHaveLength(0);
    await user.click(within(dialog).getByRole("button", { name: "Disconnect account" }));
    await waitFor(() => expect(writes(calls)).toHaveLength(1));
    expect(writes(calls)[0]?.path).toBe("/settings/anilist/disconnect");
  });

  it("warns when AniList refused the token", () => {
    stubApi(() => undefined);
    renderWithQuery(<AniListConnection settings={{ ...CONNECTED, token_refused: true }} />);
    expect(screen.getByTestId("anilist-token-refused")).toHaveTextContent("AniList refused the token; connect again.");
    expect(within(screen.getByTestId("anilist-account")).getByText("token refused")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Connect again" })).toBeEnabled();
  });
});

describe("OAuth callback outcome", () => {
  it("has a message for every outcome, an error for all but connected", () => {
    for (const o of ["connected", "denied", "bad_state", "refused", "not_configured", "failed"] as const) {
      const { unmount } = render(<OutcomeBanner outcome={o} />);
      const banner = screen.getByTestId("anilist-outcome");
      expect(banner).toHaveAttribute("data-outcome", o);
      expect(banner).toHaveAttribute("role", o === "connected" ? "status" : "alert");
      expect(banner.textContent?.length).toBeGreaterThan(40);
      unmount();
    }
  });

  it("shows the outcome once, asks for the address to be cleaned, and keeps the banner until dismissed", async () => {
    stubApi((c) => {
      if (c.path === "/settings/anilist") return { status: 200, body: CONNECTED };
      if (c.path === "/quality-profiles") return { status: 200, body: { items: PROFILES, total: 2 } };
      if (c.path === "/settings") return { status: 200, body: { settings: {} } };
      if (c.path === "/anilist/entries") return { status: 200, body: { items: [], total: 0, limit: 25, offset: 0 } };
      if (c.path === "/anilist/suggestions") return { status: 200, body: { items: [], total: 0, auto_monitor_sequels: false } };
      return undefined;
    });
    const seen = vi.fn();
    const user = userEvent.setup();
    const { rerender } = renderWithQuery(<AniListScreen outcome="denied" onOutcomeSeen={seen} />);
    expect(screen.getByTestId("anilist-outcome")).toHaveTextContent("The authorization was declined at AniList");
    await waitFor(() => expect(seen).toHaveBeenCalledTimes(1));
    // The address no longer carries the outcome; the message stays on the page.
    rerender(<AniListScreen outcome={undefined} onOutcomeSeen={seen} />);
    expect(screen.getByTestId("anilist-outcome")).toBeInTheDocument();
    expect(seen).toHaveBeenCalledTimes(1);
    // The outbound switch is off and disabled, with the server's sentence.
    expect(await screen.findByTestId("anilist-outbound-reason")).toHaveTextContent(REASON);
    await user.click(screen.getByRole("button", { name: "Dismiss" }));
    expect(screen.queryByTestId("anilist-outcome")).not.toBeInTheDocument();
  });
});

describe("AniList without the quality profiles", () => {
  it("says that they could not be loaded, not that none exists", async () => {
    stubApi((c) => (c.path === "/settings/anilist" ? { status: 200, body: settings() } : c.path === "/quality-profiles" ? refusal(500, "internal", "broken") : undefined));
    renderWithQuery(<AniListScreen />);
    expect(await screen.findAllByText("The quality profiles could not be loaded")).toHaveLength(2);
    expect(screen.queryByText(/No quality profile exists yet/)).toBeNull();
  });

  it("keeps the rules on screen when only a later refresh fails", async () => {
    let broken = false;
    stubApi((c) => (c.path === "/settings/anilist" ? { status: 200, body: settings() } : c.path === "/quality-profiles" ? (broken ? refusal(500, "internal", "broken") : { status: 200, body: { items: [], total: 0 } }) : undefined));
    const { client } = renderWithQuery(<AniListScreen />);
    const inbound = await screen.findByTestId("anilist-inbound");
    broken = true;
    await client.refetchQueries({ queryKey: profilesQuery.queryKey });
    await waitFor(() => expect(client.getQueryState(profilesQuery.queryKey)?.status).toBe("error"));
    expect(inbound).toBeInTheDocument();
    expect(screen.queryByText("The quality profiles could not be loaded")).toBeNull();
  });
});

describe("AniList rules", () => {
  it("lists status lists first, then custom lists, with entry counts and the stated semantics", () => {
    stubApi(() => undefined);
    renderWithQuery(<AniListInbound settings={CONNECTED} profiles={PROFILES} />);
    const rows = screen.getAllByTestId("anilist-list");
    expect(rows.map((r) => r.dataset.list)).toEqual(["CURRENT", "PLANNING", "custom:Seasonal"]);
    expect(rows[1]).toHaveTextContent("12");
    expect(within(rows[2] as HTMLElement).getByText("custom list")).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Action for Current" })).toHaveValue("monitor");
    expect(screen.getByRole("combobox", { name: "Quality profile for Current" })).toHaveValue("1");
    expect(screen.getByRole("combobox", { name: "Monitor mode for Current" })).toHaveValue("all");
    const text = screen.getByTestId("anilist-semantics");
    expect(text).toHaveTextContent("Removing an entry on AniList never deletes anything in Kura. It only switches off a monitor that a rule created, and only if nothing was grabbed for that anime since.");
    expect(text).toHaveTextContent("An anime a reference library holds is listed as owned elsewhere and not monitored.");
    expect(text).toHaveTextContent("creates a monitor in mode “none”");
    expect(screen.getByRole("button", { name: "Save rules" })).toBeDisabled();
  });

  it("sends the whole rules object, without the ignored lists, and shows a rule the server refuses at its list", async () => {
    const calls = stubApi((c) => (c.method === "PUT" ? refusal(422, "validation_failed", "invalid", { "rules.custom:Seasonal": "the quality profile does not exist" }) : undefined));
    const user = userEvent.setup();
    renderWithQuery(<AniListInbound settings={CONNECTED} profiles={PROFILES} />);
    await user.selectOptions(screen.getByRole("combobox", { name: "Action for Planning" }), "add_unmonitored");
    // An unmonitored rule may leave the profile to the server.
    expect(screen.getByRole("combobox", { name: "Quality profile for Planning" })).toHaveValue("");
    expect(screen.queryByRole("combobox", { name: "Monitor mode for Planning" })).not.toBeInTheDocument();
    await user.selectOptions(screen.getByRole("combobox", { name: "Action for Seasonal" }), "monitor");
    await user.selectOptions(screen.getByRole("combobox", { name: "Quality profile for Seasonal" }), "2");
    await user.selectOptions(screen.getByRole("combobox", { name: "Monitor mode for Seasonal" }), "future");
    await user.selectOptions(screen.getByRole("combobox", { name: "Action for Current" }), "ignore");
    await user.click(screen.getByRole("button", { name: "Save rules" }));
    await waitFor(() => expect(writes(calls)).toHaveLength(1));
    expect(writes(calls)[0]).toEqual({
      method: "PUT",
      path: "/settings/anilist",
      body: { rules: { PLANNING: { action: "add_unmonitored" }, "custom:Seasonal": { action: "monitor", profile_id: 2, mode: "future" } } },
    });
    const row = screen.getAllByTestId("anilist-list").find((r) => r.dataset.list === "custom:Seasonal") as HTMLElement;
    expect(await within(row).findByRole("alert")).toHaveTextContent("the quality profile does not exist");
  });

  it("switches inbound sync with one request", async () => {
    const calls = stubApi((c) => (c.method === "PUT" ? { status: 200, body: { ...CONNECTED, inbound_enabled: false } } : undefined));
    const user = userEvent.setup();
    renderWithQuery(<AniListInbound settings={CONNECTED} profiles={PROFILES} />);
    await user.click(screen.getByRole("checkbox", { name: "Read the lists and apply the rules below" }));
    await waitFor(() => expect(writes(calls)).toHaveLength(1));
    expect(writes(calls)[0]?.body).toEqual({ inbound_enabled: false });
  });

  it("drops what an action does not read", () => {
    expect(effective({ A: { action: "ignore", profile_id: 1 }, B: { action: "add_unmonitored", mode: "all" }, C: { action: "monitor", profile_id: 2 } })).toEqual({ B: { action: "add_unmonitored" }, C: { action: "monitor", profile_id: 2, mode: "all" } });
  });
});

describe("AniList sync", () => {
  const change = (aid: number, title: string, extra: Partial<AniListSyncReport["create"][number]> = {}) => ({ aid, anilist_id: aid + 1000, title, list: "CURRENT", action: "monitor", ...extra });
  const REPORT: AniListSyncReport = {
    dry_run: true,
    at: "2026-12-01T10:00:00Z",
    user: "watcher",
    lists: CONNECTED.lists,
    entries: 19,
    create: [change(239, "Naruto", { profile_id: 1, mode: "all" })],
    stop: [change(4880, "Shippuuden")],
    resume: [change(2369, "Bleach")],
    kept: [change(69, "One Piece", { reason: "a release was grabbed since the rule made the monitor" })],
    skipped: [
      { aid: 1, anilist_id: 1001, title: "Cowboy Bebop", list: "PLANNING", reason: "owned_elsewhere", owned_elsewhere: { root: "shoko", root_id: 4, show_folder: "Cowboy Bebop", season_folder: "Season 01", via_aid: 1, relation: "same" } },
      { aid: 30, anilist_id: 1030, title: "Evangelion", list: "CURRENT", reason: "already_monitored" },
      { aid: 31, anilist_id: 1031, title: "FLCL", list: "CURRENT", reason: "no_quality_profile" },
    ],
    unmapped: [{ anilist_id: 99999, title: "Obscure Short", format: "ONA", list: "PLANNING" }],
    stops_withheld: false,
    outbound: OUTBOUND,
  };

  it("renders every section of a dry run as the server answered it", () => {
    render(<SyncReportView report={REPORT} />);
    expect(screen.getByTestId("anilist-report")).toHaveTextContent("the lists of watcher were read once and nothing was written. 19 entries in 3 lists.");
    const create = screen.getByTestId("anilist-report-create");
    expect(create).toHaveTextContent("Naruto");
    expect(create).toHaveTextContent("AniDB 239");
    expect(create).toHaveTextContent("Current");
    expect(create).toHaveTextContent("monitor · mode all");
    expect(screen.getByTestId("anilist-report-stop")).toHaveTextContent("Shippuuden");
    expect(screen.getByTestId("anilist-report-resume")).toHaveTextContent("Bleach");
    expect(screen.getByTestId("anilist-report-kept")).toHaveTextContent("a release was grabbed since the rule made the monitor");
    const skipped = screen.getByTestId("anilist-report-skipped");
    const groups = [...skipped.querySelectorAll("[data-reason]")] as HTMLElement[];
    expect(groups.map((g) => g.dataset.reason)).toEqual(["owned_elsewhere", "already_monitored", "no_quality_profile"]);
    expect(groups[0]).toHaveTextContent("shoko: Cowboy Bebop/Season 01");
    expect(groups[2]).toHaveTextContent("No quality profile to monitor it with");
    const unmapped = screen.getByTestId("anilist-report-unmapped");
    expect(within(unmapped).getByRole("link", { name: /Obscure Short/ })).toHaveAttribute("href", "https://anilist.co/anime/99999");
    expect(screen.queryByTestId("anilist-stops-withheld")).not.toBeInTheDocument();
  });

  it("warns when stops are withheld", () => {
    render(<SyncReportView report={{ ...REPORT, stops_withheld: true, stop: [] }} />);
    expect(screen.getByTestId("anilist-stops-withheld")).toHaveTextContent("No monitor would be switched off.");
  });

  it("runs the dry run on request, then queues the sync and shows its job", async () => {
    const calls = stubApi((c) => {
      if (c.path === "/anilist/sync") return (c.body as { dry_run?: boolean }).dry_run ? { status: 200, body: REPORT } : { status: 202, body: { job_id: 51, created: true } };
      if (c.path === "/jobs/51") return { status: 200, body: { id: 51, kind: "anilist_sync", state: "succeeded", attempts: 1, last_error: "" } };
      return undefined;
    });
    const user = userEvent.setup();
    renderWithQuery(<AniListSync settings={{ ...CONNECTED, last_sync: { at: "2026-12-01T04:00:00Z", ok: false, error: "AniList answered 500", entries: 19, unmapped: 1, created: 0, stopped: 0, resumed: 0 } }} />);
    const last = screen.getByTestId("anilist-last-sync");
    expect(last).toHaveAttribute("data-ok", "false");
    expect(last).toHaveTextContent("AniList answered 500");
    expect(last).toHaveTextContent("19 entries · 1 unmapped");
    expect(screen.queryByTestId("anilist-report")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Dry run" }));
    expect(await screen.findByTestId("anilist-report")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Sync now" }));
    expect(await screen.findByTestId("anilist-sync-job")).toHaveTextContent("Job 51");
    expect(screen.getByTestId("anilist-sync-job")).toHaveTextContent("succeeded");
    expect(writes(calls).map((c) => c.body)).toEqual([{ dry_run: true }, {}]);
  });

  it("drops the error of a dry run when a sync follows", async () => {
    stubApi((c) => (c.method === "POST" ? ((c.body as { dry_run?: boolean }).dry_run ? refusal(500, "internal", "the dry run broke") : { status: 202, body: { job_id: 51, created: true } }) : undefined));
    const user = userEvent.setup();
    renderWithQuery(<AniListSync settings={CONNECTED} />);
    await user.click(screen.getByRole("button", { name: "Dry run" }));
    expect(await screen.findByText("the dry run broke")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Sync now" }));
    await waitFor(() => expect(screen.queryByText("the dry run broke")).not.toBeInTheDocument());
  });

  it("offers nothing without a connection, and explains a refused sync", async () => {
    stubApi(() => refusal(409, "anilist_token_refused", "AniList refused the stored token; connect the account again"));
    const { unmount } = renderWithQuery(<AniListSync settings={CONFIGURED} />);
    expect(screen.getByRole("button", { name: "Dry run" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Sync now" })).toBeDisabled();
    expect(screen.getByTestId("anilist-last-sync")).toHaveTextContent("No sync has run yet.");
    unmount();
    const user = userEvent.setup();
    renderWithQuery(<AniListSync settings={CONNECTED} />);
    await user.click(screen.getByRole("button", { name: "Dry run" }));
    expect(await screen.findByTestId("anilist-sync-refused")).toHaveTextContent("AniList refused the stored token; connect the account again.");
  });
});

describe("AniList outbound", () => {
  it("is off and disabled, with the sentence the server gives", () => {
    render(<AniListOutboundControl outbound={{ ...OUTBOUND, reason: "A sentence only the server knows." }} />);
    const box = screen.getByRole("checkbox", { name: "Write watch progress and status back to AniList" });
    expect(box).toBeDisabled();
    expect(box).not.toBeChecked();
    expect(screen.getByTestId("anilist-outbound-reason")).toHaveTextContent("A sentence only the server knows.");
  });
});

describe("AniList unmapped entries", () => {
  it("lists them with a link to AniList, a page at a time", async () => {
    const entry = (id: number, title: string) => ({ anilist_id: id, list: "PLANNING", status: "PLANNING", progress: 0, title, format: "ONA", air_status: "FINISHED", episodes: 6, start_date: "2020-01-01", aids: [], mapped_by: "", synced_at: "2026-12-01T04:00:00Z" });
    const calls = stubApi((c) => (c.path === "/anilist/entries" ? { status: 200, body: { items: [entry(99999, "Obscure Short"), entry(88888, "")], total: 40, limit: 25, offset: 0 } } : undefined));
    renderWithQuery(<AniListUnmapped />);
    const rows = await screen.findAllByTestId("anilist-unmapped-row");
    expect(rows).toHaveLength(2);
    const link = within(rows[0] as HTMLElement).getByRole("link", { name: /Obscure Short/ });
    expect(link).toHaveAttribute("href", "https://anilist.co/anime/99999");
    expect(link.getAttribute("rel")).toContain("noopener");
    expect(rows[0]).toHaveTextContent("0 of 6");
    // Without a title the ID stands in.
    expect(within(rows[1] as HTMLElement).getByRole("link", { name: /AniList 88888/ })).toBeInTheDocument();
    expect(screen.getByRole("navigation", { name: "Unmapped entry pages" })).toHaveTextContent("1–25 of 40");
    expect(calls[0]?.path).toBe("/anilist/entries");
  });

  it("says so when there is none", async () => {
    stubApi(() => ({ status: 200, body: { items: [], total: 0, limit: 25, offset: 0 } }));
    renderWithQuery(<AniListUnmapped />);
    expect(await screen.findByText(/No unmapped entry/)).toBeInTheDocument();
  });
});

describe("AniList related anime", () => {
  const suggestion = (id: number, title: string, extra: Partial<AniListSuggestion> = {}): AniListSuggestion => ({
    anilist_id: id,
    title,
    format: "TV",
    air_status: "NOT_YET_RELEASED",
    start_date: "2027-01-05",
    episodes: 12,
    relation: "SEQUEL",
    direct: true,
    from_aid: 239,
    from_title: "Naruto",
    aids: [4880],
    pending: false,
    owned_elsewhere: null,
    monitorable: true,
    from_profile_id: 1,
    from_mode: "all",
    ...extra,
  });
  const ITEMS = [
    suggestion(1735, "Shippuuden"),
    suggestion(2000, "Boruto", { direct: false, aids: [], monitorable: false }),
    suggestion(3000, "Bleach TYBW", { from_aid: 2369, from_title: "Bleach", aids: [17000], monitorable: false, owned_elsewhere: { root: "shoko", root_id: 4, show_folder: "Bleach", season_folder: "", via_aid: 2369, relation: "franchise" } }),
    suggestion(4000, "", { from_aid: 2369, from_title: "Bleach", relation: "PREQUEL", pending: true, air_status: "", aids: [], monitorable: false, start_date: "", episodes: 0, format: "" }),
  ];

  function server() {
    return stubApi((c) => {
      if (c.path === "/anilist/suggestions") return { status: 200, body: { items: ITEMS, total: ITEMS.length, auto_monitor_sequels: false } };
      if (c.method === "POST" && c.path === "/monitors") return { status: 201, body: { id: 8, aid: 4880, title: "Shippuuden", mode: "all", profile_id: 1, episodes: null, baseline: null, enabled: true, last_search_at: null, last_search: null, created_at: "", updated_at: "" } };
      return undefined;
    });
  }

  it("groups by the monitored anime and says what can be done with each", async () => {
    server();
    renderWithQuery(<AniListSuggestionList profiles={PROFILES} />);
    const groups = await screen.findAllByTestId("anilist-suggestion-group");
    expect(groups.map((g) => g.getAttribute("aria-label"))).toEqual(["Related to Naruto", "Related to Bleach"]);
    const rows = screen.getAllByTestId("anilist-suggestion");
    expect(rows[0]).toHaveTextContent("sequel");
    expect(rows[0]).toHaveTextContent("not yet released");
    expect(rows[0]).toHaveTextContent("starts 2027-01-05 · 12 episodes · AniDB 4880");
    expect(within(rows[0] as HTMLElement).getByRole("button", { name: "Monitor Shippuuden with all episodes like Naruto" })).toBeInTheDocument();
    expect(within(rows[0] as HTMLElement).getByRole("button", { name: "Options for monitoring Shippuuden" })).toBeInTheDocument();
    expect(rows[1]).toHaveTextContent("sequel · via another entry");
    expect(rows[1]).toHaveTextContent("not in the mapping datasets");
    expect(within(rows[1] as HTMLElement).queryByRole("button")).not.toBeInTheDocument();
    expect(within(rows[2] as HTMLElement).getByTestId("owned-elsewhere-badge")).toBeInTheDocument();
    expect(within(rows[2] as HTMLElement).queryByRole("button")).not.toBeInTheDocument();
    expect(rows[3]).toHaveTextContent("prequel");
    expect(rows[3]).toHaveTextContent("not fetched yet");
    expect(rows[3]).not.toHaveTextContent("not in the mapping datasets");
    expect(screen.getByTestId("anilist-auto-sequels")).toHaveTextContent("Nothing here is monitored automatically.");
    expect(screen.getByTestId("anilist-auto-sequels")).toHaveTextContent("anilist.auto_monitor_sequels");
  });

  it("monitors with one click, like the monitor the suggestion came from, one request per AniDB ID", async () => {
    const calls = stubApi((c) => {
      if (c.path === "/anilist/suggestions") return { status: 200, body: { items: [suggestion(1735, "Shippuuden", { aids: [4880, 4881], from_profile_id: 2, from_mode: "future" })], total: 1, auto_monitor_sequels: false } };
      if (c.method === "POST" && c.path === "/monitors") return (c.body as { aid: number }).aid === 4881 ? refusal(409, "already_monitored", "this anime is monitored already") : { status: 201, body: { id: 8, aid: 4880 } };
      return undefined;
    });
    const user = userEvent.setup();
    renderWithQuery(<AniListSuggestionList profiles={PROFILES} />);
    const button = await screen.findByRole("button", { name: "Monitor Shippuuden with future episodes like Naruto" });
    expect(button).toHaveAttribute("title", expect.stringContaining("Monitor with future episodes like Naruto"));
    await user.click(button);
    await waitFor(() => expect(writes(calls)).toHaveLength(2));
    expect(writes(calls).map((c) => c.body)).toEqual([
      { aid: 4880, profile_id: 2, mode: "future" },
      { aid: 4881, profile_id: 2, mode: "future" },
    ]);
    // No dialog was asked for; the outcome is a notification, and "already monitored" is not an error.
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(await screen.findByText("Monitoring Shippuuden")).toBeInTheDocument();
    expect(screen.getByText("1 monitor created (future episodes) · 1 already monitored")).toBeInTheDocument();
    // The suggestions are read again.
    await waitFor(() => expect(calls.filter((c) => c.path === "/anilist/suggestions").length).toBeGreaterThan(1));
  });

  it("takes mode all when the source monitor names episodes or wants nothing, and reports a failure", async () => {
    expect(quickMode({ from_mode: "selected" })).toBe("all");
    expect(quickMode({ from_mode: "none" })).toBe("all");
    expect(quickMode({ from_mode: "missing" })).toBe("missing");
    expect(quickMode({})).toBe("all");
    const calls = stubApi((c) => {
      if (c.path === "/anilist/suggestions") return { status: 200, body: { items: [suggestion(1735, "Shippuuden", { from_profile_id: 1, from_mode: "selected" })], total: 1, auto_monitor_sequels: false } };
      if (c.method === "POST") return refusal(422, "validation_failed", "invalid", { profile_id: "no such profile" });
      return undefined;
    });
    const user = userEvent.setup();
    renderWithQuery(<AniListSuggestionList profiles={PROFILES} />);
    await user.click(await screen.findByRole("button", { name: "Monitor Shippuuden with all episodes like Naruto" }));
    await waitFor(() => expect(writes(calls)).toHaveLength(1));
    expect(writes(calls)[0]?.body).toEqual({ aid: 4880, profile_id: 1, mode: "all" });
    expect(await screen.findByText("Shippuuden was not monitored")).toBeInTheDocument();
    expect(screen.getByText(/no such profile/)).toBeInTheDocument();
  });

  it("keeps the monitor form behind Options, for another profile or mode", async () => {
    const calls = server();
    const user = userEvent.setup();
    renderWithQuery(<AniListSuggestionList profiles={PROFILES} />);
    await user.click(await screen.findByRole("button", { name: "Options for monitoring Shippuuden" }));
    const dialog = screen.getByRole("dialog", { name: "Monitor Shippuuden" });
    await user.selectOptions(within(dialog).getByLabelText("Quality profile"), "2");
    await user.click(within(within(dialog).getByTestId("monitor-form")).getByRole("button"));
    await waitFor(() => expect(writes(calls)).toHaveLength(1));
    expect(writes(calls)[0]).toEqual({ method: "POST", path: "/monitors", body: { aid: 4880, mode: "all", profile_id: 2, enabled: true } });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

});
