import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Webhook, WebhookDelivery } from "../api/types";
import { type Call, refusal, renderWithQuery, stubApi } from "../test/server";
import { toast } from "../ui/Toast";
import { WebhookDeliveries, WebhookManager } from "./webhooks";

const KINDS = {
  items: [
    { kind: "episode.imported", title: "Episode imported", description: "A file of a monitored anime arrived in the library." },
    { kind: "acquisition.failed", title: "Acquisition failed", description: "An acquisition ended without a file." },
  ],
  total: 2,
  payload_version: "v1",
  formats: ["generic", "discord", "ntfy", "gotify", "pushover", "telegram", "apprise"],
  services: [
    { format: "generic", title: "Generic webhook", url: "required", url_label: "Receiver URL", secret: "generated", recipient: "unused", description: "" },
    { format: "discord", title: "Discord", url: "required", url_label: "Discord webhook URL", secret: "unused", recipient: "unused", description: "" },
    { format: "ntfy", title: "ntfy", url: "required", url_label: "Topic URL", secret: "optional", secret_label: "Access token", recipient: "unused", priority: { min: 1, max: 5, default: 3 }, description: "Published as JSON." },
    {
      format: "pushover",
      title: "Pushover",
      url: "defaulted",
      url_label: "API URL",
      default_url: "https://api.pushover.net",
      secret: "required",
      secret_label: "Application token",
      recipient: "required",
      recipient_label: "User or group key",
      priority: { min: -2, max: 1, default: 0 },
      description: "POST /1/messages.json.",
    },
    {
      format: "telegram",
      title: "Telegram",
      url: "defaulted",
      url_label: "Bot API URL",
      default_url: "https://api.telegram.org",
      secret: "required",
      secret_label: "Bot token",
      recipient: "required",
      recipient_label: "Chat ID",
      description: "sendMessage as plain text.",
    },
  ],
  window_seconds: 30,
  max_attempts: 8,
  signature_header: "X-Kura-Signature",
};

const hook = (extra: Partial<Webhook> = {}): Webhook => ({
  id: 1,
  name: "ops",
  format: "generic",
  enabled: true,
  kinds: [],
  url_host: "hooks.example",
  url_set: true,
  secret_set: true,
  recipient_set: false,
  priority: null,
  created_at: "2026-12-01T09:00:00Z",
  updated_at: "2026-12-01T09:00:00Z",
  ...extra,
});

const SECRET = "generated-secret-0123456789abcdef";
const URL_PATH = "https://hooks.example/private/path-token";

interface Options {
  items?: Webhook[];
  create?: (body: Record<string, unknown>) => ReturnType<typeof refusal> | undefined;
  test?: { ok: boolean; http_status: number; error?: string };
}

function server(opts: Options = {}) {
  const items = opts.items ?? [hook(), hook({ id: 2, name: "chat", format: "discord", secret_set: false, kinds: ["episode.imported"], url_host: "discord.example" })];
  return stubApi((c: Call) => {
    if (c.path === "/webhooks/kinds") return { status: 200, body: KINDS };
    if (c.method === "GET" && c.path === "/webhooks") return { status: 200, body: { items, total: items.length } };
    if (c.method === "POST" && c.path === "/webhooks") {
      const b = c.body as Record<string, unknown>;
      const refused = opts.create?.(b);
      if (refused) return refused;
      return { status: 201, body: hook({ id: 9, name: String(b.name), format: b.format as Webhook["format"], ...(b.format === "generic" && !b.secret ? { secret: SECRET } : {}), secret_set: b.format === "generic" }) };
    }
    if (c.method === "POST" && /^\/webhooks\/\d+\/test$/.test(c.path)) return { status: 200, body: opts.test ?? { ok: true, http_status: 204 } };
    if (c.method === "PATCH") return { status: 200, body: hook({ ...(c.body as Partial<Webhook>) }) };
    if (c.method === "DELETE") return { status: 204 };
    return undefined;
  });
}

const writes = (calls: Call[]) => calls.filter((c) => c.method !== "GET");

beforeEach(() => toast.clear());
afterEach(() => vi.unstubAllGlobals());

describe("WebhookManager", () => {
  it("lists webhooks by name, format, state, host and kinds, and never a URL or a secret", async () => {
    server({ items: [hook(), hook({ id: 2, name: "chat", format: "discord", secret_set: false, kinds: ["episode.imported"], url_host: "discord.example", enabled: false }), hook({ id: 3, name: "lost", url_set: false, url_host: "" })] });
    renderWithQuery(<WebhookManager />);
    const ops = await screen.findByTestId("webhook-ops");
    expect(within(ops).getByText("Generic")).toBeInTheDocument();
    expect(within(ops).getByText("enabled")).toBeInTheDocument();
    expect(within(ops).getByTestId("webhook-host")).toHaveTextContent("hooks.example");
    expect(ops).toHaveTextContent("receives every kind");
    expect(within(ops).getByText("secret set")).toBeInTheDocument();
    const chat = screen.getByTestId("webhook-chat");
    expect(within(chat).getByText("Discord")).toBeInTheDocument();
    expect(within(chat).getByText("disabled")).toBeInTheDocument();
    expect(chat).toHaveTextContent("receives 1 kind");
    // A Discord webhook has no secret to speak of.
    expect(within(chat).queryByText(/secret/)).not.toBeInTheDocument();
    // After a secrets reset the URL is gone: the row asks for it again.
    expect(within(screen.getByTestId("webhook-lost")).getByTestId("webhook-url-missing")).toHaveTextContent("Edit it and enter the URL again");
    expect(within(ops).queryByTestId("webhook-url-missing")).not.toBeInTheDocument();
    // The facts of delivery are the server's numbers.
    expect(await screen.findByTestId("webhook-facts")).toHaveTextContent("within 30 seconds arrive as one message with a count");
    expect(screen.getByTestId("webhook-facts")).toHaveTextContent("up to 8 times");
    expect(document.body.textContent).not.toMatch(/https?:\/\//);
    expect(document.querySelectorAll("input[type='password'], input[type='url']")).toHaveLength(0);
  });

  it("creates a generic webhook and shows the generated secret once", async () => {
    const calls = server();
    const user = userEvent.setup();
    renderWithQuery(<WebhookManager />);
    await user.click(await screen.findByRole("button", { name: "Add webhook" }));
    const form = screen.getByRole("form", { name: "Add webhook" });
    expect(within(form).getByTestId("webhook-format-sentence")).toHaveTextContent("signed with HMAC-SHA256 over the raw body in X-Kura-Signature: sha256=<hex>");
    expect(within(form).getByTestId("webhook-format-sentence")).toHaveTextContent("Idempotency-Key");
    await user.type(within(form).getByLabelText("Name"), "ci");
    const url = within(form).getByLabelText("URL");
    expect(url).toHaveValue("");
    await user.type(url, URL_PATH);
    await user.click(within(form).getByRole("button", { name: "Add webhook" }));
    const once = await screen.findByTestId("webhook-secret-once");
    expect(within(once).getByTestId("webhook-secret-value")).toHaveTextContent(SECRET);
    expect(within(once).getByRole("button", { name: "Copy" })).toBeInTheDocument();
    expect(screen.getByRole("dialog", { name: "Signing secret of ci" })).toHaveTextContent("will not be shown again");
    // No secret was sent: the server generated it. Every kind is the empty list.
    expect(writes(calls)).toEqual([{ method: "POST", path: "/webhooks", body: { name: "ci", format: "generic", enabled: true, kinds: [], url: URL_PATH } }]);
    await user.click(screen.getByRole("button", { name: "I have copied it" }));
    expect(screen.queryByText(SECRET)).not.toBeInTheDocument();
  });

  it("shows only the fields of a push service and sends them write-only", async () => {
    const calls = server();
    const user = userEvent.setup();
    renderWithQuery(<WebhookManager />);
    await user.click(await screen.findByRole("button", { name: "Add webhook" }));
    const form = screen.getByRole("form", { name: "Add webhook" });
    await user.selectOptions(within(form).getByLabelText("Format"), "telegram");
    expect(within(form).queryByTestId("webhook-secret-fields")).not.toBeInTheDocument();
    expect(within(form).queryByLabelText("Priority")).not.toBeInTheDocument();
    expect(within(form).getByTestId("webhook-url-state")).toHaveTextContent("Leave empty for https://api.telegram.org");
    expect(within(form).getByTestId("webhook-format-sentence")).toHaveTextContent("never a URL or a secret. sendMessage as plain text.");
    await user.type(within(form).getByLabelText("Name"), "phone");
    await user.type(within(form).getByLabelText("Bot token"), "000000000:fake-telegram-token-for-kura-tests");
    await user.type(within(form).getByLabelText("Chat ID"), "-100123");
    await user.click(within(form).getByRole("button", { name: "Add webhook" }));
    await waitFor(() => expect(writes(calls)).toHaveLength(1));
    expect(writes(calls)[0]?.body).toEqual({ name: "phone", format: "telegram", enabled: true, kinds: [], secret: "000000000:fake-telegram-token-for-kura-tests", recipient: "-100123" });
    expect(screen.queryByTestId("webhook-secret-once")).not.toBeInTheDocument();
  });

  it("offers the priority range of a service and leaves it at the default when untouched", async () => {
    const calls = server();
    const user = userEvent.setup();
    renderWithQuery(<WebhookManager />);
    await user.click(await screen.findByRole("button", { name: "Add webhook" }));
    const form = screen.getByRole("form", { name: "Add webhook" });
    await user.selectOptions(within(form).getByLabelText("Format"), "pushover");
    const prio = within(form).getByLabelText("Priority");
    expect(within(prio).getAllByRole("option").map((o) => o.textContent)).toEqual(["Default (0)", "-2", "-1", "0", "1"]);
    await user.selectOptions(prio, "-1");
    await user.type(within(form).getByLabelText("Name"), "push");
    await user.type(within(form).getByLabelText("Application token"), "fakepushoverapptoken0000000000");
    await user.type(within(form).getByLabelText("User or group key"), "fakepushoveruserkey00000000000");
    await user.click(within(form).getByRole("button", { name: "Add webhook" }));
    await waitFor(() => expect(writes(calls)).toHaveLength(1));
    expect(writes(calls)[0]?.body).toEqual({
      name: "push",
      format: "pushover",
      enabled: true,
      kinds: [],
      secret: "fakepushoverapptoken0000000000",
      recipient: "fakepushoveruserkey00000000000",
      priority: -1,
    });
  });

  it("sets a stored priority back to the default", async () => {
    const calls = server({ items: [hook({ format: "pushover", recipient_set: true, priority: 1 })] });
    const user = userEvent.setup();
    renderWithQuery(<WebhookManager />);
    await user.click(await screen.findByRole("button", { name: "Edit ops" }));
    const form = screen.getByRole("form", { name: "Edit webhook ops" });
    await user.selectOptions(await within(form).findByLabelText("Priority"), "Default (0)");
    await user.click(within(form).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(writes(calls)).toHaveLength(1));
    expect(writes(calls)[0]?.body).toMatchObject({ priority: null });
  });

  it("hides the secret for Discord and sends the chosen kinds", async () => {
    const calls = server();
    const user = userEvent.setup();
    renderWithQuery(<WebhookManager />);
    await user.click(await screen.findByRole("button", { name: "Add webhook" }));
    const form = screen.getByRole("form", { name: "Add webhook" });
    expect(within(form).getByTestId("webhook-secret-fields")).toBeInTheDocument();
    await user.selectOptions(within(form).getByLabelText("Format"), "discord");
    expect(within(form).queryByTestId("webhook-secret-fields")).not.toBeInTheDocument();
    expect(within(form).getByTestId("webhook-format-sentence")).toHaveTextContent("The URL itself is the authentication, so there is no secret.");
    await user.type(within(form).getByLabelText("Name"), "chat2");
    await user.type(within(form).getByLabelText("URL"), URL_PATH);
    await user.click(within(form).getByRole("checkbox", { name: "Every kind" }));
    const failed = await within(form).findByRole("checkbox", { name: "Acquisition failed" });
    expect(within(form).getByTestId("webhook-kinds")).toHaveTextContent("An acquisition ended without a file.");
    await user.click(failed);
    await user.click(within(form).getByRole("button", { name: "Add webhook" }));
    await waitFor(() => expect(writes(calls)).toHaveLength(1));
    expect(writes(calls)[0]?.body).toEqual({ name: "chat2", format: "discord", enabled: true, kinds: ["acquisition.failed"], url: URL_PATH });
    // Nothing was generated, so nothing is revealed.
    await waitFor(() => expect(screen.queryByRole("form")).not.toBeInTheDocument());
    expect(screen.queryByTestId("webhook-secret-once")).not.toBeInTheDocument();
  });

  it("does not save an empty choice of kinds, which would mean every kind", async () => {
    const calls = server({ items: [hook({ kinds: ["episode.imported"] })] });
    const user = userEvent.setup();
    renderWithQuery(<WebhookManager />);
    await user.click(await screen.findByRole("button", { name: "Edit ops" }));
    const form = screen.getByRole("form", { name: "Edit webhook ops" });
    await user.click(await within(form).findByRole("checkbox", { name: "Episode imported" }));
    await user.click(within(form).getByRole("button", { name: "Save" }));
    expect(within(form).getByRole("alert")).toHaveTextContent("Choose at least one kind, or tick Every kind.");
    expect(writes(calls)).toHaveLength(0);
    await user.click(within(form).getByRole("checkbox", { name: "Acquisition failed" }));
    expect(within(form).queryByRole("alert")).not.toBeInTheDocument();
    await user.click(within(form).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(writes(calls)).toHaveLength(1));
    expect(writes(calls)[0]?.body).toMatchObject({ kinds: ["acquisition.failed"] });
  });

  it("shows the server's field errors at the fields and keeps the form open", async () => {
    server({ create: () => refusal(422, "validation_failed", "the webhook is not valid", { url: "http or https, no credentials, no fragment", name: "another webhook has this name" }) });
    const user = userEvent.setup();
    renderWithQuery(<WebhookManager />);
    await user.click(await screen.findByRole("button", { name: "Add webhook" }));
    const form = screen.getByRole("form", { name: "Add webhook" });
    await user.type(within(form).getByLabelText("Name"), "ops");
    await user.type(within(form).getByLabelText("URL"), "ftp://nope");
    await user.click(within(form).getByRole("button", { name: "Add webhook" }));
    expect(await within(form).findByText("http or https, no credentials, no fragment")).toBeInTheDocument();
    expect(within(form).getByText("another webhook has this name")).toBeInTheDocument();
    expect(within(form).getByLabelText("URL")).toHaveAttribute("aria-invalid", "true");
  });

  it("edits without prefilled URL or secret: empty keeps both, and a rotation is asked for explicitly", async () => {
    const calls = server();
    const user = userEvent.setup();
    renderWithQuery(<WebhookManager />);
    await user.click(await screen.findByRole("button", { name: "Edit ops" }));
    const form = screen.getByRole("form", { name: "Edit webhook ops" });
    expect(within(form).getByLabelText("URL")).toHaveValue("");
    expect(within(form).getByTestId("webhook-url-state")).toHaveTextContent("A URL on hooks.example is set. Leave empty to keep it.");
    expect(within(form).getByRole("radio", { name: "Keep the stored secret" })).toBeChecked();
    await user.click(within(form).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(writes(calls)).toHaveLength(1));
    expect(writes(calls)[0]).toEqual({ method: "PATCH", path: "/webhooks/1", body: { name: "ops", format: "generic", enabled: true, kinds: [] } });
  });

  it("does not offer to keep a secret or a priority that a changed format forgets", async () => {
    const calls = server({ items: [hook({ format: "ntfy", priority: 5 })] });
    const user = userEvent.setup();
    renderWithQuery(<WebhookManager />);
    await user.click(await screen.findByRole("button", { name: "Edit ops" }));
    const form = screen.getByRole("form", { name: "Edit webhook ops" });
    const format = within(form).getByLabelText("Format");
    await user.selectOptions(format, "pushover");
    expect(within(form).getByLabelText("Priority")).toHaveValue("");
    expect(within(form).getByTestId("webhook-url-state")).toHaveTextContent("Leave empty for https://api.pushover.net");
    await user.selectOptions(format, "ntfy");
    expect(within(form).getByTestId("webhook-url-state")).toHaveTextContent("A URL on hooks.example is set. Leave empty to keep it.");
    expect(within(form).getByLabelText("Priority")).toHaveValue("5");
    await user.selectOptions(format, "generic");
    expect(within(form).queryByRole("radio", { name: "Keep the stored secret" })).not.toBeInTheDocument();
    expect(within(form).getByRole("radio", { name: "Let Kura generate one (shown once after saving)" })).toBeChecked();
    await user.click(within(form).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(writes(calls)).toHaveLength(1));
    expect(writes(calls)[0]?.body).toEqual({ name: "ops", format: "generic", enabled: true, kinds: [], generate_secret: true });
  });

  it("does not save an own secret that is empty", async () => {
    const calls = server();
    const user = userEvent.setup();
    renderWithQuery(<WebhookManager />);
    await user.click(await screen.findByRole("button", { name: "Edit ops" }));
    const form = screen.getByRole("form", { name: "Edit webhook ops" });
    await user.click(within(form).getByRole("radio", { name: "Enter my own" }));
    await user.click(within(form).getByRole("button", { name: "Save" }));
    expect(within(form).getByLabelText("Secret")).toBeInvalid();
    expect(writes(calls)).toHaveLength(0);
    await user.type(within(form).getByLabelText("Secret"), "my-own-secret-0123456789");
    await user.click(within(form).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(writes(calls)).toHaveLength(1));
    expect(writes(calls)[0]?.body).toMatchObject({ secret: "my-own-secret-0123456789" });
  });

  it("shows a test that passed and one the receiver refused", async () => {
    server({ test: { ok: true, http_status: 204 } });
    const user = userEvent.setup();
    const { unmount } = renderWithQuery(<WebhookManager />);
    await user.click(await screen.findByRole("button", { name: "Test ops" }));
    let result = await screen.findByTestId("webhook-test");
    expect(result).toHaveAttribute("data-ok", "true");
    expect(result).toHaveTextContent("The receiver accepted the test message");
    expect(result).toHaveTextContent("HTTP 204");
    unmount();

    server({ test: { ok: false, http_status: 403, error: "the receiver answered 403" } });
    renderWithQuery(<WebhookManager />);
    await user.click(await screen.findByRole("button", { name: "Test ops" }));
    result = await screen.findByTestId("webhook-test");
    expect(result).toHaveAttribute("data-ok", "false");
    expect(result).toHaveTextContent("The test message was not accepted");
    expect(result).toHaveTextContent("HTTP 403");
    expect(result).toHaveTextContent("the receiver answered 403");
  });

  it("switches a webhook off from the list and deletes one after a confirmation", async () => {
    const calls = server();
    const user = userEvent.setup();
    renderWithQuery(<WebhookManager />);
    await user.click(await screen.findByRole("checkbox", { name: "ops enabled" }));
    await waitFor(() => expect(writes(calls)).toHaveLength(1));
    expect(writes(calls)[0]).toEqual({ method: "PATCH", path: "/webhooks/1", body: { enabled: false } });
    await user.click(screen.getByRole("button", { name: "Delete chat" }));
    expect(writes(calls)).toHaveLength(1);
    await user.click(within(screen.getByRole("dialog", { name: "Delete chat?" })).getByRole("button", { name: "Delete webhook" }));
    await waitFor(() => expect(writes(calls)).toHaveLength(2));
    expect(writes(calls)[1]).toEqual({ method: "DELETE", path: "/webhooks/2", body: undefined });
  });
});

describe("WebhookDeliveries", () => {
  const delivery = (id: number, status: WebhookDelivery["status"], extra: Partial<WebhookDelivery> = {}): WebhookDelivery => ({
    id,
    webhook_id: 1,
    event_id: 100 + id,
    last_event_id: 100 + id,
    kind: "episode.imported",
    count: 1,
    status,
    attempts: 1,
    http_status: 204,
    last_error: "",
    event_at: "2026-12-01T09:00:00Z",
    next_attempt_at: null,
    delivered_at: status === "delivered" ? "2026-12-01T09:00:31Z" : null,
    updated_at: "2026-12-01T09:00:31Z",
    data: { aid: 239, episodes: [5] },
    ...extra,
  });
  const ALL = [delivery(3, "failed", { attempts: 8, http_status: 500, last_error: "the receiver answered 500", count: 4 }), delivery(2, "delivered"), delivery(1, "delivered")];

  it("lists the messages with their state, and filters by status on the server", async () => {
    const calls = stubApi((c) => {
      if (!c.path.endsWith("/deliveries")) return undefined;
      const items = c.query.get("status") === "failed" ? [ALL[0]] : ALL;
      return { status: 200, body: { items, total: items.length, limit: 25, offset: 0 } };
    });
    const user = userEvent.setup();
    renderWithQuery(<WebhookDeliveries webhook={{ id: 1, name: "ops" }} />);
    const rows = await screen.findAllByTestId("webhook-delivery");
    expect(rows).toHaveLength(3);
    expect(rows[0]).toHaveAttribute("data-status", "failed");
    expect(rows[0]).toHaveTextContent("the receiver answered 500");
    expect(rows[0]).toHaveTextContent("500");
    expect(rows[1]).toHaveTextContent("delivered");
    // The data object as sent, behind a disclosure.
    expect(within(rows[0] as HTMLElement).getByTestId("webhook-delivery-data")).toHaveTextContent('"aid": 239');
    expect(screen.getByText("3 messages")).toBeInTheDocument();
    expect(calls[0]?.path).toBe("/webhooks/1/deliveries");

    await user.selectOptions(screen.getByRole("combobox", { name: "Delivery status" }), "failed");
    await waitFor(() => expect(screen.getAllByTestId("webhook-delivery")).toHaveLength(1));
    expect(calls.at(-1)?.query.get("status")).toBe("failed");
    expect(screen.getByRole("button", { name: "Refresh" })).toBeInTheDocument();
  });

  it("says so when nothing was sent yet", async () => {
    stubApi(() => ({ status: 200, body: { items: [], total: 0, limit: 25, offset: 0 } }));
    renderWithQuery(<WebhookDeliveries webhook={{ id: 1, name: "ops" }} />);
    expect(await screen.findByText("No messages")).toBeInTheDocument();
  });
});
