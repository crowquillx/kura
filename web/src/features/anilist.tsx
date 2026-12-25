import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useEffect, useState } from "react";
import { api, ApiError } from "../api/client";
import { anilistSettingsQuery, anilistSuggestionsQuery, anilistUnmappedQuery, jobQuery, profilesQuery, qk, settingsQuery } from "../api/queries";
import type { AniListAction, AniListChange, AniListInput, AniListList, AniListOutbound, AniListRule, AniListSettings, AniListSkip, AniListSuggestion, AniListSyncReport, Enqueued, Monitor, MonitorMode, QualityProfile } from "../api/types";
import { dateTime, humanize, num, relative } from "../lib/format";
import { Dialog } from "../ui/Dialog";
import { IconAlert, IconCheck, IconCopy, IconExternal, IconRefresh } from "../ui/icons";
import { Pagination } from "../ui/Pagination";
import { Badge, Button, Card, CardHeader, Checkbox, ErrorState, Field, Input, Loading, Select, Skeleton, StateBadge } from "../ui/primitives";
import { toast } from "../ui/Toast";
import { MODE, MonitorForm } from "./monitor";
import { OwnedBadge, ownedPath } from "./ownership";
import { SettingsForm, type SettingText } from "./settingsForm";

/** The outcomes the server's OAuth callback puts into the address. */
export type Outcome = "connected" | "denied" | "bad_state" | "refused" | "not_configured" | "failed";

const OUTCOME: Record<Outcome, { ok: boolean; title: string; text: string }> = {
  connected: { ok: true, title: "The AniList account is connected", text: "Kura can read its lists now. Nothing is monitored until a list has a rule and inbound sync is on." },
  denied: { ok: false, title: "The authorization was declined at AniList", text: "Nothing was connected. Connect again when you want to." },
  bad_state: { ok: false, title: "The answer from AniList did not match a request from this server", text: "The request had expired, was used already, or did not start here. Nothing was connected; start again with Connect." },
  refused: { ok: false, title: "AniList refused to issue a token", text: "Check the client ID, the client secret and the redirect URL registered at AniList, then connect again." },
  not_configured: { ok: false, title: "AniList is not configured", text: "The client ID and secret must be saved, and this build must have an AniList address, before an account can be connected." },
  failed: { ok: false, title: "The connection could not be completed", text: "The server's log says why. Nothing was connected." },
};

export function OutcomeBanner({ outcome, onDismiss }: { outcome: Outcome; onDismiss?: (() => void) | undefined }) {
  const o = OUTCOME[outcome];
  return (
    <div role={o.ok ? "status" : "alert"} className={`flex items-start gap-3 rounded-lg border p-4 text-sm ${o.ok ? "border-ok/30 bg-ok-soft" : "border-warn/30 bg-warn-soft"}`} data-testid="anilist-outcome" data-outcome={outcome}>
      {o.ok ? <IconCheck className="mt-0.5 shrink-0 text-ok" /> : <IconAlert className="mt-0.5 shrink-0 text-warn" />}
      <div className="min-w-0 flex-1">
        <p className="font-medium">{o.title}</p>
        <p className="text-muted">{o.text}</p>
      </div>
      {onDismiss ? (
        <Button size="sm" variant="ghost" onClick={onDismiss}>
          Dismiss
        </Button>
      ) : null}
    </div>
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
      toast.error("The browser refused to copy", new Error("Select the address and copy it by hand."));
    }
  }
  return (
    <Button size="sm" icon={copied ? <IconCheck /> : <IconCopy />} onClick={() => void copy()}>
      {copied ? "Copied" : "Copy"}
    </Button>
  );
}

function useSaveAniList(done?: (s: AniListSettings) => void) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (body: AniListInput) => api.put<AniListSettings>("/settings/anilist", { body }),
    onSuccess: (next) => {
      client.setQueryData(anilistSettingsQuery.queryKey, next);
      void client.invalidateQueries({ queryKey: qk.anilist });
      done?.(next);
    },
  });
}

/* ---------- 1. Connection ---------- */

const CONNECT_ERRORS: Record<string, string> = {
  base_url_required: "The server does not know its public address. Start it with --base-url; the address AniList sends the browser back to is built from it.",
  anilist_not_configured: "Save the client ID and the client secret first.",
  anilist_unavailable: "This build was given no AniList address, so no account can be connected.",
  anilist_not_connected: "No AniList account is connected.",
  secrets_locked: "The stored secrets are locked, so the client secret and the token cannot be stored. Bring the key file back or reset the secrets (Settings → Backups).",
};

function refusalText(e: unknown, table: Record<string, string>): string | undefined {
  return e instanceof ApiError ? table[e.code] : undefined;
}

export interface ConnectionProps {
  settings: AniListSettings;
  /** Sends the browser to AniList. Replaced in tests. */
  go?: (url: string) => void;
}

export function AniListConnection({ settings, go = (url) => void (window.location.href = url) }: ConnectionProps) {
  const [clientId, setClientId] = useState(settings.client_id);
  const [secret, setSecret] = useState("");
  const [clear, setClear] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const client = useQueryClient();
  const save = useSaveAniList(() => {
    toast.ok("AniList client saved");
    setSecret("");
    setClear(false);
  });
  const connect = useMutation({
    mutationFn: () => api.post<{ authorize_url: string; redirect_uri: string; expires_at: string }>("/settings/anilist/connect"),
    onSuccess: (r) => go(r.authorize_url),
  });
  const disconnect = useMutation({
    mutationFn: () => api.post<AniListSettings>("/settings/anilist/disconnect"),
    onSuccess: (next) => {
      toast.ok("AniList account disconnected");
      setConfirming(false);
      client.setQueryData(anilistSettingsQuery.queryKey, next);
      void client.invalidateQueries({ queryKey: qk.anilist });
    },
    onError: (e) => toast.error(refusalText(e, CONNECT_ERRORS) ?? "The account was not disconnected", e),
  });
  const fields = save.error instanceof ApiError ? save.error.fields : {};
  const saveRefusal = refusalText(save.error, CONNECT_ERRORS);
  const saveOther = save.error && !saveRefusal && !fields.client_id && !fields.client_secret ? save.error : null;
  const dirty = clientId.trim() !== settings.client_id || secret !== "" || clear;
  const ready = settings.available && settings.client_id !== "" && settings.client_secret_set && settings.redirect_uri !== null;
  const why = !settings.available
    ? "This build has no AniList address."
    : settings.redirect_uri === null
      ? "The server must be started with --base-url first."
      : settings.client_id === "" || !settings.client_secret_set
        ? "Save the client ID and the client secret first."
        : dirty
          ? "Save the changes first."
          : undefined;

  function submit(e: FormEvent) {
    e.preventDefault();
    const body: AniListInput = { client_id: clientId.trim() };
    // The secret is write-only: an empty value keeps the stored one.
    if (clear) body.clear_client_secret = true;
    else if (secret !== "") body.client_secret = secret;
    save.mutate(body);
  }

  return (
    <div className="flex flex-col gap-4 p-4" data-testid="anilist-connection" data-connected={settings.connected}>
      {!settings.available ? (
        <p role="alert" className="rounded-md border border-warn/30 bg-warn-soft px-3 py-2 text-sm" data-testid="anilist-unavailable">
          This build was given no AniList address: an account cannot be connected and nothing is sent to AniList for one.
        </p>
      ) : null}
      {settings.token_refused ? (
        <p role="alert" className="flex items-start gap-2 rounded-md border border-danger/30 bg-danger-soft px-3 py-2 text-sm" data-testid="anilist-token-refused">
          <IconAlert className="mt-0.5 shrink-0 text-danger" />
          AniList refused the token; connect again. Until then nothing is synced.
        </p>
      ) : null}

      <ol className="flex list-decimal flex-col gap-2 pl-5 text-sm">
        <li>
          Create an API client at AniList: on anilist.co, Settings → Developer → Create new client.{" "}
          <a href="https://anilist.co/settings/developer" target="_blank" rel="noreferrer noopener" className="inline-flex items-center gap-1 text-accent underline decoration-accent/40 underline-offset-2">
            Open it <IconExternal size={12} />
            <span className="sr-only">(opens in a new tab)</span>
          </a>
        </li>
        <li>
          Set the client's redirect URL to this address:
          {settings.redirect_uri !== null ? (
            <span className="mt-1 flex flex-wrap items-center gap-2">
              <code className="min-w-0 rounded-md border border-line bg-raised px-2 py-1 font-mono text-xs wrap-anywhere select-all" data-testid="anilist-redirect-uri">
                {settings.redirect_uri}
              </code>
              <CopyButton text={settings.redirect_uri} />
            </span>
          ) : (
            <span className="mt-1 block rounded-md border border-warn/30 bg-warn-soft px-3 py-2 text-xs" data-testid="anilist-no-base-url">
              The server does not know its public address, so there is no redirect URL to register. Start it with <code>--base-url</code>, then come back.
            </span>
          )}
        </li>
        <li>Enter the client's ID and secret below, save, then connect.</li>
      </ol>

      <form onSubmit={submit} className="flex flex-col gap-3" aria-label="AniList client" inert={save.isPending}>
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Client ID" error={fields.client_id}>
            {(a) => <Input {...a} value={clientId} onChange={(e) => setClientId(e.target.value)} autoComplete="off" spellCheck={false} inputMode="numeric" className="tnum" />}
          </Field>
          <Field
            label="Client secret"
            hint={<span data-testid="anilist-secret-state">{clear ? "The stored secret will be removed when you save." : settings.client_secret_set ? "A secret is set. Leave empty to keep it." : "No secret is set."} It is write-only: Kura never shows it again.</span>}
            error={fields.client_secret}
          >
            {(a) => <Input {...a} type="password" value={secret} disabled={clear} onChange={(e) => setSecret(e.target.value)} autoComplete="new-password" placeholder={settings.client_secret_set ? "••••••••" : ""} />}
          </Field>
        </div>
        {settings.client_secret_set ? (
          <Checkbox
            label="Remove the stored secret"
            checked={clear}
            onChange={(e) => {
              setClear(e.target.checked);
              if (e.target.checked) setSecret("");
            }}
          />
        ) : null}
        {saveRefusal ? (
          <p role="alert" className="text-sm text-danger">
            {saveRefusal}
          </p>
        ) : null}
        {saveOther ? <ErrorState error={saveOther} title="The client was not saved" /> : null}
        <div className="flex flex-wrap items-center justify-end gap-2">
          <Button type="submit" busy={save.isPending} disabled={!dirty}>
            Save client
          </Button>
        </div>
      </form>

      <div className="flex flex-col gap-2 border-t border-line pt-4">
        {settings.connected ? (
          <div className="flex flex-wrap items-center gap-3" data-testid="anilist-account">
            <div className="min-w-0 flex-1 basis-60 text-sm">
              <p className="flex flex-wrap items-center gap-2">
                <Badge tone={settings.token_refused ? "danger" : "ok"}>{settings.token_refused ? "token refused" : "connected"}</Badge>
                <span className="font-semibold wrap-anywhere">{settings.user || `user ${settings.user_id}`}</span>
              </p>
              <p className="mt-1 text-xs text-muted">
                {settings.connected_at ? <>Connected since {dateTime(settings.connected_at)}</> : "Connected"}
                {settings.token_expires_at ? <> · the token expires {dateTime(settings.token_expires_at)}</> : null}
              </p>
            </div>
            <Button busy={connect.isPending} disabled={!ready || dirty} title={why} onClick={() => connect.mutate()}>
              Connect again
            </Button>
            <Button variant="danger" onClick={() => setConfirming(true)}>
              Disconnect
            </Button>
          </div>
        ) : (
          <div className="flex flex-wrap items-center gap-3">
            <p className="min-w-0 flex-1 basis-60 text-sm text-muted" data-testid="anilist-not-connected">
              No AniList account is connected.{why ? ` ${why}` : " Connect sends this browser to AniList to authorize Kura, and back."}
            </p>
            <Button variant="primary" busy={connect.isPending} disabled={!ready || dirty} onClick={() => connect.mutate()} data-testid="anilist-connect">
              Connect
            </Button>
          </div>
        )}
        {connect.error ? (
          refusalText(connect.error, CONNECT_ERRORS) ? (
            <p role="alert" className="text-sm text-danger" data-testid="anilist-connect-refused">
              {refusalText(connect.error, CONNECT_ERRORS)}
            </p>
          ) : (
            <ErrorState error={connect.error} title="The connection could not be started" />
          )
        ) : null}
      </div>

      <Dialog
        open={confirming}
        onClose={() => setConfirming(false)}
        size="sm"
        title="Disconnect the AniList account?"
        description="The token is removed and nothing is synced any more. The rules, the entries read so far and every monitor stay as they are."
        footer={
          <>
            <Button variant="ghost" onClick={() => setConfirming(false)}>
              Cancel
            </Button>
            <Button variant="danger" busy={disconnect.isPending} onClick={() => disconnect.mutate()}>
              Disconnect account
            </Button>
          </>
        }
      >
        <p className="text-sm wrap-anywhere">{settings.user}</p>
      </Dialog>
    </div>
  );
}

/* ---------- 2. Inbound: lists and rules ---------- */

const ACTIONS: { value: AniListAction; label: string }[] = [
  { value: "ignore", label: "Ignore" },
  { value: "add_unmonitored", label: "Add unmonitored" },
  { value: "monitor", label: "Monitor" },
];

/** The modes a rule may give a monitor. */
export const RULE_MODES: MonitorMode[] = ["all", "future", "missing", "existing_upgrades", "specials"];

/** Status lists first, in the server's order, then the custom lists by name. */
export function orderedLists(lists: AniListList[], statuses: string[]): AniListList[] {
  const rank = (l: AniListList) => (l.custom ? statuses.length : statuses.indexOf(l.key) === -1 ? statuses.length : statuses.indexOf(l.key));
  return [...lists].sort((a, b) => Number(a.custom) - Number(b.custom) || rank(a) - rank(b) || a.name.localeCompare(b.name));
}

export function listName(key: string): string {
  return key.startsWith("custom:") ? key.slice("custom:".length) : humanize(key.toLowerCase());
}

export function AniListInbound({ settings, profiles }: { settings: AniListSettings; profiles: QualityProfile[] }) {
  const lists = orderedLists(settings.lists, settings.statuses);
  const [rules, setRules] = useState<Record<string, AniListRule>>(() => Object.fromEntries(settings.lists.map((l) => [l.key, l.rule])));
  const save = useSaveAniList(() => toast.ok("AniList rules saved"));
  const toggle = useSaveAniList((s) => toast.ok(s.inbound_enabled ? "Inbound sync switched on" : "Inbound sync switched off"));
  const fields = save.error instanceof ApiError ? save.error.fields : {};
  const ruleErrors = Object.keys(fields).some((k) => k.startsWith("rules"));
  const other = save.error && !ruleErrors ? save.error : null;
  const stored = Object.fromEntries(settings.lists.map((l) => [l.key, l.rule]));
  const dirty = JSON.stringify(effective(rules)) !== JSON.stringify(effective(stored));

  const set = (key: string, patch: Partial<AniListRule>) => setRules((prev) => ({ ...prev, [key]: { ...(prev[key] ?? { action: "ignore" }), ...patch } }));
  function setAction(key: string, action: AniListAction) {
    if (action === "monitor") {
      const first = profiles[0]?.id;
      set(key, { action, mode: rules[key]?.mode ?? "all", ...(rules[key]?.profile_id || first === undefined ? {} : { profile_id: first }) });
    } else set(key, { action });
  }

  return (
    <div className="flex flex-col" data-testid="anilist-inbound" inert={save.isPending}>
      <div className="flex flex-col gap-2 border-b border-line p-4">
        <Checkbox
          label="Read the lists and apply the rules below"
          hint={`${settings.sync_interval_hours > 0 ? `Every ${settings.sync_interval_hours} hours, and when you sync by hand.` : "Only when you sync by hand: the schedule is off."} Off, nothing is read from the account.`}
          checked={settings.inbound_enabled}
          disabled={toggle.isPending}
          onChange={(e) => toggle.mutate({ inbound_enabled: e.target.checked })}
        />
        {toggle.error ? <ErrorState error={toggle.error} title="The switch was not changed" /> : null}
      </div>
      <div className="overflow-x-auto">
        <table className="rtable">
          <thead>
            <tr>
              <th>List</th>
              <th className="num">Entries</th>
              <th>Action</th>
              <th>Quality profile</th>
              <th>Monitor mode</th>
            </tr>
          </thead>
          <tbody>
            {lists.map((l) => {
              const r = rules[l.key] ?? { action: "ignore" };
              const error = fields[`rules.${l.key}`];
              return (
                <tr key={l.key} data-testid="anilist-list" data-list={l.key}>
                  <td data-label="List">
                    <span className="font-medium wrap-anywhere">{listName(l.key)}</span>
                    {l.custom ? <Badge className="ml-2">custom list</Badge> : null}
                    {error ? (
                      <span role="alert" className="mt-1 block text-xs text-danger">
                        {error}
                      </span>
                    ) : null}
                  </td>
                  <td data-label="Entries" className="num">
                    {num(l.entries)}
                  </td>
                  <td data-label="Action">
                    <Select aria-label={`Action for ${listName(l.key)}`} className="w-auto" value={r.action} onChange={(e) => setAction(l.key, e.target.value as AniListAction)}>
                      {ACTIONS.map((a) => (
                        <option key={a.value} value={a.value}>
                          {a.label}
                        </option>
                      ))}
                    </Select>
                  </td>
                  <td data-label="Quality profile">
                    {r.action === "ignore" ? (
                      <span className="text-faint">–</span>
                    ) : (
                      <Select
                        aria-label={`Quality profile for ${listName(l.key)}`}
                        className="w-auto"
                        value={r.profile_id ?? ""}
                        onChange={(e) => {
                          const { profile_id: _old, ...rest } = r;
                          setRules((prev) => ({ ...prev, [l.key]: e.target.value === "" ? rest : { ...rest, profile_id: Number(e.target.value) } }));
                        }}
                      >
                        {r.action === "add_unmonitored" ? <option value="">The first profile</option> : r.profile_id ? null : <option value="">Choose a profile</option>}
                        {profiles.map((p) => (
                          <option key={p.id} value={p.id}>
                            {p.name}
                          </option>
                        ))}
                      </Select>
                    )}
                  </td>
                  <td data-label="Monitor mode">
                    {r.action === "monitor" ? (
                      <Select aria-label={`Monitor mode for ${listName(l.key)}`} className="w-auto" value={r.mode ?? "all"} title={MODE[(r.mode ?? "all") as MonitorMode]?.hint} onChange={(e) => set(l.key, { mode: e.target.value })}>
                        {RULE_MODES.map((m) => (
                          <option key={m} value={m}>
                            {MODE[m].name}
                          </option>
                        ))}
                      </Select>
                    ) : r.action === "add_unmonitored" ? (
                      <span className="text-xs text-muted">a monitor in mode “none”: it wants nothing</span>
                    ) : (
                      <span className="text-faint">–</span>
                    )}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
      <div className="flex flex-col gap-3 border-t border-line p-4">
        <ul className="flex max-w-[90ch] list-disc flex-col gap-1 pl-5 text-xs text-muted" data-testid="anilist-semantics">
          <li>Removing an entry on AniList never deletes anything in Kura. It only switches off a monitor that a rule created, and only if nothing was grabbed for that anime since.</li>
          <li>An anime a reference library holds is listed as owned elsewhere and not monitored.</li>
          <li>“Add unmonitored” creates a monitor in mode “none”: the anime is known to Kura and nothing is searched for it.</li>
          <li>
            <span className="tnum">{num(settings.rule_monitors)}</span> {settings.rule_monitors === 1 ? "monitor was" : "monitors were"} created by a rule so far.
          </li>
        </ul>
        {profiles.length === 0 ? <p className="text-xs text-warn">No quality profile exists yet: a “Monitor” rule needs one (Settings → Quality profiles).</p> : null}
        {other ? <ErrorState error={other} title="The rules were not saved" /> : null}
        <div className="flex justify-end">
          <Button variant="primary" busy={save.isPending} disabled={!dirty} onClick={() => save.mutate({ rules: effective(rules) })}>
            Save rules
          </Button>
        </div>
      </div>
    </div>
  );
}

/** The rules as they are sent: a list that is ignored has none, and a rule carries only what its action reads. */
export function effective(rules: Record<string, AniListRule>): Record<string, AniListRule> {
  const out: Record<string, AniListRule> = {};
  for (const key of Object.keys(rules).sort()) {
    const r = rules[key];
    if (!r || r.action === "ignore") continue;
    out[key] = { action: r.action, ...(r.profile_id ? { profile_id: r.profile_id } : {}), ...(r.action === "monitor" ? { mode: r.mode ?? "all" } : {}) };
  }
  return out;
}

/* ---------- 3. Sync ---------- */

const SYNC_ERRORS: Record<string, string> = {
  anilist_not_connected: "No AniList account is connected.",
  anilist_inbound_off: "Inbound sync is switched off.",
  anilist_token_refused: "AniList refused the stored token; connect the account again.",
  anilist_sync_failed: "The lists could not be read from AniList.",
};

const SKIP_REASON: Record<string, string> = {
  owned_elsewhere: "Owned elsewhere: a reference library holds it",
  already_monitored: "Monitored already, by a monitor no rule made",
  no_quality_profile: "No quality profile to monitor it with",
};

function ChangeList({ title, note, items, testid, tone }: { title: string; note: string; items: AniListChange[]; testid: string; tone?: "warn" }) {
  return (
    <section aria-label={title} className="flex flex-col gap-1.5" data-testid={testid}>
      <h4 className="flex items-baseline gap-2 text-sm font-semibold">
        {title} <span className={`text-xs font-normal tnum ${tone === "warn" && items.length > 0 ? "text-warn" : "text-faint"}`}>{num(items.length)}</span>
      </h4>
      <p className="text-xs text-muted">{note}</p>
      {items.length > 0 ? (
        <ul className="max-h-64 overflow-y-auto rounded-md border border-line text-sm">
          {items.map((c) => (
            <li key={`${c.aid}:${c.anilist_id}:${c.list}`} className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 border-b border-line px-3 py-1.5 last:border-b-0">
              <span className="min-w-0 font-medium wrap-anywhere">{c.title || `AniList ${c.anilist_id}`}</span>
              <span className="text-xs text-faint tnum">AniDB {c.aid}</span>
              <Badge>{listName(c.list)}</Badge>
              <span className="text-xs text-muted">
                {humanize(c.action).toLowerCase()}
                {c.mode ? ` · mode ${c.mode}` : ""}
              </span>
              {c.reason ? <span className="basis-full text-xs text-muted wrap-anywhere">{c.reason}</span> : null}
            </li>
          ))}
        </ul>
      ) : null}
    </section>
  );
}

/** A dry run, section by section, exactly as the server answered it. */
export function SyncReportView({ report }: { report: AniListSyncReport }) {
  const byReason = new Map<string, AniListSkip[]>();
  for (const s of report.skipped) byReason.set(s.reason, [...(byReason.get(s.reason) ?? []), s]);
  return (
    <div className="flex flex-col gap-4 rounded-md border border-line bg-raised p-3" data-testid="anilist-report" data-dry-run={report.dry_run}>
      <p className="text-sm text-muted">
        A dry run: the lists of <strong className="text-fg">{report.user}</strong> were read once and nothing was written. <span className="tnum">{num(report.entries)}</span> entries in <span className="tnum">{num(report.lists.length)}</span> lists.
      </p>
      {report.stops_withheld ? (
        <p role="alert" className="flex items-start gap-2 rounded-md border border-warn/30 bg-warn-soft px-3 py-2 text-sm" data-testid="anilist-stops-withheld">
          <IconAlert className="mt-0.5 shrink-0 text-warn" />
          Stops are withheld in this run: AniList returned no entry at all while rule-made monitors exist, and an empty answer is not taken as “every entry was removed”. No monitor would be switched off.
        </p>
      ) : null}
      <ChangeList title="To create" note="Monitors a rule would create." items={report.create} testid="anilist-report-create" />
      <ChangeList title="To stop" note="Rule-made monitors whose entry left the list; nothing was grabbed since, so they would be switched off." items={report.stop} testid="anilist-report-stop" tone="warn" />
      <ChangeList title="To resume" note="Rule-made monitors that were switched off and whose entry is back." items={report.resume} testid="anilist-report-resume" />
      <ChangeList title="Kept" note="Rule-made monitors whose entry left and which stay as they are." items={report.kept} testid="anilist-report-kept" />
      <section aria-label="Skipped" className="flex flex-col gap-1.5" data-testid="anilist-report-skipped">
        <h4 className="flex items-baseline gap-2 text-sm font-semibold">
          Skipped <span className="text-xs font-normal text-faint tnum">{num(report.skipped.length)}</span>
        </h4>
        {[...byReason.entries()].map(([reason, items]) => (
          <div key={reason} className="flex flex-col gap-1" data-reason={reason}>
            <p className="text-xs text-muted">
              {SKIP_REASON[reason] ?? humanize(reason)} · <span className="tnum">{num(items.length)}</span>
            </p>
            <ul className="max-h-64 overflow-y-auto rounded-md border border-line text-sm">
              {items.map((s) => (
                <li key={`${s.aid}:${s.anilist_id}:${s.list}`} className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 border-b border-line px-3 py-1.5 last:border-b-0">
                  <span className="min-w-0 font-medium wrap-anywhere">{s.title || `AniList ${s.anilist_id}`}</span>
                  <span className="text-xs text-faint tnum">AniDB {s.aid}</span>
                  <Badge>{listName(s.list)}</Badge>
                  {s.owned_elsewhere ? (
                    <span className="basis-full font-mono text-xs text-muted wrap-anywhere">
                      {s.owned_elsewhere.root}: {ownedPath(s.owned_elsewhere)}
                    </span>
                  ) : null}
                </li>
              ))}
            </ul>
          </div>
        ))}
      </section>
      <section aria-label="Unmapped" className="flex flex-col gap-1.5" data-testid="anilist-report-unmapped">
        <h4 className="flex items-baseline gap-2 text-sm font-semibold">
          Unmapped <span className="text-xs font-normal text-faint tnum">{num(report.unmapped.length)}</span>
        </h4>
        <p className="text-xs text-muted">Entries the mapping datasets give no AniDB ID for. Nothing is done with them.</p>
        {report.unmapped.length > 0 ? (
          <ul className="max-h-48 overflow-y-auto rounded-md border border-line text-sm">
            {report.unmapped.map((u) => (
              <li key={`${u.anilist_id}:${u.list}`} className="flex flex-wrap items-baseline gap-x-3 border-b border-line px-3 py-1.5 last:border-b-0">
                <AniListLink id={u.anilist_id} title={u.title} />
                {u.format ? <Badge>{u.format}</Badge> : null}
                <Badge>{listName(u.list)}</Badge>
              </li>
            ))}
          </ul>
        ) : null}
      </section>
    </div>
  );
}

const SETTLED = new Set(["succeeded", "failed", "cancelled"]);

export function AniListSync({ settings }: { settings: AniListSettings }) {
  const client = useQueryClient();
  const [jobId, setJobId] = useState<number | null>(null);
  const job = useQuery(jobQuery(jobId));
  const dry = useMutation({
    mutationFn: () => api.post<AniListSyncReport>("/anilist/sync", { body: { dry_run: true } }),
    onMutate: () => {
      if (run.isError) run.reset();
    },
  });
  const run = useMutation({
    mutationFn: () => api.post<Enqueued>("/anilist/sync", { body: {} }),
    onMutate: () => {
      // The report of a dry run that worked stays.
      if (dry.isError) dry.reset();
    },
    onSuccess: (r) => {
      setJobId(r.job_id);
      toast.ok(r.created ? "AniList sync queued" : "An AniList sync is already queued", `Job ${r.job_id}`);
      void client.invalidateQueries({ queryKey: qk.jobs });
    },
  });
  const state = job.data?.state;
  // When the job settles, what it changed is read again.
  useEffect(() => {
    if (state && SETTLED.has(state)) {
      void client.invalidateQueries({ queryKey: qk.anilist });
      void client.invalidateQueries({ queryKey: qk.monitors });
    }
  }, [state, client]);
  const last = settings.last_sync;
  const usable = settings.connected && settings.inbound_enabled;
  const error = dry.error ?? run.error;
  return (
    <div className="flex flex-col gap-3 p-4" data-testid="anilist-sync">
      {last ? (
        <div className="text-sm" data-testid="anilist-last-sync" data-ok={last.ok}>
          <p className="flex flex-wrap items-center gap-2">
            <Badge tone={last.ok ? "ok" : "danger"}>{last.ok ? "ok" : "failed"}</Badge>
            <span title={last.at}>Last sync {relative(last.at)}</span>
            <span className="text-muted tnum">
              · {num(last.entries)} entries · {num(last.unmapped)} unmapped · {num(last.created)} created · {num(last.stopped)} stopped · {num(last.resumed)} resumed
            </span>
          </p>
          {last.error ? <p className="mt-1 text-xs text-danger wrap-anywhere">{last.error}</p> : null}
        </div>
      ) : (
        <p className="text-sm text-muted" data-testid="anilist-last-sync">
          No sync has run yet.
        </p>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <Button busy={dry.isPending} disabled={!usable} onClick={() => dry.mutate()}>
          Dry run
        </Button>
        <Button variant="primary" icon={<IconRefresh size={14} />} busy={run.isPending} disabled={!usable} onClick={() => run.mutate()}>
          Sync now
        </Button>
        {!usable ? <span className="text-xs text-faint">{settings.connected ? "Inbound sync is switched off." : "Connect an account first."}</span> : null}
        {job.data ? (
          <span role="status" className="flex flex-wrap items-center gap-2 text-sm" data-testid="anilist-sync-job">
            Job {job.data.id} <StateBadge value={job.data.state} />
            {job.data.last_error ? <span className="text-danger wrap-anywhere">{job.data.last_error}</span> : null}
          </span>
        ) : null}
      </div>
      {error ? (
        refusalText(error, SYNC_ERRORS) ? (
          <div role="alert" className="rounded-md border border-danger/30 bg-danger-soft px-3 py-2 text-sm" data-testid="anilist-sync-refused">
            <p className="font-medium text-danger">{refusalText(error, SYNC_ERRORS)}</p>
            {error instanceof ApiError && error.code === "anilist_sync_failed" ? <p className="text-xs text-muted wrap-anywhere">{error.message}</p> : null}
          </div>
        ) : (
          <ErrorState error={error} title="The sync could not run" />
        )
      ) : null}
      {dry.data ? <SyncReportView report={dry.data} /> : null}
    </div>
  );
}

/* ---------- 4. Unmapped entries ---------- */

function AniListLink({ id, title }: { id: number; title: string }) {
  return (
    <a href={`https://anilist.co/anime/${id}`} target="_blank" rel="noreferrer noopener" className="inline-flex min-w-0 items-center gap-1 text-accent underline decoration-accent/40 underline-offset-2 wrap-anywhere hover:decoration-accent">
      {title || `AniList ${id}`}
      <IconExternal size={12} className="shrink-0" />
      <span className="sr-only">(opens in a new tab)</span>
    </a>
  );
}

const UNMAPPED_PAGE = 25;

export function AniListUnmapped() {
  const [offset, setOffset] = useState(0);
  const q = useQuery(anilistUnmappedQuery(UNMAPPED_PAGE, offset));
  if (q.isPending) return <Skeleton className="m-4 h-20" />;
  if (q.isError) {
    return (
      <div className="p-4">
        <ErrorState error={q.error} retry={() => void q.refetch()} title="The entries could not be loaded" />
      </div>
    );
  }
  if (q.data.total === 0) return <p className="p-4 text-sm text-muted">No unmapped entry: every entry read so far has an AniDB ID.</p>;
  return (
    <div data-testid="anilist-unmapped">
      <div className="overflow-x-auto">
        <table className="rtable">
          <thead>
            <tr>
              <th>Title</th>
              <th>Format</th>
              <th>List</th>
              <th>Airing</th>
              <th className="num">Progress</th>
              <th>Read</th>
            </tr>
          </thead>
          <tbody>
            {q.data.items.map((e) => (
              <tr key={`${e.anilist_id}:${e.list}`} data-testid="anilist-unmapped-row">
                <td data-label="Title">
                  <AniListLink id={e.anilist_id} title={e.title} />
                </td>
                <td data-label="Format">{e.format || <span className="text-faint">–</span>}</td>
                <td data-label="List">{listName(e.list)}</td>
                <td data-label="Airing">{e.air_status ? humanize(e.air_status.toLowerCase()) : <span className="text-faint">–</span>}</td>
                <td data-label="Progress" className="num">
                  {num(e.progress)}
                  {e.episodes > 0 ? ` of ${num(e.episodes)}` : ""}
                </td>
                <td data-label="Read" className="text-xs" title={e.synced_at}>
                  {relative(e.synced_at)}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <div className="px-3">
        <Pagination total={q.data.total} limit={UNMAPPED_PAGE} offset={offset} onChange={setOffset} label="Unmapped entry pages" />
      </div>
    </div>
  );
}

/* ---------- 5. Outbound ---------- */

/** Outbound is not built: the switch is shown off and disabled, with the server's own reason. */
export function AniListOutboundControl({ outbound }: { outbound: AniListOutbound }) {
  return (
    <div className="p-4" data-testid="anilist-outbound">
      <Checkbox label="Write watch progress and status back to AniList" hint={<span data-testid="anilist-outbound-reason">{outbound.reason}</span>} checked={false} disabled readOnly data-available={outbound.available} />
    </div>
  );
}

/* ---------- 6. Related anime ---------- */

/** The mode a one-click monitor takes: the one of the monitor the suggestion came from, or "all" when that one names episodes or wants nothing. */
export function quickMode(s: Pick<AniListSuggestion, "from_mode">): MonitorMode {
  const m = s.from_mode as MonitorMode | undefined;
  return !m || m === "selected" || m === "none" || !(m in MODE) ? "all" : m;
}

function SuggestionRow({ s, onMonitor, onOptions, busy }: { s: AniListSuggestion; onMonitor: () => void; onOptions: () => void; busy: boolean }) {
  const aids = s.aids ?? [];
  const relation = s.relation === "SEQUEL" ? "sequel" : s.relation === "PREQUEL" ? "prequel" : humanize(s.relation.toLowerCase()).toLowerCase();
  const name = s.title || `AniList ${s.anilist_id}`;
  const what = MODE[quickMode(s)].name.toLowerCase();
  const from = s.from_title || `AniDB ${s.from_aid}`;
  const facts = [s.format, s.start_date ? `starts ${s.start_date}` : "", s.episodes > 0 ? `${num(s.episodes)} episodes` : ""].filter(Boolean);
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-2.5 text-sm" data-testid="anilist-suggestion" data-monitorable={s.monitorable}>
      <div className="min-w-0 flex-1 basis-64">
        <p className="flex flex-wrap items-center gap-2">
          <AniListLink id={s.anilist_id} title={s.title} />
          <Badge tone="accent">
            {relation}
            {s.direct ? "" : " · via another entry"}
          </Badge>
          {s.air_status ? <StateBadge value={s.air_status.toLowerCase()} /> : null}
          {s.owned_elsewhere ? <OwnedBadge owned={s.owned_elsewhere} /> : null}
          {s.pending ? <Badge title="Kura has not fetched its AniList record yet">not fetched yet</Badge> : null}
          {!s.pending && aids.length === 0 ? <Badge tone="warn">not in the mapping datasets</Badge> : null}
        </p>
        <p className="mt-0.5 text-xs text-faint tnum">
          {facts.join(" · ")}
          {aids.length > 0 ? `${facts.length > 0 ? " · " : ""}AniDB ${aids.join(", ")}` : ""}
        </p>
      </div>
      {s.monitorable ? (
        <div className="flex flex-wrap gap-2">
          {s.from_profile_id ? (
            <Button size="sm" variant="primary" busy={busy} onClick={onMonitor} aria-label={`Monitor ${name} with ${what} like ${from}`} title={`Monitor with ${what} like ${from}: same quality profile, one request, no further question.`}>
              Monitor
            </Button>
          ) : null}
          <Button size="sm" variant={s.from_profile_id ? "secondary" : "primary"} onClick={onOptions} aria-label={`Options for monitoring ${name}`} title="Choose another quality profile or mode">
            Options…
          </Button>
        </div>
      ) : null}
    </li>
  );
}

export function AniListSuggestionList({ profiles }: { profiles: QualityProfile[] }) {
  const client = useQueryClient();
  const q = useQuery(anilistSuggestionsQuery);
  const [monitoring, setMonitoring] = useState<AniListSuggestion | null>(null);
  // One click: a monitor per AniDB ID, with the profile and mode of the monitor the suggestion came from.
  const quick = useMutation({
    mutationFn: async (s: AniListSuggestion) => {
      const body = { profile_id: s.from_profile_id, mode: quickMode(s) };
      const results = await Promise.allSettled((s.aids ?? []).map((aid) => api.post<Monitor>("/monitors", { body: { aid, ...body } })));
      return { s, results };
    },
    onSuccess: ({ s, results }) => {
      const name = s.title || `AniList ${s.anilist_id}`;
      const failed = results.filter((r): r is PromiseRejectedResult => r.status === "rejected").map((r) => r.reason as unknown);
      const already = failed.filter((e) => e instanceof ApiError && e.code === "already_monitored");
      const errors = failed.filter((e) => !already.includes(e));
      const made = results.length - failed.length;
      const parts = [made > 0 ? `${num(made)} ${made === 1 ? "monitor" : "monitors"} created (${MODE[quickMode(s)].name.toLowerCase()})` : "", already.length > 0 ? `${num(already.length)} already monitored` : ""].filter(Boolean).join(" · ");
      if (errors.length > 0) toast.error(`${name} was not monitored${results.length > 1 ? ` (${num(errors.length)} of ${num(results.length)} failed)` : ""}`, errors[0]);
      else toast.ok(made > 0 ? `Monitoring ${name}` : `${name} is already monitored`, parts || undefined);
      void client.invalidateQueries({ queryKey: qk.anilist });
      void client.invalidateQueries({ queryKey: qk.monitors });
    },
  });
  if (q.isPending) return <Skeleton className="m-4 h-20" />;
  if (q.isError) {
    return (
      <div className="p-4">
        <ErrorState error={q.error} retry={() => void q.refetch()} title="The related anime could not be loaded" />
      </div>
    );
  }
  const groups = new Map<number, { title: string; items: AniListSuggestion[] }>();
  for (const s of q.data.items) {
    const g = groups.get(s.from_aid);
    if (g) g.items.push(s);
    else groups.set(s.from_aid, { title: s.from_title, items: [s] });
  }
  const aids = monitoring?.aids ?? [];
  return (
    <div data-testid="anilist-suggestions">
      {q.data.items.length === 0 ? (
        <p className="p-4 text-sm text-muted">No sequel or prequel of a monitored anime is missing from Kura, as far as the stored AniList records say.</p>
      ) : (
        [...groups.entries()].map(([fromAid, g]) => (
          <section key={fromAid} aria-label={`Related to ${g.title || `AniDB ${fromAid}`}`} data-testid="anilist-suggestion-group">
            <h4 className="border-b border-line bg-raised px-4 py-1.5 text-xs font-medium text-muted">
              Related to <span className="text-fg">{g.title || `AniDB ${fromAid}`}</span> <span className="text-faint tnum">· AniDB {fromAid}</span>
            </h4>
            <ul className="divide-y divide-line">
              {g.items.map((s) => (
                <SuggestionRow key={s.anilist_id} s={s} busy={quick.isPending && quick.variables?.anilist_id === s.anilist_id} onMonitor={() => quick.mutate(s)} onOptions={() => setMonitoring(s)} />
              ))}
            </ul>
          </section>
        ))
      )}
      <p className="border-t border-line px-4 py-2.5 text-xs text-faint" data-testid="anilist-auto-sequels">
        {q.data.auto_monitor_sequels
          ? "“Monitor sequels automatically” (anilist.auto_monitor_sequels) is on: the sync may create a monitor for a sequel listed here."
          : "Nothing here is monitored automatically. That happens only when “Monitor sequels automatically” (anilist.auto_monitor_sequels) is switched on below."}
      </p>
      <Dialog open={monitoring !== null} onClose={() => setMonitoring(null)} title={`Monitor ${monitoring?.title ?? ""}`} description={aids.length > 1 ? "AniList's entry stands for more than one AniDB anime; each gets its own monitor." : undefined}>
        {monitoring === null ? null : profiles.length === 0 ? (
          <p className="text-sm text-muted">A monitor needs a quality profile, and none exists yet. Create one under Settings → Quality profiles.</p>
        ) : (
          <div className="flex flex-col gap-4">
            {aids.map((aid) => (
              <div key={aid} className="flex flex-col gap-2">
                {aids.length > 1 ? <p className="text-xs text-faint tnum">AniDB {aid}</p> : null}
                <MonitorForm
                  aid={aid}
                  profiles={profiles}
                  onSaved={() => {
                    void client.invalidateQueries({ queryKey: qk.anilist });
                    if (aids.length === 1) setMonitoring(null);
                  }}
                />
              </div>
            ))}
          </div>
        )}
      </Dialog>
    </div>
  );
}

/* ---------- The screen ---------- */

const TEXT: Record<string, SettingText> = {
  "anilist.sync_interval_hours": { title: "Hours between syncs" },
  "anilist.auto_monitor_sequels": { title: "Monitor sequels automatically" },
};
const TYPED = Object.keys(TEXT);

/** Settings → AniList: the account, what its lists do in Kura, the sync, and related anime. */
export function AniListScreen({ outcome, onOutcomeSeen }: { outcome?: Outcome | undefined; onOutcomeSeen?: (() => void) | undefined }) {
  const q = useQuery(anilistSettingsQuery);
  const profiles = useQuery(profilesQuery);
  const typed = useQuery(settingsQuery);
  // The outcome is taken from the address once, shown, and the address is cleaned.
  const [shown, setShown] = useState<Outcome | null>(outcome ?? null);
  useEffect(() => {
    if (outcome) onOutcomeSeen?.();
  }, [outcome, onOutcomeSeen]);
  const list = profiles.data?.items ?? [];
  const names = typed.data ? TYPED.filter((n) => n in typed.data.settings) : [];
  return (
    <div className="flex flex-col gap-4" data-testid="anilist-settings">
      {shown ? <OutcomeBanner outcome={shown} onDismiss={() => setShown(null)} /> : null}
      {q.isPending ? (
        <Loading />
      ) : q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} title="The AniList settings could not be loaded" />
      ) : (
        <>
          <Card>
            <CardHeader title="Connection" description="Kura uses an API client of your own at AniList to read the account's lists." />
            <AniListConnection key={`${q.data.client_id}:${q.data.client_secret_set}`} settings={q.data} />
          </Card>
          <Card>
            <CardHeader title="Inbound: lists and rules" description="What an entry on a list of the account does in Kura." />
            {profiles.isPending ? (
              <Loading />
            ) : profiles.isLoadingError ? (
              <ErrorState error={profiles.error} retry={() => void profiles.refetch()} title="The quality profiles could not be loaded" />
            ) : (
              <AniListInbound key={JSON.stringify(q.data.lists.map((l) => [l.key, l.rule]))} settings={q.data} profiles={list} />
            )}
          </Card>
          <Card>
            <CardHeader title="Sync" description="A dry run reads the lists and shows what a sync would do. A sync does it." />
            <AniListSync settings={q.data} />
            {names.length > 0 && typed.data ? (
              <div className="border-t border-line p-4">
                <SettingsForm data={typed.data} names={names} label="AniList sync settings" text={TEXT} />
              </div>
            ) : null}
          </Card>
          <Card>
            <CardHeader title="Unmapped entries" description="Entries of the account that the mapping datasets give no AniDB ID for. Kura can do nothing with them." />
            <AniListUnmapped />
          </Card>
          <Card>
            <CardHeader title="Outbound" description="Writing to the AniList account." />
            <AniListOutboundControl outbound={q.data.outbound} />
          </Card>
          <Card>
            <CardHeader title="Related anime" description="Sequels and prequels of monitored anime that Kura neither holds nor monitors, from stored AniList records." />
            {profiles.isPending ? (
              <Loading />
            ) : profiles.isLoadingError ? (
              <ErrorState error={profiles.error} retry={() => void profiles.refetch()} title="The quality profiles could not be loaded" />
            ) : (
              <AniListSuggestionList profiles={list} />
            )}
          </Card>
        </>
      )}
    </div>
  );
}
