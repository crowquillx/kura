import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { type Answer, renderWithQuery, stubApi } from "../test/server";
import { ApiKeys } from "./Settings";

function server() {
  const keys = [{ id: 1, name: "script", prefix: "kura_abcdef", scopes: [] as string[], created_at: "2026-11-01T00:00:00Z", last_used_at: null, revoked_at: null }];
  return stubApi(({ method, path, body }) => {
    if (method === "GET" && path === "/auth/api-keys") return { status: 200, body: { items: keys, total: keys.length, available_scopes: ["read:mapping"] } };
    if (method === "POST" && path === "/auth/api-keys") {
      const b = body as { name: string; scopes?: string[] };
      const key = { id: keys.length + 1, name: b.name, prefix: "kura_zzzzzz", scopes: b.scopes ?? [], created_at: "2026-12-01T00:00:00Z", last_used_at: null, revoked_at: null };
      keys.push(key);
      return { status: 201, body: { ...key, key: "kura_zzzzzz-the-rest" } };
    }
    return undefined;
  });
}

afterEach(() => vi.unstubAllGlobals());

describe("ApiKeys", () => {
  it("creates a key without limits unless a scope is chosen, and says what each choice allows", async () => {
    const calls = server();
    const writes = () => calls.filter((c) => c.method !== "GET");
    const user = userEvent.setup();
    renderWithQuery(<ApiKeys />);
    const table = await screen.findByTestId("api-keys-table");
    expect(within(table).getByText("Full access")).toBeInTheDocument();
    const access = screen.getByLabelText("Access");
    expect(access).toHaveValue("");
    expect(screen.getByTestId("key-access-explanation")).toHaveTextContent("everything you may");

    await user.type(screen.getByLabelText("Name"), "plain");
    await user.click(screen.getByRole("button", { name: "Create key" }));
    await waitFor(() => expect(writes()).toEqual([{ method: "POST", path: "/auth/api-keys", body: { name: "plain" } }]));
    await user.click(await screen.findByRole("button", { name: "I have copied it" }));

    await user.selectOptions(access, "read:mapping");
    expect(screen.getByTestId("key-access-explanation")).toHaveTextContent("cannot change Kura");
    await user.type(screen.getByLabelText("Name"), "silo-kura-plugin");
    await user.click(screen.getByRole("button", { name: "Create key" }));
    await waitFor(() => expect(writes()[1]).toEqual({ method: "POST", path: "/auth/api-keys", body: { name: "silo-kura-plugin", scopes: ["read:mapping"] } }));
    // The list says which key is limited.
    await waitFor(() => expect(within(screen.getByTestId("api-keys-table")).getByText("Mapping lookups only")).toBeInTheDocument());
  });
});

describe("settings layout", () => {
  it("puts every section in exactly one group, so no address is lost", async () => {
    const { SETTINGS_GROUPS } = await import("./Settings");
    const { SETTINGS_SECTIONS } = await import("../router");
    const grouped = SETTINGS_GROUPS.flatMap((g) => g.sections);
    expect([...grouped].sort()).toEqual([...SETTINGS_SECTIONS].sort());
    expect(new Set(grouped).size).toBe(grouped.length);
    expect(SETTINGS_GROUPS.find((g) => g.title === "Downloading")?.sections).toEqual(["indexers", "backends", "quality", "seadex", "arr"]);
  });

  it("groups the setting keys by area, with names before keys", async () => {
    const { groupSettings, SETTING_TITLES } = await import("../features/settingsCatalog");
    const groups = groupSettings(["acquire.min_confidence", "search.max_queries", "scan.interval_minutes", "acquire.owned_elsewhere", "future.thing"]);
    expect(groups.map((g) => [g.area.id, g.names])).toEqual([
      ["library", ["scan.interval_minutes"]],
      ["searching", ["search.max_queries"]],
      ["downloads", ["acquire.min_confidence", "acquire.owned_elsewhere"]],
      ["other", ["future.thing"]],
    ]);
    expect(SETTING_TITLES["acquire.min_confidence"]).toMatch(/^Confidence/);
  });
});

describe("General", () => {
  it("shows each setting under its area with a human name, and the key only as secondary text", async () => {
    const { General } = await import("./Settings");
    stubApi(() => ({
      status: 200,
      body: {
        settings: {
          "acquire.min_confidence": { value: 0.7, default: 0.7, type: "number", description: "Lowest confidence of a release's episode coverage." },
          "scan.interval_minutes": { value: 15, default: 15, type: "int", description: "Minutes between scans." },
          "metadata.images": { value: true, default: true, type: "bool", description: "Images." },
        },
      },
    }));
    renderWithQuery(<General />);
    const downloads = await screen.findByRole("region", { name: "Downloads" });
    const field = within(downloads).getByLabelText("Confidence needed to grab a release without a person");
    expect(field).toHaveValue(0.7);
    expect(within(downloads).getByText("acquire.min_confidence")).toHaveAttribute("data-setting-key");
    expect(screen.getByRole("region", { name: "Library and identification" })).toHaveTextContent("Library scan interval (minutes)");
    const user = userEvent.setup();
    const filter = screen.getByRole("searchbox", { name: "Filter general settings" });
    await user.type(filter, "minutes between");
    expect(downloads).not.toBeVisible();
    await user.clear(filter);
    await user.clear(field);
    await user.type(field, "0.8");
    await user.type(filter, "scan.interval");
    expect(field).toBeVisible();
    expect(field).toHaveValue(0.8);
    // Metadata keys have their own page.
    expect(screen.queryByText("metadata.images")).toBeNull();
  });

  it("keeps what is edited while a save runs, as an unsaved change", async () => {
    const { General } = await import("./Settings");
    const settings = (minutes: number) => ({
      settings: {
        "acquire.min_confidence": { value: 0.7, default: 0.7, type: "number", description: "" },
        "scan.interval_minutes": { value: minutes, default: 15, type: "int", description: "" },
      },
    });
    let answer: (a: Answer) => void = () => undefined;
    stubApi((c) => (c.method === "PATCH" ? new Promise<Answer>((r) => (answer = r)) : { status: 200, body: settings(15) }));
    renderWithQuery(<General />);
    const user = userEvent.setup();
    const scan = await screen.findByLabelText("Library scan interval (minutes)");
    await user.clear(scan);
    await user.type(scan, "30");
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    const confidence = screen.getByLabelText("Confidence needed to grab a release without a person");
    await user.clear(confidence);
    await user.type(confidence, "0.9");
    answer({ status: 200, body: settings(30) });
    expect(await screen.findByText("Settings saved")).toBeInTheDocument();
    expect(scan).toHaveValue(30);
    expect(confidence).toHaveValue(0.9);
    expect(screen.getByText("1 unsaved change")).toBeInTheDocument();
  });

  it("offers the obfuscated usenet pack policy as a choice under Searching", async () => {
    const { General } = await import("./Settings");
    stubApi(() => ({
      status: 200,
      body: {
        settings: {
          "search.obfuscated_packs": {
            value: "avoid",
            default: "avoid",
            type: "enum",
            options: ["avoid", "allow", "reject"],
            description: "What is done with a usenet release whose NZB lists two or more video files with scrambled names.",
          },
        },
      },
    }));
    renderWithQuery(<General />);
    const searching = await screen.findByRole("region", { name: "Searching" });
    const field = within(searching).getByLabelText("Usenet packs with scrambled file names");
    expect(field).toHaveValue("avoid");
    expect(within(field).getAllByRole("option").map((o) => o.textContent)).toEqual(["avoid", "allow", "reject"]);
    expect(within(searching).getByText("search.obfuscated_packs")).toHaveAttribute("data-setting-key");
  });
});
