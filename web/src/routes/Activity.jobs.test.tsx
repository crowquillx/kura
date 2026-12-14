import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Job } from "../api/types";
import { renderWithQuery, stubApi } from "../test/server";
import { JobRow } from "./Activity";

const JOB = {
  id: 7,
  kind: "scan_root",
  dedupe_key: "scan_root:1",
  payload: {},
  state: "running",
  attempts: 1,
  max_attempts: 3,
  run_after: "2026-12-03T08:00:00Z",
  lease_until: null,
  last_error: "",
  result: null,
  created_at: "2026-12-03T08:00:00Z",
  updated_at: "2026-12-03T08:00:01Z",
  finished_at: null,
} as unknown as Job;

describe("JobRow", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("asks before it cancels a job, as the other destructive actions do", async () => {
    const calls = stubApi((c) => (c.method === "POST" && c.path === "/jobs/7/cancel" ? { status: 200, body: { ...JOB, state: "cancelled" } } : undefined));
    const user = userEvent.setup();
    renderWithQuery(
      <table>
        <tbody>
          <JobRow job={JOB} />
        </tbody>
      </table>,
    );
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    let dialog = await screen.findByRole("dialog", { name: "Cancel scan root (job 7)?" });
    expect(dialog).toHaveTextContent("What it already wrote stays");
    await user.click(within(dialog).getByRole("button", { name: "Keep running" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(calls.filter((c) => c.method === "POST")).toHaveLength(0);

    await user.click(screen.getByRole("button", { name: "Cancel" }));
    dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Cancel job" }));
    await waitFor(() => expect(calls.filter((c) => c.method === "POST").map((c) => c.path)).toEqual(["/jobs/7/cancel"]));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });
});
