import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useState } from "react";
import { api, ApiError } from "../api/client";
import { qk, webhookDeliveriesQuery, webhookKindsQuery, webhooksQuery } from "../api/queries";
import type { Webhook, WebhookDelivery, WebhookDeliveryStatus, WebhookFormat, WebhookInput, WebhookKinds, WebhookService, WebhookTest } from "../api/types";
import { dateTime, num, relative } from "../lib/format";
import { Dialog } from "../ui/Dialog";
import { IconAlert, IconCheck, IconCopy, IconPlus, IconRefresh, IconTrash, IconX } from "../ui/icons";
import { Pagination } from "../ui/Pagination";
import { Badge, Button, Checkbox, EmptyState, ErrorState, Field, Input, Loading, Select, StateBadge } from "../ui/primitives";
import { toast } from "../ui/Toast";

/** One sentence per format. The header name, the payload version and the services' descriptions come from the server when it has answered. */
export function formatSentence(format: WebhookFormat, facts?: Pick<WebhookKinds, "payload_version" | "signature_header" | "services"> | undefined): string {
  if (format === "discord") return "A compact embed for a Discord channel. The URL itself is the authentication, so there is no secret.";
  if (format !== "generic") {
    const what = facts?.services?.find((s) => s.format === format)?.description;
    return `A plain-text message with the same named fields as a webhook: titles, AniDB IDs, counts and library paths, never a URL or a secret.${what ? " " + what : ""}`;
  }
  const header = facts?.signature_header ?? "X-Kura-Signature";
  const version = facts?.payload_version ?? "v1";
  return `A JSON ${version} payload, signed with HMAC-SHA256 over the raw body in ${header}: sha256=<hex>. The event ID is sent as the idempotency key in Idempotency-Key.`;
}

const FORMAT_NAME: Record<WebhookFormat, string> = {
  generic: "Generic",
  discord: "Discord",
  ntfy: "ntfy",
  gotify: "Gotify",
  pushover: "Pushover",
  telegram: "Telegram",
  apprise: "Apprise API",
};
const FORMATS = Object.keys(FORMAT_NAME) as WebhookFormat[];

/** What a push service takes, as the server describes it; a minimal stand-in until it has answered. */
function serviceOf(format: WebhookFormat, facts: WebhookKinds | undefined): WebhookService {
  const known = facts?.services?.find((s) => s.format === format);
  if (known) return known;
  return { format, title: FORMAT_NAME[format], url: "required", url_label: "URL", secret: format === "generic" ? "generated" : "unused", recipient: "unused", description: "" };
}

function kindsSummary(w: Webhook): string {
  return w.kinds.length === 0 ? "every kind" : `${num(w.kinds.length)} ${w.kinds.length === 1 ? "kind" : "kinds"}`;
}

/** How messages are sent, in the numbers the server gives. Nothing is said while it has not answered. */
export function DeliveryFacts({ facts }: { facts: WebhookKinds | undefined }) {
  if (!facts) return null;
  return (
    <p className="max-w-[85ch] text-xs text-faint" data-testid="webhook-facts">
      Events of one kind about one anime within {facts.window_seconds} seconds arrive as one message with a count, so a message is sent about {facts.window_seconds} seconds after its first event. A delivery that fails is tried again, up to{" "}
      {facts.max_attempts} times with growing waits. A webhook receives only what happens after it was created or switched on.
    </p>
  );
}

function CopyButton({ text }: { text: string }) {
  const [copied, setCopied] = useState(false);
  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      toast.error("The browser refused to copy", new Error("Select the secret and copy it by hand."));
    }
  }
  return (
    <Button icon={copied ? <IconCheck /> : <IconCopy />} onClick={() => void copy()}>
      {copied ? "Copied" : "Copy"}
    </Button>
  );
}

/** The signing secret, shown once: the server never returns it again. */
export function SecretOnceDialog({ webhook, secret, onClose }: { webhook: string; secret: string; onClose: () => void }) {
  return (
    <Dialog
      open
      onClose={onClose}
      size="md"
      title={`Signing secret of ${webhook}`}
      description="Kura generated this secret. Copy it now: it is stored encrypted and will not be shown again."
      footer={
        <Button variant="primary" onClick={onClose}>
          I have copied it
        </Button>
      }
    >
      <div className="flex flex-col gap-3" data-testid="webhook-secret-once">
        <div className="flex flex-wrap items-center gap-2">
          <code className="min-w-0 flex-1 rounded-md border border-line bg-raised px-3 py-2 font-mono text-sm wrap-anywhere select-all" data-testid="webhook-secret-value">
            {secret}
          </code>
          <CopyButton text={secret} />
        </div>
        <p className="text-xs text-muted">The receiver uses it to check the signature of every message. If it is lost, edit the webhook and generate a new one.</p>
      </div>
    </Dialog>
  );
}

/** The outcome of a test message. A receiver that refused is a completed test, not an error. */
export function WebhookTestResult({ result }: { result: WebhookTest }) {
  return (
    <div role="status" className="rounded-md border border-line bg-raised p-3 text-sm" data-testid="webhook-test" data-ok={result.ok}>
      <p className="flex flex-wrap items-center gap-2 font-medium">
        {result.ok ? <IconCheck className="text-ok" /> : <IconX className="text-danger" />}
        {result.ok ? "The receiver accepted the test message" : "The test message was not accepted"}
        {result.http_status > 0 ? <Badge tone={result.ok ? "ok" : "danger"}>HTTP {result.http_status}</Badge> : <Badge>no HTTP answer</Badge>}
      </p>
      {result.error ? <p className="mt-1 text-muted wrap-anywhere">{result.error}</p> : null}
    </div>
  );
}

type SecretChoice = "keep" | "generate" | "own";

export interface WebhookFormProps {
  webhook?: Webhook | undefined;
  /** Called with the server's answer; it carries `secret` when one was generated. */
  onSaved?: (w: Webhook) => void;
  onCancel?: (() => void) | undefined;
}

export function WebhookForm({ webhook, onSaved, onCancel }: WebhookFormProps) {
  const client = useQueryClient();
  const facts = useQuery(webhookKindsQuery);
  const [name, setName] = useState(webhook?.name ?? "");
  const [format, setFormat] = useState<WebhookFormat>(webhook?.format ?? "generic");
  const [url, setUrl] = useState("");
  const [enabled, setEnabled] = useState(webhook?.enabled ?? true);
  const [every, setEvery] = useState((webhook?.kinds.length ?? 0) === 0);
  const [kinds, setKinds] = useState<string[]>(webhook?.kinds ?? []);
  // An empty list is stored as every kind, so it is not sent for a choice of none.
  const noKinds = !every && kinds.length === 0;
  const [refusedKinds, setRefusedKinds] = useState(false);
  const [picked, setPicked] = useState<SecretChoice>("keep");
  const [secret, setSecret] = useState("");
  const [recipient, setRecipient] = useState("");
  const [priority, setPriority] = useState<string>(webhook?.priority == null ? "" : String(webhook.priority));
  const service = serviceOf(format, facts.data);
  const push = format !== "generic" && format !== "discord";
  // A changed format forgets the stored secret and recipient on the server.
  const formatChanged = webhook !== undefined && webhook.format !== format;
  // Unless one is entered, a changed format with a public address takes that address.
  const keepsUrl = !!webhook?.url_set && !(formatChanged && service.url === "defaulted");
  // A stored secret is kept unless asked otherwise; without one, the server generates it.
  const canKeep = !!webhook?.secret_set && !formatChanged;
  const choice = picked === "keep" && !canKeep ? "generate" : picked;

  const save = useMutation({
    mutationFn: () => {
      const body: WebhookInput = { name: name.trim(), format, enabled, kinds: every ? [] : kinds };
      // The URL is write-only: an empty value keeps the stored one.
      if (url.trim() !== "") body.url = url.trim();
      if (format === "generic") {
        if (choice === "own") body.secret = secret;
        // On create the server generates a secret when none is given; a rotation has to be asked for.
        if (choice === "generate" && webhook) body.generate_secret = true;
      } else if (push) {
        // Secret and recipient are write-only: an empty value keeps the stored one.
        if (secret !== "" && service.secret !== "unused") body.secret = secret;
        if (recipient.trim() !== "" && service.recipient !== "unused") body.recipient = recipient.trim();
        // An absent priority keeps the stored one; null is the service's default.
        if (service.priority && (priority !== "" || webhook?.priority != null)) body.priority = priority === "" ? null : Number(priority);
      }
      return webhook ? api.patch<Webhook>("/webhooks/{id}", { params: { id: webhook.id }, body }) : api.post<Webhook>("/webhooks", { body });
    },
    onSuccess: (saved) => {
      toast.ok(webhook ? "Webhook saved" : "Webhook added", saved.name);
      setUrl("");
      setSecret("");
      setRecipient("");
      // The list is read again; the answer, which may carry the secret, is not put into the cache.
      void client.invalidateQueries({ queryKey: qk.webhooks });
      onSaved?.(saved);
    },
  });
  const err = save.error instanceof ApiError ? save.error : null;
  const fields = err?.fields ?? {};
  const known = ["name", "url", "secret", "recipient", "priority", "format", "kinds"];
  const locked = err?.code === "secrets_locked";
  const other = save.error && !locked && !Object.keys(fields).some((f) => known.includes(f)) ? save.error : null;

  function submit(e: FormEvent) {
    e.preventDefault();
    setRefusedKinds(noKinds);
    if (!noKinds) save.mutate();
  }
  const toggle = (kind: string, on: boolean) => setKinds((prev) => (on ? [...new Set([...prev, kind])] : prev.filter((k) => k !== kind)));

  return (
    <form onSubmit={submit} className="flex flex-col gap-3" aria-label={webhook ? `Edit webhook ${webhook.name}` : "Add webhook"}>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Name" error={fields.name}>
          {(a) => <Input {...a} value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} autoComplete="off" data-autofocus="" />}
        </Field>
        <Field label="Format" error={fields.format}>
          {(a) => (
            <Select
              {...a}
              value={format}
              onChange={(e) => {
                const next = e.target.value as WebhookFormat;
                setFormat(next);
                // The server forgets the priority of another format too.
                setPriority(webhook?.format === next && webhook.priority != null ? String(webhook.priority) : "");
              }}
            >
              {FORMATS.map((f) => (
                <option key={f} value={f}>
                  {FORMAT_NAME[f]}
                </option>
              ))}
            </Select>
          )}
        </Field>
      </div>
      <p className="text-xs text-muted wrap-anywhere" data-testid="webhook-format-sentence">
        {formatSentence(format, facts.data)}
      </p>
      {webhook && !webhook.url_set ? (
        <p role="alert" className="flex items-start gap-2 rounded-md border border-warn/30 bg-warn-soft px-3 py-2 text-sm">
          <IconAlert className="mt-0.5 shrink-0 text-warn" />
          The stored URL was lost when the secrets were reset. Enter it again; nothing is sent until then.
        </p>
      ) : null}
      <Field
        label={push ? service.url_label : "URL"}
        hint={
          <span data-testid="webhook-url-state">
            {keepsUrl
              ? `A URL on ${webhook?.url_host || "an unnamed host"} is set. Leave empty to keep it.`
              : service.url === "defaulted"
                ? `Leave empty for ${service.default_url ?? "the service's public address"}.`
                : "The address messages are sent to: http or https, without credentials."}{" "}
            It is write-only: Kura shows its host and never the URL again.
          </span>
        }
        error={fields.url}
      >
        {(a) => (
          <Input
            {...a}
            value={url}
            onChange={(e) => setUrl(e.target.value)}
            required={!webhook?.url_set && service.url !== "defaulted"}
            autoComplete="off"
            spellCheck={false}
            className="font-mono"
            placeholder={keepsUrl ? "••••••••" : (service.default_url ?? "https://")}
          />
        )}
      </Field>
      {push && service.secret !== "unused" ? (
        <Field
          label={`${service.secret_label ?? "Secret"}${service.secret === "optional" ? " (optional)" : ""}`}
          hint={canKeep ? "One is stored. Leave empty to keep it. It is write-only: Kura never shows it again." : "It is stored encrypted and is write-only: Kura never shows it again."}
          error={fields.secret}
        >
          {(a) => <Input {...a} type="password" value={secret} onChange={(e) => setSecret(e.target.value)} autoComplete="new-password" required={service.secret === "required" && !canKeep} />}
        </Field>
      ) : null}
      {push && service.recipient !== "unused" ? (
        <Field
          label={service.recipient_label ?? "Recipient"}
          hint={webhook?.recipient_set && !formatChanged ? "One is stored. Leave empty to keep it. Stored encrypted; Kura never shows it again." : "Stored encrypted; Kura never shows it again."}
          error={fields.recipient}
        >
          {(a) => <Input {...a} value={recipient} onChange={(e) => setRecipient(e.target.value)} autoComplete="off" spellCheck={false} className="font-mono" required={!webhook?.recipient_set || formatChanged} />}
        </Field>
      ) : null}
      {push && service.priority ? (
        <Field label="Priority" hint={`From ${service.priority.min} to ${service.priority.max}. Empty is the service's default (${service.priority.default}).`} error={fields.priority}>
          {(a) => (
            <Select {...a} value={priority} onChange={(e) => setPriority(e.target.value)}>
              <option value="">Default ({service.priority?.default})</option>
              {Array.from({ length: (service.priority?.max ?? 0) - (service.priority?.min ?? 0) + 1 }, (_, i) => (service.priority?.min ?? 0) + i).map((p) => (
                <option key={p} value={String(p)}>
                  {p}
                </option>
              ))}
            </Select>
          )}
        </Field>
      ) : null}
      {format === "generic" ? (
        <fieldset className="flex flex-col gap-2" data-testid="webhook-secret-fields">
          <legend className="mb-1 text-xs font-medium text-muted">Signing secret</legend>
          {(
            [
              ...(canKeep ? ([["keep", "Keep the stored secret"]] as const) : []),
              ["generate", canKeep ? "Generate a new one (shown once; the old one stops working)" : "Let Kura generate one (shown once after saving)"],
              ["own", "Enter my own"],
            ] as const
          ).map(([v, text]) => (
            <label key={v} className="flex items-center gap-2 text-sm">
              <input type="radio" name="webhook-secret" className="size-4 accent-accent" checked={choice === v} onChange={() => setPicked(v)} />
              {text}
            </label>
          ))}
          {choice === "own" ? (
            <Field label="Secret" hint="16 to 256 characters. It is write-only: Kura never shows it again." error={fields.secret}>
              {(a) => <Input {...a} type="password" value={secret} onChange={(e) => setSecret(e.target.value)} autoComplete="new-password" required />}
            </Field>
          ) : fields.secret ? (
            <p role="alert" className="text-xs text-danger">
              {fields.secret}
            </p>
          ) : null}
        </fieldset>
      ) : null}
      <fieldset className="flex flex-col gap-2">
        <legend className="mb-1 text-xs font-medium text-muted">What it receives</legend>
        <Checkbox label="Every kind" hint="Also kinds added by a later version." checked={every} onChange={(e) => setEvery(e.target.checked)} />
        {!every ? (
          facts.isPending ? (
            <Loading />
          ) : facts.isError ? (
            <ErrorState error={facts.error} retry={() => void facts.refetch()} title="The kinds could not be loaded" />
          ) : (
            <div className="grid gap-2 sm:grid-cols-2" data-testid="webhook-kinds">
              {facts.data.items.map((k) => (
                <Checkbox key={k.kind} label={k.title || k.kind} hint={k.description} checked={kinds.includes(k.kind)} onChange={(e) => toggle(k.kind, e.target.checked)} />
              ))}
            </div>
          )
        ) : null}
        {(refusedKinds && noKinds) || fields.kinds ? (
          <p role="alert" className="text-xs text-danger">
            {refusedKinds && noKinds ? "Choose at least one kind, or tick Every kind." : fields.kinds}
          </p>
        ) : null}
      </fieldset>
      <Checkbox label="Enabled" hint="Switched off, nothing is sent and nothing is kept for later." checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
      <DeliveryFacts facts={facts.data} />
      {locked ? (
        <p role="alert" className="rounded-md border border-danger/30 bg-danger-soft px-3 py-2 text-sm">
          The stored secrets are locked, so a webhook URL cannot be stored. Bring the key file back or reset the secrets (Settings → Backups), then save again.
        </p>
      ) : null}
      {other ? <ErrorState error={other} title="The webhook was not saved" /> : null}
      <div className="flex justify-end gap-2">
        {onCancel ? (
          <Button variant="ghost" onClick={onCancel}>
            Cancel
          </Button>
        ) : null}
        <Button type="submit" variant="primary" busy={save.isPending}>
          {webhook ? "Save" : "Add webhook"}
        </Button>
      </div>
    </form>
  );
}

const DELIVERIES_PAGE = 25;
const STATUSES: WebhookDeliveryStatus[] = ["pending", "delivered", "failed"];

function DeliveryRow({ d }: { d: WebhookDelivery }) {
  return (
    <tr data-testid="webhook-delivery" data-status={d.status}>
      <td data-label="Status">
        <StateBadge value={d.status} />
      </td>
      <td data-label="Kind">
        <span className="font-mono text-xs wrap-anywhere">{d.kind}</span>
        <details className="mt-1 text-xs">
          <summary className="cursor-pointer text-faint hover:text-fg">Data</summary>
          <pre className="mt-1 max-h-60 max-w-[60ch] overflow-auto rounded-md border border-line bg-raised p-2 font-mono text-2xs" data-testid="webhook-delivery-data">
            {JSON.stringify(d.data, null, 2)}
          </pre>
        </details>
      </td>
      <td data-label="Events" className="num">
        {num(d.count)}
      </td>
      <td data-label="Attempts" className="num">
        {num(d.attempts)}
      </td>
      <td data-label="HTTP" className="num">
        {d.http_status > 0 ? d.http_status : <span className="text-faint">–</span>}
      </td>
      <td data-label="Last error" className="max-w-[32ch] text-xs text-muted wrap-anywhere">
        {d.last_error || <span className="text-faint">–</span>}
      </td>
      <td data-label="Event" className="text-xs tnum" title={d.event_at}>
        {dateTime(d.event_at)}
      </td>
      <td data-label="Then" className="text-xs tnum">
        {d.delivered_at ? `delivered ${dateTime(d.delivered_at)}` : d.next_attempt_at ? `next attempt ${dateTime(d.next_attempt_at)}` : <span className="text-faint">–</span>}
      </td>
    </tr>
  );
}

/** The messages of one webhook. Read again by the button, and by itself while one shown is pending. */
export function WebhookDeliveries({ webhook }: { webhook: Pick<Webhook, "id" | "name"> }) {
  const [status, setStatus] = useState<WebhookDeliveryStatus | "">("");
  const [offset, setOffset] = useState(0);
  const q = useQuery(webhookDeliveriesQuery(webhook.id, status || undefined, DELIVERIES_PAGE, offset));
  return (
    <div className="flex flex-col gap-3" data-testid="webhook-deliveries">
      <div className="flex flex-wrap items-center gap-2">
        <Select
          aria-label="Delivery status"
          className="w-auto"
          value={status}
          onChange={(e) => {
            setStatus(e.target.value as WebhookDeliveryStatus | "");
            setOffset(0);
          }}
        >
          <option value="">Every status</option>
          {STATUSES.map((s) => (
            <option key={s} value={s}>
              {s}
            </option>
          ))}
        </Select>
        <Button size="sm" icon={<IconRefresh size={14} />} busy={q.isFetching} onClick={() => void q.refetch()}>
          Refresh
        </Button>
        {q.data ? <span className="text-sm text-muted tnum">{num(q.data.total)} messages</span> : null}
      </div>
      {q.isPending ? (
        <Loading />
      ) : q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} title="The deliveries could not be loaded" />
      ) : q.data.items.length === 0 ? (
        <EmptyState title="No messages">{status ? `No message of this webhook is ${status}.` : "Nothing was sent to this webhook yet. It receives only what happens after it was created or switched on."}</EmptyState>
      ) : (
        <div className="overflow-x-auto rounded-md border border-line">
          <table className="rtable">
            <thead>
              <tr>
                <th>Status</th>
                <th>Kind</th>
                <th className="num">Events</th>
                <th className="num">Attempts</th>
                <th className="num">HTTP</th>
                <th>Last error</th>
                <th>Event</th>
                <th>Then</th>
              </tr>
            </thead>
            <tbody>
              {q.data.items.map((d) => (
                <DeliveryRow key={d.id} d={d} />
              ))}
            </tbody>
          </table>
        </div>
      )}
      {q.data ? <Pagination total={q.data.total} limit={DELIVERIES_PAGE} offset={offset} onChange={setOffset} label="Delivery pages" /> : null}
    </div>
  );
}

/** Settings → Notifications: outbound webhooks with their test and their deliveries. */
export function WebhookManager() {
  const client = useQueryClient();
  const q = useQuery(webhooksQuery);
  const facts = useQuery(webhookKindsQuery);
  const [editing, setEditing] = useState<Webhook | "new" | null>(null);
  const [removing, setRemoving] = useState<Webhook | null>(null);
  const [deliveries, setDeliveries] = useState<Webhook | null>(null);
  const [revealed, setRevealed] = useState<{ name: string; secret: string } | null>(null);
  const [tests, setTests] = useState<Record<number, WebhookTest>>({});
  const test = useMutation({
    mutationFn: (id: number) => api.post<WebhookTest>("/webhooks/{id}/test", { params: { id } }),
    onSuccess: (res, id) => setTests((t) => ({ ...t, [id]: res })),
    onError: (e) => toast.error("The test could not run", e),
  });
  const toggle = useMutation({
    mutationFn: (w: Webhook) => api.patch<Webhook>("/webhooks/{id}", { params: { id: w.id }, body: { enabled: !w.enabled } }),
    onSuccess: (w) => {
      toast.ok(w.enabled ? "Webhook switched on" : "Webhook switched off", w.name);
      void client.invalidateQueries({ queryKey: qk.webhooks });
    },
    onError: (e) => toast.error("The webhook was not changed", e),
  });
  const remove = useMutation({
    mutationFn: (id: number) => api.delete("/webhooks/{id}", { params: { id } }),
    onSuccess: () => {
      toast.ok("Webhook deleted");
      setRemoving(null);
      void client.invalidateQueries({ queryKey: qk.webhooks });
    },
    onError: (e) => toast.error("The webhook was not deleted", e),
  });

  if (q.isPending) return <Loading />;
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  const items = q.data.items;
  return (
    <div className="flex flex-col gap-3" data-testid="webhook-manager">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="flex min-w-0 flex-col gap-1">
          <p className="max-w-[70ch] text-sm text-muted">Webhooks: Kura sends a message to each address when something of a chosen kind happens.</p>
          <DeliveryFacts facts={facts.data} />
        </div>
        <Button icon={<IconPlus />} onClick={() => setEditing("new")}>
          Add webhook
        </Button>
      </div>
      {items.length === 0 ? (
        <EmptyState title="No webhooks">Add one to be told about what Kura does: a generic receiver that checks a signature, or a Discord channel.</EmptyState>
      ) : (
        <ul className="flex flex-col gap-3">
          {items.map((w) => (
            <li key={w.id} className="rounded-lg border border-line bg-surface p-4" data-testid={`webhook-${w.name}`}>
              <div className="flex flex-wrap items-start justify-between gap-3">
                <div className="min-w-0">
                  <p className="flex flex-wrap items-center gap-2">
                    <span className="font-semibold wrap-anywhere">{w.name}</span>
                    <Badge tone="accent">{FORMAT_NAME[w.format] ?? w.format}</Badge>
                    <Badge tone={w.enabled ? "ok" : "neutral"}>{w.enabled ? "enabled" : "disabled"}</Badge>
                    {w.format === "generic" ? <Badge tone={w.secret_set ? "neutral" : "warn"}>{w.secret_set ? "secret set" : "secret not set"}</Badge> : null}
                  </p>
                  <p className="mt-1 text-xs text-muted">
                    Host <span className="font-mono text-fg wrap-anywhere" data-testid="webhook-host">{w.url_host || "–"}</span> · receives {kindsSummary(w)} · changed {relative(w.updated_at)}
                  </p>
                  {!w.url_set ? (
                    <p role="alert" className="mt-2 flex items-start gap-2 rounded-md border border-warn/30 bg-warn-soft px-3 py-2 text-sm" data-testid="webhook-url-missing">
                      <IconAlert className="mt-0.5 shrink-0 text-warn" />
                      The URL of this webhook was lost when the secrets were reset. Edit it and enter the URL again; nothing is sent until then.
                    </p>
                  ) : null}
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <Checkbox label="Enabled" aria-label={`${w.name} enabled`} checked={w.enabled} disabled={toggle.isPending && toggle.variables?.id === w.id} onChange={() => toggle.mutate(w)} />
                  <Button size="sm" busy={test.isPending && test.variables === w.id} onClick={() => test.mutate(w.id)} aria-label={`Test ${w.name}`}>
                    Test
                  </Button>
                  <Button size="sm" onClick={() => setDeliveries(w)} aria-label={`Deliveries of ${w.name}`}>
                    Deliveries
                  </Button>
                  <Button size="sm" onClick={() => setEditing(w)} aria-label={`Edit ${w.name}`}>
                    Edit
                  </Button>
                  <Button size="sm" variant="danger" icon={<IconTrash size={14} />} onClick={() => setRemoving(w)} aria-label={`Delete ${w.name}`}>
                    Delete
                  </Button>
                </div>
              </div>
              {tests[w.id] ? (
                <div className="mt-3">
                  <WebhookTestResult result={tests[w.id] as WebhookTest} />
                </div>
              ) : null}
            </li>
          ))}
        </ul>
      )}
      <Dialog open={editing !== null} onClose={() => setEditing(null)} size="lg" title={editing === "new" ? "Add webhook" : `Edit ${editing?.name ?? ""}`}>
        {editing !== null ? (
          <WebhookForm
            webhook={editing === "new" ? undefined : editing}
            onSaved={(w) => {
              setEditing(null);
              if (w.secret) setRevealed({ name: w.name, secret: w.secret });
            }}
            onCancel={() => setEditing(null)}
          />
        ) : null}
      </Dialog>
      {revealed ? <SecretOnceDialog webhook={revealed.name} secret={revealed.secret} onClose={() => setRevealed(null)} /> : null}
      {deliveries ? (
        <Dialog open onClose={() => setDeliveries(null)} size="xl" title={`Deliveries of ${deliveries.name}`} description="The messages sent, or waiting to be sent, to this webhook. Newest first.">
          <WebhookDeliveries webhook={deliveries} />
        </Dialog>
      ) : null}
      <Dialog
        open={removing !== null}
        onClose={() => setRemoving(null)}
        size="sm"
        title={`Delete ${removing?.name ?? ""}?`}
        description="Kura stops sending to it and forgets its URL and secret, with the record of its deliveries."
        footer={
          <>
            <Button variant="ghost" onClick={() => setRemoving(null)}>
              Cancel
            </Button>
            <Button variant="danger" busy={remove.isPending} onClick={() => removing && remove.mutate(removing.id)}>
              Delete webhook
            </Button>
          </>
        }
      >
        <p className="font-mono text-sm wrap-anywhere">{removing?.url_host}</p>
      </Dialog>
    </div>
  );
}
