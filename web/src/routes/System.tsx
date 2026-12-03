import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { type ReactNode, useState } from "react";
import { api } from "../api/client";
import { backendsQuery, dashboardQuery, healthQuery, indexersQuery, mediaServerQuery, qk, systemTasksQuery } from "../api/queries";
import type { BackendTest, Dashboard, IndexerTest, MediaServerTest, SystemTask } from "../api/types";
import { backendKindName, useBackendTest } from "../features/backends";
import { useIndexerTest } from "../features/indexers";
import { bytes, dateTime, num, relative } from "../lib/format";
import { IconCheck, IconPlay, IconX } from "../ui/icons";
import { Badge, Button, Card, CardHeader, EmptyState, ErrorState, Loading, PageHeader, Stat, StateBadge, type Tone } from "../ui/primitives";
import { toast } from "../ui/Toast";

/** "every 15 min", "every 6 h", "every 2 days". */
export function interval(seconds: number): string {
  if (seconds <= 0) return "off";
  const m = Math.round(seconds / 60);
  if (m < 60) return `every ${m} min`;
  const h = Math.round(m / 60);
  if (h < 48 || h % 24 !== 0) return `every ${h} h`;
  return `every ${h / 24} days`;
}

/** "in 12 min", "in 3 h", or "due now" for a time that has come. */
export function until(iso: string, now: number = Date.now()): string {
  const s = Math.round((new Date(iso).getTime() - now) / 1000);
  if (Number.isNaN(s)) return iso;
  if (s < 60) return "due now";
  if (s < 3600) return `in ${Math.round(s / 60)} min`;
  if (s < 86400 * 2) return `in ${Math.round(s / 3600)} h`;
  return `in ${Math.round(s / 86400)} days`;
}

/* ---------- Scheduled tasks ---------- */

function NextRun({ task }: { task: SystemTask }) {
  const state = task.last_job?.state;
  if (state === "queued" || state === "running") return <StateBadge value={state} />;
  if (!task.scheduled) return <span className="text-faint">not scheduled</span>;
  if (!task.next_run_at) return <span className="text-faint">–</span>;
  return <span title={dateTime(task.next_run_at)}>{until(task.next_run_at)}</span>;
}

function TaskRow({ task }: { task: SystemTask }) {
  const client = useQueryClient();
  const run = useMutation({
    mutationFn: () => api.post<{ job_id: number; created: boolean }>("/system/tasks/{key}/run", { params: { key: task.key } }),
    onSuccess: (r) => {
      toast.ok(r.created ? `${task.name}: queued` : `${task.name} is already queued or running`, `Job ${r.job_id}`);
      void client.invalidateQueries({ queryKey: qk.jobs });
    },
    onError: (e) => toast.error(`${task.name} was not queued`, e),
  });
  const last = task.last_job;
  const busy = last?.state === "queued" || last?.state === "running";
  return (
    <tr data-testid="system-task" data-key={task.key}>
      <td data-label="Task">
        <span className="font-medium">{task.name}</span>
        <span className="block max-w-[60ch] text-xs text-muted">{task.description}</span>
        {!task.scheduled && task.off_reason ? <span className="mt-0.5 block max-w-[60ch] text-xs text-faint">{task.off_reason}</span> : null}
      </td>
      <td data-label="Schedule">{task.scheduled ? interval(task.every_seconds) : <Badge>off</Badge>}</td>
      <td data-label="Last run">
        {last ? (
          <span className="flex flex-col gap-0.5">
            <span className="flex flex-wrap items-center gap-1.5">
              <StateBadge value={last.state} />
              <Link to="/activity" search={{ tab: "jobs" }} className="text-xs text-muted underline decoration-line-strong underline-offset-2 hover:text-fg" title={dateTime(last.created_at)}>
                {relative(last.finished_at ?? last.created_at)}
              </Link>
            </span>
            {last.state === "failed" && last.last_error ? <span className="max-w-xs text-xs text-danger wrap-anywhere">{last.last_error}</span> : null}
          </span>
        ) : (
          <span className="text-faint">never</span>
        )}
      </td>
      <td data-label="Next run">
        <NextRun task={task} />
      </td>
      <td data-label="">
        <div className="flex justify-end">
          <Button
            size="sm"
            icon={<IconPlay size={14} />}
            busy={run.isPending}
            disabled={!task.runnable || busy}
            onClick={() => run.mutate()}
            aria-label={`Run ${task.name} now`}
            title={!task.runnable ? "This task does not apply now; see the reason under its name." : busy ? "A run is queued or running." : undefined}
          >
            Run now
          </Button>
        </div>
      </td>
    </tr>
  );
}

export function SystemTasks() {
  const q = useQuery(systemTasksQuery);
  return (
    <Card data-testid="system-tasks">
      <CardHeader
        title="Scheduled tasks"
        description="The work Kura repeats by itself. “Run now” queues a task at once; its next scheduled run then counts from that run. A task that is off says what would turn it on."
      />
      {q.isPending ? (
        <Loading />
      ) : q.isError ? (
        <div className="p-4">
          <ErrorState error={q.error} retry={() => void q.refetch()} />
        </div>
      ) : q.data.items.length === 0 ? (
        <EmptyState title="No tasks">Nothing is scheduled.</EmptyState>
      ) : (
        <table className="rtable">
          <thead>
            <tr>
              <th>Task</th>
              <th>Schedule</th>
              <th>Last run</th>
              <th>Next run</th>
              <th>
                <span className="sr-only">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {/* Scheduled first, each group in the server's order. */}
            {[...q.data.items.filter((t) => t.scheduled), ...q.data.items.filter((t) => !t.scheduled)].map((t) => (
              <TaskRow key={t.key} task={t} />
            ))}
          </tbody>
        </table>
      )}
    </Card>
  );
}

/* ---------- Health ---------- */

function HealthRow({ name, state, tone, detail, action, testId }: { name: string; state: string; tone: Tone; detail?: ReactNode; action?: ReactNode; testId?: string }) {
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-2.5" data-testid={testId}>
      <span className="min-w-32 font-medium">{name}</span>
      <Badge tone={tone}>{state}</Badge>
      <span className="min-w-0 flex-1 basis-48 text-xs text-muted wrap-anywhere">{detail}</span>
      {action}
    </li>
  );
}

function TestOutcome({ ok, detail }: { ok: boolean; detail?: string | undefined }) {
  return (
    <span role="status" className={ok ? "flex items-center gap-1 text-xs text-ok" : "flex items-center gap-1 text-xs text-danger"}>
      {ok ? <IconCheck size={14} /> : <IconX size={14} />}
      {ok ? "answered" : detail || "the test failed"}
    </span>
  );
}

function IndexerHealth() {
  const q = useQuery(indexersQuery);
  const test = useIndexerTest();
  const [results, setResults] = useState<Record<number, IndexerTest>>({});
  if (q.isPending) return <HealthRow name="Indexers" state="…" tone="neutral" />;
  if (q.isError) return <HealthRow name="Indexers" state="unknown" tone="warn" detail="The list could not be read." />;
  if (q.data.items.length === 0)
    return (
      <HealthRow
        name="Indexers"
        state="none"
        tone="warn"
        detail="Without an indexer Kura cannot find new releases."
        action={
          <Link to="/settings/$section" params={{ section: "indexers" }} className="text-xs text-accent underline underline-offset-2">
            Add one
          </Link>
        }
      />
    );
  return (
    <>
      {q.data.items.map((i) => {
        const r = results[i.id];
        const rssFailing = i.rss && i.rss_last_error !== "";
        return (
          <HealthRow
            key={`i${i.id}`}
            testId="health-indexer"
            name={`Indexer: ${i.name}`}
            state={!i.enabled ? "disabled" : rssFailing ? "RSS failing" : "enabled"}
            tone={!i.enabled ? "neutral" : rssFailing ? "warn" : "ok"}
            detail={rssFailing ? `Last RSS sync ${relative(i.rss_last_at)}: ${i.rss_last_error}` : i.rss ? `Last RSS sync ${relative(i.rss_last_at)}` : "RSS off"}
            action={
              <span className="flex items-center gap-2">
                {r ? <TestOutcome ok={r.ok} detail={r.detail || r.code} /> : null}
                <Button size="sm" busy={test.isPending && test.variables === i.id} onClick={() => test.mutate(i.id, { onSuccess: (res) => setResults((x) => ({ ...x, [i.id]: res })) })}>
                  Test
                </Button>
              </span>
            }
          />
        );
      })}
    </>
  );
}

function BackendHealth() {
  const q = useQuery(backendsQuery);
  const test = useBackendTest();
  const [results, setResults] = useState<Record<number, BackendTest>>({});
  if (q.isPending) return <HealthRow name="Download backends" state="…" tone="neutral" />;
  if (q.isError) return <HealthRow name="Download backends" state="unknown" tone="warn" detail="The list could not be read." />;
  if (q.data.items.length === 0)
    return (
      <HealthRow
        name="Download backends"
        state="none"
        tone="warn"
        detail="Without a backend Kura cannot download what it finds."
        action={
          <Link to="/settings/$section" params={{ section: "backends" }} className="text-xs text-accent underline underline-offset-2">
            Add one
          </Link>
        }
      />
    );
  return (
    <>
      {q.data.items.map((b) => {
        const r = results[b.id];
        return (
          <HealthRow
            key={`b${b.id}`}
            testId="health-backend"
            name={`Backend: ${b.name}`}
            state={b.enabled ? "enabled" : "disabled"}
            tone={b.enabled ? "ok" : "neutral"}
            detail={`${backendKindName(b.kind)}${b.uncached ? " · uncached" : ""}. Kura keeps no running health state for a backend; Test asks it now.`}
            action={
              <span className="flex items-center gap-2">
                {r ? <TestOutcome ok={r.ok} detail={r.detail || r.code} /> : null}
                <Button size="sm" busy={test.isPending && test.variables === b.id} onClick={() => test.mutate(b.id, { onSuccess: (res) => setResults((x) => ({ ...x, [b.id]: res })) })}>
                  Test
                </Button>
              </span>
            }
          />
        );
      })}
    </>
  );
}

function MediaServerHealth() {
  const q = useQuery(mediaServerQuery);
  const test = useMutation({ mutationFn: () => api.post<MediaServerTest>("/settings/media-server/test", {}), onError: (e) => toast.error("The test could not run", e) });
  if (q.isPending) return <HealthRow name="Media server" state="…" tone="neutral" />;
  if (q.isError) return <HealthRow name="Media server" state="unknown" tone="warn" />;
  const on = q.data.enabled;
  return (
    <HealthRow
      testId="health-media-server"
      name="Media server"
      state={on ? "enabled" : "off"}
      tone={on ? "ok" : "neutral"}
      detail={on ? "Kura asks it to rescan the folders a publish changed." : "Optional. Kura publishes the library either way; the media server then finds changes on its own schedule."}
      action={
        on ? (
          <span className="flex items-center gap-2">
            {test.data ? <TestOutcome ok={test.data.ok} detail={test.data.detail || test.data.state} /> : null}
            <Button size="sm" busy={test.isPending} onClick={() => test.mutate()}>
              Test
            </Button>
          </span>
        ) : (
          <Link to="/settings/$section" params={{ section: "media-server" }} className="text-xs text-accent underline underline-offset-2">
            Set up
          </Link>
        )
      }
    />
  );
}

export function SystemHealth({ d }: { d: Dashboard | undefined }) {
  const health = useQuery(healthQuery);
  const h = health.data;
  const anidb = h?.anidb;
  return (
    <Card data-testid="system-health">
      <CardHeader title="Health" description="Every connection Kura depends on, in one place. Tests ask the service now; nothing else here sends a request to it." />
      <ul className="divide-y divide-line">
        <HealthRow name="Database" state={h ? h.db : "…"} tone={h?.db === "ok" ? "ok" : h ? "danger" : "neutral"} />
        <HealthRow
          name="Mapping datasets"
          state={h ? (h.datasets.loaded ? "loaded" : "not loaded") : "…"}
          tone={h?.datasets.loaded ? "ok" : h ? "danger" : "neutral"}
          detail={h?.datasets.loaded ? (h.datasets.sources ?? []).join(", ") : "Nothing can be identified or searched without them."}
          action={
            <Link to="/settings/$section" params={{ section: "datasets" }} className="text-xs text-accent underline underline-offset-2">
              Datasets
            </Link>
          }
        />
        {d?.secrets === "locked" ? <HealthRow name="Stored secrets" state="locked" tone="danger" detail="The key file does not fit the database: keys and passwords cannot be read." /> : null}
        {(d?.storage_roots ?? []).map((r) => (
          <HealthRow
            key={`r${r.id}`}
            testId="health-root"
            name={`Storage: ${r.name}`}
            state={r.health}
            tone={r.healthy ? "ok" : r.health === "unknown" ? "neutral" : "danger"}
            detail={r.reason || `${r.kind} root, ${r.path}`}
          />
        ))}
        {d && d.storage_roots.length === 0 ? (
          <HealthRow
            name="Storage"
            state="none"
            tone="warn"
            detail="No storage root is defined."
            action={
              <Link to="/settings/$section" params={{ section: "storage" }} className="text-xs text-accent underline underline-offset-2">
                Add one
              </Link>
            }
          />
        ) : null}
        <IndexerHealth />
        <BackendHealth />
        <MediaServerHealth />
        {anidb ? (
          <HealthRow
            name="AniDB"
            state={anidb.banned ? "banned" : anidb.state.replace(/_/g, " ")}
            tone={anidb.banned ? "danger" : anidb.state === "backoff" ? "warn" : anidb.state === "ok" ? "ok" : "neutral"}
            detail={anidb.backoff_until ? `Kura waits until ${dateTime(anidb.backoff_until)} before asking again.` : anidb.state === "disabled" || anidb.state === "not_configured" ? "Optional; off until a client is registered." : undefined}
          />
        ) : null}
        {h?.arr && h.arr.synced_profiles > 0 ? (
          <HealthRow
            name="Sonarr profile sync"
            state={h.arr.failing > 0 ? `${h.arr.failing} failing` : "ok"}
            tone={h.arr.failing > 0 ? "warn" : "ok"}
            detail={`${num(h.arr.synced_profiles)} quality ${h.arr.synced_profiles === 1 ? "profile takes" : "profiles take"} their scoring from Sonarr.`}
          />
        ) : null}
      </ul>
    </Card>
  );
}

/* ---------- Remote I/O ---------- */

export function RemoteIo({ io }: { io: Dashboard["io"] }) {
  return (
    <Card data-testid="remote-io">
      <CardHeader title="Remote I/O" description="Filesystem calls Kura made against your storage roots since they were added." />
      <div className="grid grid-cols-3 gap-4 p-4">
        <Stat label="Metadata calls" value={<span data-testid="stat-metadata-calls">{num(io.metadata_calls)}</span>} />
        <Stat label="Content opens" value={<span data-testid="stat-content-opens">{num(io.content_opens)}</span>} tone={io.content_opens === 0 ? "ok" : "danger"} />
        <Stat label="Content bytes read" value={<span data-testid="stat-content-bytes">{bytes(io.content_bytes_read)}</span>} tone={io.content_bytes_read === 0 ? "ok" : "danger"} />
      </div>
      {io.roots.length > 0 ? (
        <div className="border-t border-line">
          <table className="rtable">
            <thead>
              <tr>
                <th>Root</th>
                <th className="num">readdir</th>
                <th className="num">stat</th>
                <th className="num">lstat</th>
                <th className="num">readlink</th>
                <th className="num">Errors</th>
                <th className="num">Timeouts</th>
              </tr>
            </thead>
            <tbody>
              {io.roots.map((r) => (
                <tr key={r.root}>
                  <td data-label="Root" className="font-medium">
                    {r.root}
                  </td>
                  <td data-label="readdir" className="num">{num(r.readdir_calls)}</td>
                  <td data-label="stat" className="num">{num(r.stat_calls)}</td>
                  <td data-label="lstat" className="num">{num(r.lstat_calls)}</td>
                  <td data-label="readlink" className="num">{num(r.readlink_calls)}</td>
                  <td data-label="Errors" className="num">{num(r.errors)}</td>
                  <td data-label="Timeouts" className="num">{num(r.timeouts)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}
      <p className="border-t border-line px-4 py-3 text-xs text-muted">
        The two content counters show that Kura itself opened no media file and read none of its bytes: it works from
        names, sizes and link targets only. They say nothing about your media server, which probes and plays files on
        its own, outside Kura.
      </p>
    </Card>
  );
}

/* ---------- About ---------- */

function About() {
  const h = useQuery(healthQuery).data;
  return (
    <Card data-testid="system-about">
      <CardHeader title="About" />
      <dl className="grid gap-x-6 gap-y-2 p-4 text-sm sm:grid-cols-[auto_minmax(0,1fr)]">
        <dt className="text-muted">Version</dt>
        <dd data-testid="system-version">{h?.version || "–"}</dd>
        <dt className="text-muted">Commit</dt>
        <dd className="font-mono text-xs">{h?.commit || "–"}</dd>
        <dt className="text-muted">Built</dt>
        <dd>{h?.build_date ? dateTime(h.build_date) : "–"}</dd>
        <dt className="text-muted">API</dt>
        <dd>
          <a href="/api/v1/openapi.yaml" className="text-accent underline underline-offset-2">
            OpenAPI description
          </a>{" "}
          <span className="text-muted">· API keys under </span>
          <Link to="/settings/$section" params={{ section: "api-keys" }} className="text-accent underline underline-offset-2">
            Settings
          </Link>
        </dd>
        <dt className="text-muted">Licence</dt>
        <dd>AGPL-3.0-only</dd>
      </dl>
    </Card>
  );
}

export function SystemPage() {
  const dash = useQuery(dashboardQuery);
  return (
    <>
      <PageHeader title="System" description="Scheduled tasks, the health of every connection, and what Kura is." />
      <div className="flex flex-col gap-4">
        <SystemTasks />
        <SystemHealth d={dash.data} />
        {dash.isError ? <ErrorState error={dash.error} retry={() => void dash.refetch()} /> : dash.data ? <RemoteIo io={dash.data.io} /> : <Loading />}
        <About />
      </div>
    </>
  );
}
