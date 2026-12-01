import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { AniDBLimiter, AniDBStatus } from "../api/types";
import { activeBackoffs, AniDBStatusPanel, AniDBTestResultView } from "./anidb";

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
