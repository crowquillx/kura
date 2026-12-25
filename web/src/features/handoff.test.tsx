import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Handoff } from "../api/types";
import { type Call, refusal, renderRouted, stubApi } from "../test/server";
import { HandoffDialog, textSource } from "./handoff";

const MAGNET = "magnet:?xt=urn:btih:" + "f".repeat(40) + "&dn=Kura+no+Shiro+-+01";

function answer(extra: Partial<Handoff> = {}): Handoff {
  return {
    title: "[SubsPlease] Kura no Shiro - 01 (1080p)",
    protocol: "torrent",
    info_hash: "f".repeat(40),
    size: 700 << 20,
    file_count: 0,
    files: [],
    private: false,
    coverage: [{ aid: 1, kind: "R", number: 1 }],
    coverage_from: "name",
    flags: [],
    decision: { accepted: true, rejections: null, score: 10, contributions: null, meets_cutoff: false },
    backends: ["decypharr"],
    warnings: [],
    owned_elsewhere: null,
    owned_elsewhere_policy: "warn",
    ...extra,
  };
}

const renderDialog = (onClose = () => {}) => renderRouted(<HandoffDialog aid={1} title="Kura no Shiro" onClose={onClose} />).router;

const posts = (calls: Call[]) => calls.filter((c) => c.path === "/acquisitions/handoff").map((c) => c.body as Record<string, unknown>);

describe("hand-off", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("reads what the text box holds", () => {
    expect(textSource("  ")).toBeNull();
    expect(textSource(MAGNET)).toEqual({ magnet: MAGNET });
    expect(textSource("https://nzb.invalid/x.nzb")).toEqual({ nzb_url: "https://nzb.invalid/x.nzb" });
    expect(textSource("just words")).toBe("unknown");
  });

  it("previews a magnet with a dry run, then hands it over and opens the acquisition", async () => {
    const calls = stubApi((c) => {
      if (c.path !== "/acquisitions/handoff") return undefined;
      const body = c.body as { dry_run?: boolean };
      return body.dry_run ? { status: 200, body: answer() } : { status: 201, body: answer({ acquisition_id: 7 }) };
    });
    const onClose = vi.fn();
    const router = renderDialog(onClose);
    const user = userEvent.setup();
    await user.type(await screen.findByLabelText("Magnet or NZB link"), MAGNET);
    const preview = await screen.findByTestId("handoff-preview", {}, { timeout: 2000 });
    expect(preview.textContent).toContain("Kura no Shiro - 01");
    expect(preview.textContent).toContain("decypharr");
    expect((screen.getByTestId("handoff-episodes") as HTMLInputElement).value).toBe("1");
    expect(posts(calls)).toEqual([{ aid: 1, magnet: MAGNET, dry_run: true }]);

    await user.click(screen.getByTestId("handoff-submit"));
    await waitFor(() => expect(router.state.location.pathname).toBe("/acquisitions/7"));
    expect(onClose).toHaveBeenCalled();
    // The episodes Kura read are not sent back: the server reads them again.
    expect(posts(calls).at(-1)).toEqual({ aid: 1, magnet: MAGNET });
  });

  it("asks for the episodes when the name names none, and sends what the person wrote", async () => {
    const calls = stubApi((c) => {
      if (c.path !== "/acquisitions/handoff") return undefined;
      const body = c.body as { dry_run?: boolean };
      return body.dry_run ? { status: 200, body: answer({ coverage: [], coverage_from: "", title: "renamed" }) } : { status: 201, body: answer({ acquisition_id: 8, coverage_from: "given" }) };
    });
    renderDialog();
    const user = userEvent.setup();
    await user.type(await screen.findByLabelText("Magnet or NZB link"), MAGNET);
    await screen.findByTestId("handoff-preview", {}, { timeout: 2000 });
    expect(screen.getByText(/names no episode of this anime/)).toBeTruthy();
    expect((screen.getByTestId("handoff-submit") as HTMLButtonElement).disabled).toBe(true);

    await user.type(screen.getByTestId("handoff-episodes"), "2-3, S1");
    expect((screen.getByTestId("handoff-submit") as HTMLButtonElement).disabled).toBe(false);
    await user.click(screen.getByTestId("handoff-submit"));
    await waitFor(() => expect(posts(calls).some((b) => !b.dry_run)).toBe(true));
    expect(posts(calls).at(-1)?.episodes).toEqual([
      { aid: 1, kind: "R", number: 2 },
      { aid: 1, kind: "R", number: 3 },
      { aid: 1, kind: "S", number: 1 },
    ]);
  });

  it("sends a chosen .torrent as base64 and shows the server's refusal", async () => {
    const calls = stubApi((c) => {
      if (c.path !== "/acquisitions/handoff") return undefined;
      const body = c.body as { dry_run?: boolean };
      return body.dry_run
        ? { status: 200, body: answer({ file_count: 2, files: [{ name: "a.mkv", size: 1 }, { name: "b.mkv", size: 2 }], warnings: ["The torrent is private."] }) }
        : refusal(409, "already_in_flight", "an acquisition for one of these episodes is already under way");
    });
    renderDialog();
    const file = new File([new Uint8Array([100, 52, 58])], "batch.torrent", { type: "application/x-bittorrent" });
    fireEvent.change(await screen.findByTestId("handoff-file"), { target: { files: [file] } });
    await screen.findByTestId("handoff-preview");
    expect(screen.getByTestId("handoff-warnings").textContent).toContain("private");
    expect(posts(calls)[0]).toEqual({ aid: 1, torrent_base64: "ZDQ6", file_name: "batch.torrent", dry_run: true });

    await userEvent.setup().click(screen.getByTestId("handoff-submit"));
    expect(await screen.findByText(/already under way/)).toBeTruthy();
  });

  it("refuses a file that is neither a .torrent nor an .nzb without asking the server", async () => {
    const calls = stubApi(() => undefined);
    renderDialog();
    fireEvent.change(await screen.findByTestId("handoff-file"), { target: { files: [new File(["x"], "notes.txt")] } });
    expect(await screen.findByText("Choose a .torrent or an .nzb file.")).toBeTruthy();
    expect(posts(calls)).toEqual([]);
  });

  it("does not hand over the last release while the box already holds another", async () => {
    const calls = stubApi((c) => (c.path === "/acquisitions/handoff" ? { status: 200, body: answer() } : undefined));
    renderDialog();
    const box = await screen.findByLabelText("Magnet or NZB link");
    fireEvent.change(box, { target: { value: MAGNET } });
    await screen.findByTestId("handoff-preview", {}, { timeout: 2000 });
    const button = screen.getByTestId("handoff-submit");
    expect(button).toBeEnabled();

    const other = MAGNET.replaceAll("f", "e");
    fireEvent.change(box, { target: { value: other } });
    expect(button).toBeDisabled();
    fireEvent.submit(screen.getByTestId("handoff-form"));
    await waitFor(() => expect(button).toBeEnabled(), { timeout: 2000 });
    expect(posts(calls)).toEqual([
      { aid: 1, magnet: MAGNET, dry_run: true },
      { aid: 1, magnet: other, dry_run: true },
    ]);
  });

  it("reads the release again once after a name is typed, and keeps the preview meanwhile", async () => {
    const calls = stubApi((c) => (c.path === "/acquisitions/handoff" ? { status: 200, body: answer({ title: (c.body as { title?: string }).title ?? "as stated" }) } : undefined));
    renderDialog();
    const file = new File([new Uint8Array([100, 52, 58])], "batch.torrent");
    fireEvent.change(await screen.findByTestId("handoff-file"), { target: { files: [file] } });
    const preview = await screen.findByTestId("handoff-preview");
    const name = screen.getByLabelText("Release name");
    for (const text of ["S", "Sh", "Shiro"]) fireEvent.change(name, { target: { value: text } });
    expect(screen.getByTestId("handoff-submit")).toBeDisabled();
    await waitFor(() => expect(preview).toHaveTextContent("Shiro"), { timeout: 2000 });
    // The same element: it was never taken away.
    expect(preview).toBeInTheDocument();
    expect(posts(calls).map((b) => b.title)).toEqual([undefined, "Shiro"]);
    await waitFor(() => expect(screen.getByTestId("handoff-submit")).toBeEnabled());
  });

  it("does not hand over the last release while a chosen file is being read", async () => {
    const calls = stubApi((c) => (c.path === "/acquisitions/handoff" ? { status: 200, body: answer() } : undefined));
    renderDialog();
    fireEvent.change(await screen.findByLabelText("Magnet or NZB link"), { target: { value: MAGNET } });
    await screen.findByTestId("handoff-preview", {}, { timeout: 2000 });
    const button = screen.getByTestId("handoff-submit");
    expect(button).toBeEnabled();
    fireEvent.change(screen.getByTestId("handoff-file"), { target: { files: [new File([new Uint8Array([100, 52, 58])], "batch.torrent")] } });
    expect(button).toBeDisabled();
    await waitFor(() => expect(button).toBeEnabled(), { timeout: 2000 });
    expect(posts(calls).at(-1)).toEqual({ aid: 1, torrent_base64: "ZDQ6", file_name: "batch.torrent", dry_run: true });
  });
});
