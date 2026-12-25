import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { AniDBLimiter, AniDBSettings, AniDBStatus } from "../api/types";
import { refusal, renderWithQuery, stubApi } from "../test/server";
import { activeBackoffs, AniDBForm, AniDBStatusPanel, AniDBTestResultView } from "./anidb";

const limiter = (channel: AniDBLimiter["channel"], daily_budget: number, extra: Partial<AniDBLimiter> = {}): AniDBLimiter => ({
  channel,
  min_interval_seconds: 4,
  daily_budget,
  used_today: 0,
  day: "2026-12-01",
  last_request_at: null,
  next_allowed_at: null,
  backoff_until: null,
  banned: false,
  ...extra,
});

/** As the server answers before anything is configured. */
const DISABLED: AniDBStatus = {
  enabled: false,
  http_configured: false,
  udp_configured: false,
  images_enabled: false,
  state: "disabled",
  banned: false,
  http: limiter("http", 100),
  udp: limiter("udp", 500),
  images: limiter("images", 50),
  udp_session: false,
  cache: { entries: 0, bytes: 0 },
  metadata: { anime: 0, due: 1 },
  file_lookups: { due: 0 },
  queue_length: 1,
  requests: [],
  cache_hits: [],
  backoffs: [],
};

const OK: AniDBStatus = {
  ...DISABLED,
  enabled: true,
  http_configured: true,
  udp_configured: true,
  state: "ok",
  http: limiter("http", 100, { used_today: 37, last_request_at: "2026-12-01T09:59:00Z" }),
  udp: limiter("udp", 500, { used_today: 12 }),
  udp_session: true,
  cache: { entries: 40, bytes: 2 << 20 },
  metadata: { anime: 6, due: 0 },
  file_lookups: { due: 3, pending: 3, found: 14, not_found: 2 },
  queue_length: 3,
};

const FAR = "2999-06-15T12:00:00Z";
const PAST = "2001-01-01T00:00:00Z";

describe("AniDBStatusPanel", () => {
  it("says that nothing is sent while AniDB is disabled, without a warning", () => {
    render(<AniDBStatusPanel status={DISABLED} />);
    const panel = screen.getByTestId("anidb-status");
    expect(panel).toHaveAttribute("data-state", "disabled");
    expect(panel).toHaveTextContent("AniDB is switched off. Nothing leaves Kura for AniDB.");
    expect(screen.queryByTestId("anidb-warning")).not.toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    for (const c of ["http", "udp", "images"]) expect(within(screen.getByTestId(`anidb-channel-${c}`)).getByText("not in use")).toBeInTheDocument();
    expect(screen.getByTestId("anidb-queue")).toHaveTextContent("1");
  });

  it("says that a client is missing when it is on and not configured", () => {
    render(<AniDBStatusPanel status={{ ...DISABLED, enabled: true, state: "not_configured" }} />);
    expect(screen.getByTestId("anidb-status")).toHaveTextContent("no registered client is entered");
    expect(screen.getByText("not configured")).toBeInTheDocument();
    expect(screen.queryByTestId("anidb-warning")).not.toBeInTheDocument();
  });

  it("shows the budget used per channel, the queue and the session when all is well", () => {
    render(<AniDBStatusPanel status={OK} />);
    expect(screen.getByTestId("anidb-used-http")).toHaveTextContent("37");
    expect(screen.getByTestId("anidb-channel-http")).toHaveTextContent("of 100 requests today");
    expect(screen.getByTestId("anidb-channel-udp")).toHaveTextContent("of 500 packets today");
    const bar = screen.getByRole("progressbar", { name: "HTTP API: budget used today" });
    expect(bar).toHaveAttribute("aria-valuenow", "37");
    expect(bar).toHaveAttribute("aria-valuemax", "100");
    expect(within(screen.getByTestId("anidb-channel-http")).getByText("ready")).toBeInTheDocument();
    // Images are off although AniDB is on.
    expect(within(screen.getByTestId("anidb-channel-images")).getByText("not in use")).toBeInTheDocument();
    expect(screen.getByTestId("anidb-queue")).toHaveTextContent("3");
    expect(screen.getByText("logged in")).toBeInTheDocument();
    expect(screen.getByText(/14 found/)).toBeInTheDocument();
    expect(screen.queryByTestId("anidb-warning")).not.toBeInTheDocument();
  });

  it("warns when a daily budget is used up", () => {
    render(<AniDBStatusPanel status={{ ...OK, http: limiter("http", 100, { used_today: 100 }) }} />);
    expect(screen.getByTestId("anidb-channel-http")).toHaveTextContent("The daily budget is used up.");
    expect(screen.getByTestId("anidb-used-http").className).toContain("text-warn");
  });

  it("puts a back-off above everything else, with the channel, the reason and when it ends", () => {
    const status: AniDBStatus = { ...OK, state: "backoff", udp: limiter("udp", 500, { backoff_until: FAR, backoff_kind: "timeout", backoff_reason: "no answer to FILE" }) };
    render(<AniDBStatusPanel status={status} />);
    const warning = screen.getByRole("alert");
    expect(warning).toHaveAttribute("data-testid", "anidb-warning");
    expect(warning).toHaveTextContent("Kura is backing off from AniDB");
    expect(warning).toHaveTextContent("UDP API: AniDB did not answer in time");
    expect(warning).toHaveTextContent("AniDB said: no answer to FILE");
    expect(warning).toHaveTextContent("2999");
    expect(warning.className).toContain("bg-warn-soft");
    // It comes first in the panel.
    expect(screen.getByTestId("anidb-status").firstElementChild).toBe(warning);
    expect(within(screen.getByTestId("anidb-channel-udp")).getByText("backing off")).toBeInTheDocument();
    expect(within(screen.getByTestId("anidb-channel-http")).getByText("ready")).toBeInTheDocument();
  });

  it("shows a ban in the danger tone and says that nothing lifts it early", () => {
    const status: AniDBStatus = { ...OK, state: "backoff", banned: true, http: limiter("http", 100, { banned: true, backoff_until: FAR, backoff_kind: "banned", backoff_reason: "555 BANNED" }) };
    render(<AniDBStatusPanel status={status} />);
    const warning = screen.getByRole("alert");
    expect(warning).toHaveTextContent("AniDB has banned this client");
    expect(warning).toHaveTextContent("HTTP API: AniDB answered with a ban");
    expect(warning).toHaveTextContent("555 BANNED");
    expect(warning).toHaveTextContent("no control to lift the wait early");
    expect(warning.className).toContain("bg-danger-soft");
    expect(screen.getByTestId("anidb-status")).toHaveAttribute("data-banned", "true");
    expect(screen.getByTestId("anidb-channel-http")).toHaveAttribute("data-banned", "true");
    expect(within(screen.getByTestId("anidb-channel-http")).getByText("banned")).toBeInTheDocument();
  });

  it("does not warn about a back-off that has ended", () => {
    const status: AniDBStatus = { ...OK, http: limiter("http", 100, { backoff_until: PAST, backoff_kind: "server" }) };
    expect(activeBackoffs(status)).toEqual([]);
    expect(activeBackoffs({ ...status, udp: limiter("udp", 500, { backoff_until: FAR }) }).map((l) => l.channel)).toEqual(["udp"]);
    render(<AniDBStatusPanel status={status} />);
    expect(screen.queryByTestId("anidb-warning")).not.toBeInTheDocument();
  });
});

describe("AniDBTestResultView", () => {
  it("shows each step with its outcome, and a failed test as a completed test", () => {
    render(
      <AniDBTestResultView
        result={{ ok: false, udp_ping: { outcome: "ok", detail: "" }, udp_auth: { outcome: "failed", detail: "500 LOGIN FAILED" }, http: { outcome: "skipped", detail: "the HTTP channel is not configured" }, http_aid: 1, status: OK }}
      />,
    );
    const view = screen.getByTestId("anidb-test");
    expect(view).toHaveAttribute("data-ok", "false");
    expect(view).toHaveTextContent("The test did not pass");
    expect(within(view).getAllByRole("listitem").map((li) => li.dataset.outcome)).toEqual(["ok", "failed", "skipped"]);
    expect(view).toHaveTextContent("500 LOGIN FAILED");
    expect(view).toHaveTextContent("HTTP request for anime 1");
  });
});

const SETTINGS: AniDBSettings = {
  enabled: true,
  http_enabled: true,
  udp_enabled: false,
  http_client: "storedclient",
  http_client_version: 1,
  udp_client: "",
  udp_client_version: 0,
  username: "",
  password_set: true,
  http_daily_budget: 100,
  udp_daily_budget: 500,
  udp_local_port: 0,
  udp_keepalive: false,
  metadata_backfill: true,
  file_lookups: false,
  http_configured: true,
  udp_configured: false,
  limits: { http_daily_budget_max: 200, udp_daily_budget_max: 1000 },
};

const step = (outcome: "ok" | "skipped" | "failed", detail = "") => ({ outcome, detail });

describe("AniDB test with a draft", () => {
  afterEach(() => vi.unstubAllGlobals());

  const tested = (draft: boolean) => ({ status: 200, body: { ok: true, ...(draft ? { draft: true } : {}), udp_ping: step("skipped"), udp_auth: step("skipped"), http: step("ok", "anime 1 answered"), http_aid: 1, status: OK } });

  it("tests the stored settings with no body while the form is unchanged", async () => {
    const calls = stubApi((c) => (c.path === "/settings/anidb/test" ? tested(false) : undefined));
    const user = userEvent.setup();
    renderWithQuery(<AniDBForm initial={SETTINGS} />);
    const button = screen.getByTestId("anidb-test-button");
    expect(button).toHaveTextContent("Test saved settings");
    expect(button).not.toHaveAttribute("data-draft");
    await user.click(button);
    expect(await screen.findByTestId("anidb-test")).not.toHaveAttribute("data-draft");
    expect(calls).toEqual([{ method: "POST", path: "/settings/anidb/test", body: undefined }]);
  });

  it("sends the unsaved form as a draft, says so, and stores nothing", async () => {
    const calls = stubApi((c) => (c.path === "/settings/anidb/test" ? tested(true) : undefined));
    const user = userEvent.setup();
    renderWithQuery(<AniDBForm initial={SETTINGS} />);
    const name = screen.getByLabelText("HTTP client name");
    await user.clear(name);
    await user.type(name, "draftclient");
    const button = screen.getByTestId("anidb-test-button");
    expect(button).toHaveTextContent("Test these values (not saved)");
    expect(button).toHaveAttribute("data-draft", "true");
    await user.click(button);
    const result = await screen.findByTestId("anidb-test");
    expect(result).toHaveAttribute("data-draft", "true");
    expect(result).toHaveTextContent("This test ran with the values in the form, which are not saved.");
    expect(calls).toHaveLength(1);
    expect(calls[0]?.method).toBe("POST");
    expect(calls[0]?.path).toBe("/settings/anidb/test");
    // The form's values; no password field, so the stored password is used.
    expect(calls[0]?.body).toMatchObject({ enabled: true, http_client: "draftclient", http_client_version: 1, http_daily_budget: 100 });
    expect(calls[0]?.body).not.toHaveProperty("password");
    // Nothing was saved.
    expect(calls.some((c) => c.method === "PUT")).toBe(false);
  });

  it("refuses a number that is none, instead of keeping the stored one unsaid", async () => {
    const user = userEvent.setup();
    renderWithQuery(<AniDBForm initial={SETTINGS} />);
    const version = screen.getByLabelText("HTTP client version");
    await user.clear(version);
    await user.type(version, "v2");
    expect(version).toBeInvalid();
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    expect(screen.getByTestId("anidb-test-button")).toBeDisabled();
    await user.clear(version);
    expect(version).toBeValid();
    expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
  });

  it("sends a typed password with the draft, and shows the server's field errors at the fields", async () => {
    const calls = stubApi((c) => (c.path === "/settings/anidb/test" ? refusal(422, "validation_failed", "invalid", { http_client: "lower-case letters and digits only" }) : undefined));
    const user = userEvent.setup();
    renderWithQuery(<AniDBForm initial={SETTINGS} />);
    await user.type(screen.getByLabelText("AniDB password"), "new-secret");
    const name = screen.getByLabelText("HTTP client name");
    await user.clear(name);
    await user.type(name, "Bad Name");
    await user.click(screen.getByRole("button", { name: "Test these values (not saved)" }));
    expect(await screen.findByText("lower-case letters and digits only")).toBeInTheDocument();
    expect(name).toHaveAttribute("aria-invalid", "true");
    expect(screen.queryByTestId("anidb-test")).not.toBeInTheDocument();
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0]?.body).toMatchObject({ http_client: "Bad Name", password: "new-secret" });
  });
});

describe("AniDB number fields", () => {
  afterEach(() => vi.unstubAllGlobals());

  it.each(["5O", "-5"])("refuses %s instead of keeping the stored number", async (text) => {
    const calls = stubApi(() => undefined);
    const user = userEvent.setup();
    renderWithQuery(<AniDBForm initial={SETTINGS} />);
    const budget = screen.getByLabelText("HTTP requests per day");
    await user.clear(budget);
    await user.type(budget, `${text}{Enter}`);
    expect(budget).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    expect(screen.getByTestId("anidb-test-button")).toBeDisabled();
    expect(calls).toEqual([]);
  });

  it("sends a number out of range for the server to refuse, and leaves an empty one out", async () => {
    const calls = stubApi(() => refusal(422, "validation_failed", "invalid", { http_daily_budget: "a whole number from 1 to 200" }));
    const user = userEvent.setup();
    renderWithQuery(<AniDBForm initial={SETTINGS} />);
    const budget = screen.getByLabelText("HTTP requests per day");
    await user.clear(budget);
    await user.type(budget, "900");
    await user.clear(screen.getByLabelText("UDP packets per day"));
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("a whole number from 1 to 200")).toBeInTheDocument();
    expect(calls[0]?.body).toMatchObject({ http_daily_budget: 900 });
    expect(calls[0]?.body).not.toHaveProperty("udp_daily_budget");
  });
});
