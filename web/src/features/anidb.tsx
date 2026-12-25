import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useState } from "react";
import { api, ApiError } from "../api/client";
import { anidbSettingsQuery, anidbStatusQuery, qk } from "../api/queries";
import type { AniDBLimiter, AniDBSettings, AniDBSettingsInput, AniDBStatus, AniDBTestResult, AniDBTestStep } from "../api/types";
import { bytes, cx, dateTime, num, numberError, relative } from "../lib/format";
import { ExternalLink } from "../ui/ExternalLink";
import { IconAlert, IconCheck, IconX } from "../ui/icons";
import { Badge, Button, Card, CardHeader, Checkbox, ErrorState, Field, Input, Loading, Progress, Skeleton, Stat, type Tone } from "../ui/primitives";
import { toast } from "../ui/Toast";

/** Where the operator guidance lives in the repository. */
export const ANIDB_DOC = { path: "docs/anidb.md", href: "https://github.com/crowquillx/kura/blob/main/docs/anidb.md" };

const STATE: Record<AniDBStatus["state"], { text: string; tone: Tone; sentence: string }> = {
  disabled: { text: "disabled", tone: "neutral", sentence: "AniDB is switched off. Nothing leaves Kura for AniDB." },
  not_configured: { text: "not configured", tone: "warn", sentence: "AniDB is switched on, but no registered client is entered. Nothing is sent until one is." },
  ok: { text: "ok", tone: "ok", sentence: "Requests go out within the limits below." },
  backoff: { text: "backing off", tone: "warn", sentence: "At least one channel is waiting before it asks again." },
};

const CHANNEL: Record<AniDBLimiter["channel"], { name: string; unit: string }> = {
  http: { name: "HTTP API", unit: "requests" },
  udp: { name: "UDP API", unit: "packets" },
  images: { name: "Image host", unit: "downloads" },
};

const BACKOFF_KIND: Record<string, string> = {
  banned: "AniDB answered with a ban",
  server: "AniDB reported a server problem",
  timeout: "AniDB did not answer in time",
  auth: "AniDB refused the login",
  client: "AniDB refused the client name or version",
};

function channelUsable(status: AniDBStatus, l: AniDBLimiter): boolean {
  if (!status.enabled) return false;
  return l.channel === "http" ? status.http_configured : l.channel === "udp" ? status.udp_configured : status.images_enabled;
}

/** A back-off that is still in force, or a ban. */
export function activeBackoffs(status: AniDBStatus, now: number = Date.now()): AniDBLimiter[] {
  return [status.http, status.udp, status.images].filter((l) => l.banned || (l.backoff_until !== null && new Date(l.backoff_until).getTime() > now));
}

function ChannelCard({ status, l }: { status: AniDBStatus; l: AniDBLimiter }) {
  const c = CHANNEL[l.channel];
  const usable = channelUsable(status, l);
  const full = l.used_today >= l.daily_budget;
  return (
    <li className="flex min-w-0 flex-col gap-2 rounded-md border border-line p-3" data-testid={`anidb-channel-${l.channel}`} data-banned={l.banned || undefined}>
      <p className="flex flex-wrap items-center gap-2">
        <span className="text-sm font-semibold">{c.name}</span>
        {l.banned ? <Badge tone="danger">banned</Badge> : l.backoff_until ? <Badge tone="warn">backing off</Badge> : usable ? <Badge tone="ok">ready</Badge> : <Badge>not in use</Badge>}
      </p>
      <div>
        <p className="mb-1 flex items-baseline justify-between gap-2 text-xs text-muted tnum">
          <span>
            <span className={cx("text-sm font-medium", full ? "text-warn" : "text-fg")} data-testid={`anidb-used-${l.channel}`}>
              {num(l.used_today)}
            </span>{" "}
            of {num(l.daily_budget)} {c.unit} today
          </span>
          <span className="text-faint">UTC day {l.day}</span>
        </p>
        <Progress value={l.used_today} max={l.daily_budget} label={`${c.name}: budget used today`} tone={full ? "warn" : "accent"} />
        {full ? <p className="mt-1 text-xs text-warn">The daily budget is used up. Jobs end early until the next UTC day.</p> : null}
      </div>
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-xs">
        <dt className="text-faint">Spacing</dt>
        <dd className="tnum">{l.min_interval_seconds} s between requests</dd>
        <dt className="text-faint">Last request</dt>
        <dd title={dateTime(l.last_request_at)}>{relative(l.last_request_at)}</dd>
        <dt className="text-faint">Next allowed</dt>
        <dd>{l.next_allowed_at ? dateTime(l.next_allowed_at) : "now"}</dd>
        {l.backoff_until ? (
          <>
            <dt className="text-faint">Waiting until</dt>
            <dd className="text-warn">{dateTime(l.backoff_until)}</dd>
          </>
        ) : null}
      </dl>
    </li>
  );
}

/**
 * The state of the AniDB limiters: what was used of each budget, what is
 * waiting, and, above everything else, a back-off or a ban. Takes the status
 * as data; reading it sends nothing to AniDB.
 */
export function AniDBStatusPanel({ status }: { status: AniDBStatus }) {
  const s = STATE[status.state] ?? STATE.disabled;
  const stopped = activeBackoffs(status);
  const lookups = Object.entries(status.file_lookups).filter(([k]) => k !== "due");
  return (
    <div data-testid="anidb-status" data-state={status.state} data-banned={status.banned || undefined}>
      {stopped.length > 0 || status.banned ? (
        <div role="alert" className={cx("flex items-start gap-3 border-b p-4", status.banned ? "border-danger/30 bg-danger-soft" : "border-warn/30 bg-warn-soft")} data-testid="anidb-warning">
          <IconAlert size={20} className={cx("mt-0.5 shrink-0", status.banned ? "text-danger" : "text-warn")} />
          <div className="flex min-w-0 flex-col gap-1.5 text-sm">
            <p className={cx("text-base font-semibold", status.banned ? "text-danger" : "text-warn")}>{status.banned ? "AniDB has banned this client" : "Kura is backing off from AniDB"}</p>
            <ul className="flex flex-col gap-1">
              {stopped.map((l) => (
                <li key={l.channel} className="wrap-anywhere">
                  <strong>{CHANNEL[l.channel].name}</strong>: {BACKOFF_KIND[l.backoff_kind ?? ""] ?? "stopped"}
                  {l.backoff_until ? <>; nothing is sent on it until <span className="tnum">{dateTime(l.backoff_until)}</span></> : null}.
                  {l.backoff_reason ? <span className="block text-xs text-muted">AniDB said: {l.backoff_reason}</span> : null}
                </li>
              ))}
            </ul>
            {status.banned ? (
              <p className="text-xs text-muted">
                Kura waits 24 hours by its own choice and has no control to lift the wait early; changing the settings does not lift it either. A ban at AniDB may outlast it, in which case the first request afterwards is answered with a ban again.
              </p>
            ) : (
              <p className="text-xs text-muted">The wait ends by itself. A wrong password or a refused client name is not tried again until the settings change.</p>
            )}
          </div>
        </div>
      ) : null}
      <p className="flex flex-wrap items-center gap-2 border-b border-line px-4 py-2.5 text-sm">
        <Badge tone={status.banned ? "danger" : s.tone}>{status.banned ? "banned" : s.text}</Badge>
        <span className="text-muted">{s.sentence}</span>
      </p>
      <ul className="grid gap-3 p-4 md:grid-cols-3">
        {[status.http, status.udp, status.images].map((l) => (
          <ChannelCard key={l.channel} status={status} l={l} />
        ))}
      </ul>
      <div className="grid grid-cols-2 gap-x-4 gap-y-5 border-t border-line p-4 sm:grid-cols-3 xl:grid-cols-6">
        <Stat label="Queue" value={<span data-testid="anidb-queue">{num(status.queue_length)}</span>} hint="anime and files waiting to be asked about" />
        <Stat label="Metadata stored" value={num(status.metadata.anime)} hint={`${num(status.metadata.due)} due`} />
        <Stat label="File lookups due" value={num(status.file_lookups.due ?? 0)} hint={lookups.length > 0 ? lookups.map(([k, n]) => `${num(n)} ${k.replace(/_/g, " ")}`).join(", ") : "none recorded"} />
        {status.anizip_files ? (
          <Stat
            label="ani.zip file records"
            value={<span className="text-lg">{status.anizip_files.state}</span>}
            tone={status.anizip_files.state === "backoff" ? "warn" : undefined}
            hint={status.anizip_files.enabled ? `asked first; ${num(status.anizip_files.used_today)} of ${num(status.anizip_files.daily_budget)} requests today, ${num(status.anizip_files.lookups.found ?? 0)} found` : "off; file lookups go to AniDB alone"}
          />
        ) : null}
        <Stat label="UDP session" value={<span className="text-lg">{status.udp_session ? "logged in" : "none"}</span>} />
        <Stat label="Cache" value={num(status.cache.entries)} hint={`${bytes(status.cache.bytes)} of stored answers`} />
        <Stat label="Back-offs since start" value={num((status.backoffs ?? []).reduce((n, c) => n + c.n, 0))} tone={(status.backoffs ?? []).length > 0 ? "warn" : undefined} hint={(status.backoffs ?? []).map((c) => `${c.channel} ${c.label} ${c.n}`).join(", ") || "none"} />
      </div>
      <p className="border-t border-line px-4 py-2.5 text-xs text-faint">Reading this status sends nothing to AniDB. The counters under “since start” reset when Kura restarts; the budgets do not.</p>
    </div>
  );
}

function StepLine({ name, step }: { name: string; step: AniDBTestStep }) {
  return (
    <li className="flex flex-wrap items-start gap-x-2 gap-y-0.5" data-outcome={step.outcome}>
      {step.outcome === "ok" ? <IconCheck className="mt-0.5 shrink-0 text-ok" /> : step.outcome === "failed" ? <IconX className="mt-0.5 shrink-0 text-danger" /> : <span aria-hidden="true" className="mt-0.5 w-4 shrink-0 text-center text-faint">–</span>}
      <span className="font-medium">{name}</span>
      <Badge tone={step.outcome === "ok" ? "ok" : step.outcome === "failed" ? "danger" : "neutral"}>{step.outcome}</Badge>
      {step.detail ? <span className="min-w-0 basis-full pl-6 text-xs text-muted wrap-anywhere">{step.detail}</span> : null}
    </li>
  );
}

export function AniDBTestResultView({ result }: { result: AniDBTestResult }) {
  return (
    <div role="status" className="rounded-md border border-line bg-raised p-3 text-sm" data-testid="anidb-test" data-ok={result.ok} data-draft={result.draft || undefined}>
      <p className="mb-2 flex items-center gap-2 font-medium">
        {result.ok ? <IconCheck className="text-ok" /> : <IconX className="text-danger" />}
        {result.ok ? "AniDB answered every step that was tried" : "The test did not pass"}
      </p>
      <ul className="flex flex-col gap-1.5">
        <StepLine name="UDP ping" step={result.udp_ping} />
        <StepLine name="UDP login" step={result.udp_auth} />
        <StepLine name={`HTTP request for anime ${result.http_aid}`} step={result.http} />
      </ul>
      <p className="mt-2 text-xs text-faint">
        {result.draft ? "This test ran with the values in the form, which are not saved. " : ""}A skipped step is a channel that is off or not configured. Every step that ran counted against today's budget.
      </p>
    </div>
  );
}

const NUMBERS = ["http_client_version", "udp_client_version", "http_daily_budget", "udp_daily_budget", "udp_local_port"] as const;

function draftOf(initial: AniDBSettings) {
  return {
    enabled: initial.enabled,
    http_enabled: initial.http_enabled,
    udp_enabled: initial.udp_enabled,
    http_client: initial.http_client,
    http_client_version: initial.http_client_version ? String(initial.http_client_version) : "",
    udp_client: initial.udp_client,
    udp_client_version: initial.udp_client_version ? String(initial.udp_client_version) : "",
    username: initial.username,
    http_daily_budget: String(initial.http_daily_budget),
    udp_daily_budget: String(initial.udp_daily_budget),
    udp_local_port: String(initial.udp_local_port),
    udp_keepalive: initial.udp_keepalive,
    metadata_backfill: initial.metadata_backfill,
    file_lookups: initial.file_lookups,
  };
}

export function AniDBForm({ initial }: { initial: AniDBSettings }) {
  const client = useQueryClient();
  const [d, setD] = useState(() => draftOf(initial));
  const [password, setPassword] = useState("");
  const [clearPassword, setClearPassword] = useState(false);
  const [result, setResult] = useState<AniDBTestResult | null>(null);
  const set = <K extends keyof typeof d>(k: K, v: (typeof d)[K]) => setD((prev) => ({ ...prev, [k]: v }));

  const stored = draftOf(initial);
  /** True when the form differs from what is stored: a test then sends the form as a draft. */
  const dirty = password !== "" || clearPassword || (Object.keys(stored) as (keyof typeof stored)[]).some((k) => d[k] !== stored[k]);

  /** The form as the body of `PUT /settings/anidb`; the test takes the same body as a draft. */
  function input(): AniDBSettingsInput {
    const body: AniDBSettingsInput = {
      enabled: d.enabled,
      http_enabled: d.http_enabled,
      udp_enabled: d.udp_enabled,
      http_client: d.http_client.trim(),
      udp_client: d.udp_client.trim(),
      username: d.username.trim(),
      udp_keepalive: d.udp_keepalive,
      metadata_backfill: d.metadata_backfill,
      file_lookups: d.file_lookups,
    };
    // A number left empty keeps its stored value; one out of range is the server's to refuse.
    for (const k of NUMBERS) if (d[k].trim() !== "") body[k] = Number(d[k]);
    // The password is write-only: an empty value keeps the stored one.
    if (clearPassword) body.clear_password = true;
    else if (password !== "") body.password = password;
    return body;
  }

  const save = useMutation({
    mutationFn: () => api.put<AniDBSettings>("/settings/anidb", { body: input() }),
    onSuccess: (next) => {
      toast.ok("AniDB settings saved");
      setPassword("");
      setClearPassword(false);
      client.setQueryData(anidbSettingsQuery.queryKey, next);
      void client.invalidateQueries({ queryKey: qk.anidb });
      void client.invalidateQueries({ queryKey: qk.health });
    },
  });
  const test = useMutation({
    // A changed form is tested as a draft: overlaid on the stored settings, and nothing is stored.
    mutationFn: () => (dirty ? api.post<AniDBTestResult>("/settings/anidb/test", { body: input() }) : api.post<AniDBTestResult>("/settings/anidb/test")),
    onMutate: () => {
      setResult(null);
      if (save.isError) save.reset();
    },
    onSuccess: (r) => {
      setResult(r);
      client.setQueryData(anidbStatusQuery.queryKey, r.status);
    },
    onError: (e) => {
      // A draft that is not valid is answered field by field; the fields show it.
      if (!(e instanceof ApiError && Object.keys(e.fields).length > 0)) toast.error("The test could not run", e);
    },
  });
  const testFields = test.error instanceof ApiError ? test.error.fields : {};
  const saveFields = save.error instanceof ApiError ? save.error.fields : {};
  const wrong: Record<string, string> = {};
  for (const k of NUMBERS) {
    const problem = numberError(d[k]);
    if (problem) wrong[k] = problem;
  }
  const invalid = Object.keys(wrong).length > 0;
  const fields = { ...(Object.keys(saveFields).length > 0 ? saveFields : testFields), ...wrong };
  const other = save.error && Object.keys(saveFields).length === 0 ? save.error : null;

  function submit(e: FormEvent) {
    e.preventDefault();
    if (test.isError) test.reset();
    save.mutate();
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-5 p-4" aria-label="AniDB settings" inert={save.isPending}>
      <Checkbox
        label="Use AniDB"
        hint="The switch for everything. Off, nothing leaves Kura for AniDB; stored metadata and identifications stay as they are."
        checked={d.enabled}
        onChange={(e) => set("enabled", e.target.checked)}
      />

      <fieldset className="flex flex-col gap-3">
        <legend className="mb-2 text-sm font-semibold">HTTP API: metadata</legend>
        <Checkbox label="Use the HTTP channel" hint="Titles, descriptions, dates, relations and episode lists. Needs no account." checked={d.http_enabled} onChange={(e) => set("http_enabled", e.target.checked)} />
        <div className="grid gap-3 sm:grid-cols-3">
          <Field label="HTTP client name" hint="The client you registered at AniDB for the HTTP API. Lower-case letters and digits." error={fields.http_client}>
            {(a) => <Input {...a} value={d.http_client} onChange={(e) => set("http_client", e.target.value)} autoComplete="off" spellCheck={false} className="font-mono" />}
          </Field>
          <Field label="HTTP client version" hint="As registered, starting at 1." error={fields.http_client_version}>
            {(a) => <Input {...a} value={d.http_client_version} onChange={(e) => set("http_client_version", e.target.value)} inputMode="numeric" className="tnum" />}
          </Field>
          <Field label="HTTP requests per day" hint={`1 to ${initial.limits.http_daily_budget_max}, per UTC day.`} error={fields.http_daily_budget}>
            {(a) => <Input {...a} value={d.http_daily_budget} onChange={(e) => set("http_daily_budget", e.target.value)} inputMode="numeric" className="tnum" />}
          </Field>
        </div>
        <Checkbox label="Fetch metadata for library anime on a schedule" hint="Up to 8 anime every 15 minutes, never-fetched first, within the daily budget." checked={d.metadata_backfill} onChange={(e) => set("metadata_backfill", e.target.checked)} />
      </fieldset>

      <fieldset className="flex flex-col gap-3">
        <legend className="mb-2 text-sm font-semibold">UDP API: file records</legend>
        <Checkbox
          label="Use the UDP channel"
          hint="Looks up the AniDB file record for a hash an external index supplied. Kura never reads the file. Needs an account."
          checked={d.udp_enabled}
          onChange={(e) => set("udp_enabled", e.target.checked)}
        />
        <div className="grid gap-3 sm:grid-cols-3">
          <Field label="UDP client name" hint="Registered separately from the HTTP client." error={fields.udp_client}>
            {(a) => <Input {...a} value={d.udp_client} onChange={(e) => set("udp_client", e.target.value)} autoComplete="off" spellCheck={false} className="font-mono" />}
          </Field>
          <Field label="UDP client version" hint="As registered, starting at 1." error={fields.udp_client_version}>
            {(a) => <Input {...a} value={d.udp_client_version} onChange={(e) => set("udp_client_version", e.target.value)} inputMode="numeric" className="tnum" />}
          </Field>
          <Field label="UDP packets per day" hint={`1 to ${initial.limits.udp_daily_budget_max}, per UTC day.`} error={fields.udp_daily_budget}>
            {(a) => <Input {...a} value={d.udp_daily_budget} onChange={(e) => set("udp_daily_budget", e.target.value)} inputMode="numeric" className="tnum" />}
          </Field>
          <Field label="AniDB user name" error={fields.username}>
            {(a) => <Input {...a} value={d.username} onChange={(e) => set("username", e.target.value)} autoComplete="off" spellCheck={false} />}
          </Field>
          <Field
            label="AniDB password"
            hint={
              <span data-testid="anidb-password-state">
                {clearPassword ? "The stored password will be removed when you save." : initial.password_set ? "A password is stored. Leave empty to keep it." : "No password is stored."}
              </span>
            }
            error={fields.password ?? fields.clear_password}
          >
            {(a) => <Input {...a} type="password" value={password} disabled={clearPassword} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" placeholder={initial.password_set ? "••••••••" : ""} />}
          </Field>
          <Field label="Local UDP port" hint="0 lets the operating system choose." error={fields.udp_local_port}>
            {(a) => <Input {...a} value={d.udp_local_port} onChange={(e) => set("udp_local_port", e.target.value)} inputMode="numeric" className="tnum" />}
          </Field>
        </div>
        {initial.password_set ? (
          <Checkbox
            label="Remove the stored password"
            hint="The password is write-only: it is never shown, only replaced or removed."
            checked={clearPassword}
            onChange={(e) => {
              setClearPassword(e.target.checked);
              if (e.target.checked) setPassword("");
            }}
          />
        ) : null}
        <p className="rounded-md border border-warn/30 bg-warn-soft px-3 py-2 text-xs">
          The user name and password travel to AniDB unencrypted over UDP: Kura does not implement the API's optional encryption. Use a password you use nowhere else.
        </p>
        <Checkbox label="Ask for file records on a schedule" hint="Up to 10 files every 5 minutes. While ani.zip's file-record channel is on (Settings → Metadata), only files ani.zip has no record for are asked about here. A file a person identified by hand is not asked about." checked={d.file_lookups} onChange={(e) => set("file_lookups", e.target.checked)} />
        <Checkbox label="Keep the UDP session alive" hint="A ping on a quiet session, to keep a NAT mapping. Rarely needed." checked={d.udp_keepalive} onChange={(e) => set("udp_keepalive", e.target.checked)} />
      </fieldset>

      {result ? <AniDBTestResultView result={result} /> : null}
      {other ? <ErrorState error={other} title="The settings were not saved" /> : null}

      <div className="flex flex-wrap items-center justify-end gap-2">
        <p className="mr-auto max-w-[60ch] text-xs text-faint">
          {dirty
            ? "The form has unsaved changes: the test runs with these values and stores nothing. An empty password stands for the stored one."
            : "The test uses the saved settings."}{" "}
          One UDP ping, one UDP login and one HTTP request. It takes several seconds, counts against the budgets and is refused during a back-off.
        </p>
        <Button busy={test.isPending} disabled={invalid} onClick={() => test.mutate()} data-testid="anidb-test-button" data-draft={dirty || undefined}>
          {dirty ? "Test these values (not saved)" : "Test saved settings"}
        </Button>
        <Button type="submit" variant="primary" busy={save.isPending} disabled={invalid}>
          Save
        </Button>
      </div>
    </form>
  );
}

/** Settings → AniDB: the operator guidance, the limiter status and the configuration with its test. */
export function AniDBScreen() {
  const settings = useQuery(anidbSettingsQuery);
  const status = useQuery(anidbStatusQuery);
  return (
    <div className="flex flex-col gap-4" data-testid="anidb-settings">
      <Card className="border-accent/30 bg-accent-soft p-4" data-testid="anidb-guidance">
        <h2 className="text-sm font-semibold">Before you turn this on</h2>
        <p className="mt-1.5 max-w-[85ch] text-sm">
          AniDB bans client programs that are not registered or that misbehave, so Kura ships no client name and sends nothing until you have registered an HTTP client and a UDP client of your own at anidb.net and entered them here; never enter
          another program's client name. The UDP channel needs your AniDB account, and its user name and password travel unencrypted, while metadata alone needs only the HTTP client. Kura keeps four seconds between requests and a daily
          budget per channel, and stops a channel for 24 hours when AniDB answers with a ban; none of it has been tested against AniDB yet.
        </p>
        <p className="mt-2 text-sm">
          The full guidance is in the repository at{" "}
          <ExternalLink href={ANIDB_DOC.href}>
            <code>{ANIDB_DOC.path}</code>
          </ExternalLink>
          .
        </p>
      </Card>

      <Card>
        <CardHeader title="Status" description="The limits Kura holds itself to, and what it has used of them." />
        {status.isPending ? (
          <Skeleton className="m-4 h-40" />
        ) : status.isError ? (
          <div className="p-4">
            <ErrorState error={status.error} retry={() => void status.refetch()} title="The AniDB status could not be loaded" />
          </div>
        ) : (
          <AniDBStatusPanel status={status.data} />
        )}
      </Card>

      <Card>
        <CardHeader title="Configuration" description="Both channels stay silent until a registered client is entered. Metadata alone needs only the HTTP client; file lookups alone need only the UDP client and the account." />
        {settings.isPending ? (
          <Loading />
        ) : settings.isError ? (
          <div className="p-4">
            <ErrorState error={settings.error} retry={() => void settings.refetch()} />
          </div>
        ) : (
          <AniDBForm key={JSON.stringify(settings.data)} initial={settings.data} />
        )}
      </Card>
    </div>
  );
}
