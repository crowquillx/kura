import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { type ReactNode, useState } from "react";
import { api, ApiError } from "../api/client";
import { acquisitionsQuery, backendsQuery, blocklistQuery, qk, rssQuery } from "../api/queries";
import type { Acquisition, AcquisitionDetail, AcquisitionState, BlocklistEntry, Enqueued, Transition, TriedCandidate } from "../api/types";
import { ACQUISITION_STATES } from "../api/types";
import { bytes, clock, cx, dateTime, episodeText, humanize, num, relative } from "../lib/format";
import { Dialog } from "../ui/Dialog";
import { IconPlus } from "../ui/icons";
import { Pagination } from "../ui/Pagination";
import { Badge, Button, Card, CardHeader, EmptyState, ErrorState, Field, Input, Loading, Select, StateBadge } from "../ui/primitives";
import { toast } from "../ui/Toast";

export const STATE_HELP: Record<AcquisitionState, string> = {
  pending: "Recorded. Nothing sent yet.",
  searching: "Choosing the next candidate release and a backend.",
  submitted: "A backend accepted it.",
  processing: "The backend is downloading or post-processing.",
  not_cached: "The debrid cache does not hold the candidate. The next one is tried.",
  available: "Complete and readable.",
  failed: "Gave up. It can be retried.",
  temporarily_unavailable: "A file was missing once on a healthy mount.",
  mount_unavailable: "The mount is not healthy. This says nothing about the files.",
  auth_failure: "The backend refused the credential. It resumes when the backend answers again.",
  permanently_removed: "A file was missing in two checks on a healthy mount. The episodes are wanted again. Kura keeps looking for the files and makes it available again if they come back.",
  replacement_pending: "A better release for one of its episodes is on its way.",
  retired: "Replaced and no longer referred to, or removed by a person. The history says which.",
};

/** The lifecycle state as a badge. Every state has its own tone and a sentence on hover. */
export function AcquisitionStateBadge({ state }: { state: string }) {
  return (
    <span title={STATE_HELP[state as AcquisitionState]} data-state={state} data-testid="acquisition-state" className="inline-flex">
      <StateBadge value={state} />
    </span>
  );
}

function detailPairs(detail: Record<string, unknown> | null): [string, string][] {
  if (!detail) return [];
  return Object.entries(detail)
    .filter(([, v]) => v !== "" && v !== null && v !== undefined && v !== false)
    .map(([k, v]) => [k.replace(/_/g, " "), typeof v === "object" ? JSON.stringify(v) : String(v)]);
}

const DOT: Record<string, string> = { available: "bg-ok", failed: "bg-danger", permanently_removed: "bg-danger", auth_failure: "bg-danger", not_cached: "bg-warn", mount_unavailable: "bg-warn", temporarily_unavailable: "bg-warn", retired: "bg-faint" };

/**
 * The append-only transition history, oldest first: one entry per state
 * change with its cause and what the engine recorded about it.
 */
export function Timeline({ history }: { history: Transition[] }) {
  if (history.length === 0) return <p className="p-4 text-sm text-muted">No transition is recorded.</p>;
  const rows = [...history].sort((a, b) => a.id - b.id);
  return (
    <ol className="flex flex-col px-4 py-3" aria-label="Transitions, oldest first" data-testid="acquisition-timeline">
      {rows.map((h, i) => {
        const pairs = detailPairs(h.detail);
        return (
          <li key={h.id} className="grid grid-cols-[1rem_minmax(0,1fr)] gap-x-3" data-to={h.to} data-cause={h.cause}>
            <div className="flex flex-col items-center" aria-hidden="true">
              <span className={cx("mt-1.5 size-2.5 shrink-0 rounded-full", DOT[h.to] ?? "bg-accent")} />
              {i < rows.length - 1 ? <span className="w-px flex-1 bg-line-strong" /> : null}
            </div>
            <div className={cx("min-w-0", i < rows.length - 1 ? "pb-4" : "")}>
              <p className="flex flex-wrap items-center gap-x-2 gap-y-1 text-sm">
                {h.from ? (
                  <>
                    <StateBadge value={h.from} />
                    <span aria-hidden="true" className="text-faint">
                      →
                    </span>
                    <span className="sr-only">to</span>
                  </>
                ) : null}
                <StateBadge value={h.to} />
                <span className="font-medium">{humanize(h.cause || "no cause recorded")}</span>
                <time dateTime={h.ts} title={dateTime(h.ts)} className="ml-auto text-xs text-faint tnum">
                  {clock(h.ts)} · {relative(h.ts)}
                </time>
              </p>
              {pairs.length > 0 ? (
                <dl className="mt-1 flex flex-col gap-0.5 text-xs">
                  {pairs.map(([k, v]) => (
                    <div key={k} className="flex gap-2">
                      <dt className="shrink-0 text-faint">{k}</dt>
                      <dd className="min-w-0 text-muted wrap-anywhere">{v}</dd>
                    </div>
                  ))}
                </dl>
              ) : null}
            </div>
          </li>
        );
      })}
    </ol>
  );
}

export type CandidateStatus = "not_cached" | "rejected" | "submitted" | "skipped" | "current" | "untried";

const KNOWN: readonly string[] = ["not_cached", "rejected", "submitted", "skipped"];

/**
 * What became of a candidate, as the API stores it with the acquisition
 * (`outcome`). A candidate without an outcome has not been reached yet,
 * unless it is the current one.
 */
export function candidateStatus(c: Pick<TriedCandidate, "outcome" | "current">): CandidateStatus {
  const state = c.outcome?.state;
  if (state && KNOWN.includes(state)) return state as CandidateStatus;
  return c.current ? "current" : "untried";
}

const STATUS: Record<CandidateStatus, { text: string; tone: "warn" | "accent" | "neutral" | "danger" | "ok" }> = {
  not_cached: { text: "not cached", tone: "warn" },
  rejected: { text: "rejected", tone: "danger" },
  submitted: { text: "submitted", tone: "ok" },
  skipped: { text: "passed over", tone: "neutral" },
  current: { text: "current", tone: "accent" },
  untried: { text: "not tried", tone: "neutral" },
};

/** The releases this acquisition could use, in the order they are tried, each with the outcome the server recorded. */
export function CandidatesTried({ acquisition }: { acquisition: AcquisitionDetail }) {
  if (acquisition.candidates.length === 0) return <p className="p-4 text-sm text-muted">No candidate release is recorded: Kura found this one in a manual directory.</p>;
  return (
    <ol className="divide-y divide-line" data-testid="candidates-tried">
      {acquisition.candidates.map((c: TriedCandidate) => {
        const status = candidateStatus(c);
        const d = STATUS[status];
        return (
          <li key={c.index} className="flex flex-col gap-1 px-4 py-2.5" data-outcome={status} data-current={c.current || undefined}>
            <p className="flex flex-wrap items-center gap-x-2 gap-y-1">
              <span className="text-xs text-faint tnum">{c.index + 1}</span>
              <Badge tone={d.tone}>{d.text}</Badge>
              {c.current && status !== "current" ? <Badge tone="accent">current</Badge> : null}
              {c.seadex ? <Badge tone="ok">SeaDex {c.seadex}</Badge> : null}
              {c.decision && !c.decision.accepted ? <Badge tone="danger">rejected by the profile</Badge> : null}
              <span className="ml-auto text-xs text-muted tnum">
                score {num(c.score)} · {bytes(c.size)}
              </span>
            </p>
            <p className="font-mono text-xs wrap-anywhere">{c.title}</p>
            <p className="text-xs text-faint wrap-anywhere">
              {c.indexer || "unknown indexer"} · {c.protocol}
              {(c.coverage ?? []).length > 0 ? <> · episodes <span className="tnum">{episodeText(c.coverage ?? [])}</span></> : null}
            </p>
            {c.outcome ? (
              <p className="text-xs text-muted wrap-anywhere" data-testid="candidate-outcome">
                {c.outcome.reason ? humanize(c.outcome.reason) : d.text}
                {c.outcome.at ? (
                  <time dateTime={c.outcome.at} title={dateTime(c.outcome.at)} className="text-faint">
                    {" "}
                    · {relative(c.outcome.at)}
                  </time>
                ) : null}
              </p>
            ) : null}
          </li>
        );
      })}
    </ol>
  );
}

/** Adopts a directory of a manual backend as an acquisition of one anime (POST /acquisitions). */
export function ManualAcquisitionDialog({ onClose, onCreated }: { onClose: () => void; onCreated: (id: number) => void }) {
  const client = useQueryClient();
  const backends = useQuery(backendsQuery);
  const manual = (backends.data?.items ?? []).filter((b) => b.kind === "manual");
  const [backendId, setBackendId] = useState("");
  const [directory, setDirectory] = useState("");
  const [aid, setAid] = useState("");
  const chosen = manual.find((b) => String(b.id) === (backendId || String(manual[0]?.id ?? "")));
  const create = useMutation({
    mutationFn: () => api.post<{ acquisition_id: number }>("/acquisitions", { body: { backend_id: chosen?.id ?? 0, directory: directory.trim(), aid: Number(aid) } }),
    onSuccess: (r) => {
      toast.ok("Directory adopted", `Acquisition ${r.acquisition_id}`);
      void client.invalidateQueries({ queryKey: qk.acquisitions });
      onCreated(r.acquisition_id);
    },
  });
  const fields = create.error instanceof ApiError ? create.error.fields : {};
  const refused = create.error instanceof ApiError && create.error.code === "not_importable" ? create.error.message : undefined;
  const other = create.error && !refused && Object.keys(fields).length === 0 ? create.error : null;
  return (
    <Dialog open onClose={onClose} title="Add from a manual directory" description="For files you put in place yourself. Kura imports the directory as one acquisition of one anime and identifies its files like any others; it downloads nothing.">
      {backends.isPending ? (
        <Loading />
      ) : manual.length === 0 ? (
        <EmptyState
          title="No manual backend"
          action={
            <Link to="/settings/$section" params={{ section: "backends" }} className="text-accent underline underline-offset-2">
              Add a backend of kind “manual”
            </Link>
          }
        >
          A manual backend names the folder Kura may import from. None is defined.
        </EmptyState>
      ) : (
        <form
          className="flex flex-col gap-3"
          aria-label="Manual acquisition"
          onSubmit={(e) => {
            e.preventDefault();
            create.mutate();
          }}
        >
          <Field label="Manual backend" hint={chosen ? <>Its folder: <code>{chosen.download_dir}</code></> : undefined} error={fields.backend_id}>
            {(a) => (
              <Select {...a} value={backendId || String(manual[0]?.id ?? "")} onChange={(e) => setBackendId(e.target.value)}>
                {manual.map((b) => (
                  <option key={b.id} value={b.id}>
                    {b.name}
                  </option>
                ))}
              </Select>
            )}
          </Field>
          <Field label="Directory" hint="A directory inside the backend's folder, relative to it. No “..”." error={fields.directory ?? refused}>
            {(a) => <Input {...a} value={directory} onChange={(e) => setDirectory(e.target.value)} required placeholder="Show Name S01 [Group]" className="font-mono" data-autofocus="" />}
          </Field>
          <Field label="AniDB anime ID" hint="The anime every file in the directory belongs to." error={fields.aid}>
            {(a) => <Input {...a} value={aid} onChange={(e) => setAid(e.target.value)} required inputMode="numeric" pattern="[1-9][0-9]*" className="max-w-40 tnum" />}
          </Field>
          {other ? <ErrorState error={other} title="The directory was not adopted" /> : null}
          <div className="flex justify-end gap-2">
            <Button variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" variant="primary" busy={create.isPending} disabled={directory.trim() === "" || !/^[1-9]\d*$/.test(aid)}>
              Add acquisition
            </Button>
          </div>
        </form>
      )}
    </Dialog>
  );
}

const ACQ_PAGE = 50;

/** Activity → Acquisitions: every release Kura is getting or has got. Kept current by the event stream. */
export function AcquisitionList({ state, onState, status }: { state: AcquisitionState | undefined; onState: (s: AcquisitionState | undefined) => void; status?: ReactNode }) {
  const [offset, setOffset] = useState(0);
  const [adding, setAdding] = useState(false);
  const navigate = useNavigate();
  const q = useQuery(acquisitionsQuery({ state, limit: ACQ_PAGE, offset }));
  const backends = useQuery(backendsQuery);
  const backendName = (id: number | null) => (id === null ? "–" : (backends.data?.items.find((b) => b.id === id)?.name ?? `backend ${id}`));
  const by = q.data?.by_state ?? {};
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-3">
        <Select
          aria-label="Acquisition state"
          className="w-auto"
          value={state ?? ""}
          onChange={(e) => {
            setOffset(0);
            onState((ACQUISITION_STATES as readonly string[]).includes(e.target.value) ? (e.target.value as AcquisitionState) : undefined);
          }}
        >
          <option value="">All states</option>
          {ACQUISITION_STATES.map((s) => (
            <option key={s} value={s}>
              {humanize(s)}
              {by[s] ? ` (${by[s]})` : ""}
            </option>
          ))}
        </Select>
        {status}
        {q.data ? <span className="text-sm text-muted tnum">{num(q.data.total)} acquisitions</span> : null}
        <Button icon={<IconPlus />} className="ml-auto" onClick={() => setAdding(true)}>
          Add from a manual directory
        </Button>
      </div>
      {adding ? (
        <ManualAcquisitionDialog
          onClose={() => setAdding(false)}
          onCreated={(id) => {
            setAdding(false);
            void navigate({ to: "/acquisitions/$id", params: { id: String(id) } });
          }}
        />
      ) : null}
      {q.isPending ? (
        <Loading />
      ) : q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      ) : q.data.items.length === 0 ? (
        <Card>
          <EmptyState title="No acquisitions">{state ? "No acquisition is in this state." : "A release Kura grabs, from a monitor, from RSS or from an interactive search, appears here with its whole history."}</EmptyState>
        </Card>
      ) : (
        <Card>
          <table className="rtable" data-testid="acquisitions-table">
            <thead>
              <tr>
                <th className="num">ID</th>
                <th>Release</th>
                <th>Anime · episodes</th>
                <th>State</th>
                <th>Backend</th>
                <th>Age</th>
              </tr>
            </thead>
            <tbody>
              {q.data.items.map((a: Acquisition) => (
                <tr key={a.id} data-testid="acquisition-row" data-state={a.state}>
                  <td data-label="ID" className="num text-muted">
                    {a.id}
                  </td>
                  <td data-label="Release">
                    <div className="min-w-0">
                    <Link to="/acquisitions/$id" params={{ id: String(a.id) }} className="font-mono text-xs text-accent underline decoration-accent/40 underline-offset-2 wrap-anywhere hover:decoration-accent">
                      {a.title || `acquisition ${a.id}`}
                    </Link>
                    {a.last_error ? <span className="mt-0.5 block text-xs text-danger wrap-anywhere">{a.last_error}</span> : null}
                    </div>
                  </td>
                  <td data-label="Anime">
                    <div className="min-w-0">
                    {a.anime_title || `AniDB ${a.aid}`}
                    <span className="block text-xs text-muted tnum">{a.episodes.length > 0 ? `ep ${episodeText(a.episodes)}` : "no episode claimed"}</span>
                    </div>
                  </td>
                  <td data-label="State">
                    <div className="min-w-0">
                    <AcquisitionStateBadge state={a.state} />
                    {a.candidates_total > 1 ? (
                      <span className="mt-0.5 block text-xs text-faint tnum">
                        candidate {Math.min(a.candidate_index + 1, a.candidates_total)} of {a.candidates_total}
                      </span>
                    ) : null}
                    </div>
                  </td>
                  <td data-label="Backend">{backendName(a.backend_id)}</td>
                  <td data-label="Age" title={dateTime(a.created_at)} className="whitespace-nowrap">
                    {relative(a.created_at).replace(" ago", "")}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </Card>
      )}
      {q.data ? <Pagination total={q.data.total} limit={ACQ_PAGE} offset={offset} onChange={setOffset} label="Acquisition pages" /> : null}
    </div>
  );
}

const BLOCK_PAGE = 50;

/** Activity → Blocklist: releases Kura will not take, each with its reason and expiry. */
export function Blocklist() {
  const client = useQueryClient();
  const [offset, setOffset] = useState(0);
  const q = useQuery(blocklistQuery(BLOCK_PAGE, offset));
  const remove = useMutation({
    mutationFn: (b: BlocklistEntry) => api.delete("/blocklist/{id}", { params: { id: b.id } }),
    onSuccess: (_r, b) => {
      toast.ok("Removed from the blocklist", b.title);
      void client.invalidateQueries({ queryKey: qk.blocklist });
    },
    onError: (e) => toast.error("The entry was not removed", e),
  });
  if (q.isPending) return <Loading />;
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  if (q.data.items.length === 0)
    return (
      <Card>
        <EmptyState title="The blocklist is empty">A release goes here after a cache miss or a backend failure, for a set time, or for good when a person blocks it.</EmptyState>
      </Card>
    );
  return (
    <div className="flex flex-col gap-3">
      <Card>
        <table className="rtable" data-testid="blocklist-table">
          <thead>
            <tr>
              <th>Release</th>
              <th>Reason</th>
              <th>Added</th>
              <th>Expires</th>
              <th>
                <span className="sr-only">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {q.data.items.map((b) => (
              <tr key={b.id} data-testid="blocklist-row">
                <td data-label="Release">
                  <div className="min-w-0">
                  <span className="font-mono text-xs wrap-anywhere">{b.title || b.key}</span>
                  {b.acquisition_id !== null ? (
                    <Link to="/acquisitions/$id" params={{ id: String(b.acquisition_id) }} className="mt-0.5 block text-xs text-accent underline underline-offset-2">
                      acquisition {b.acquisition_id}
                    </Link>
                  ) : null}
                  </div>
                </td>
                <td data-label="Reason">
                  <div className="min-w-0">
                  <Badge tone={b.reason === "manual" ? "accent" : "warn"}>{b.reason.replace(/_/g, " ")}</Badge>
                  {b.detail ? <span className="mt-0.5 block text-xs text-muted wrap-anywhere">{b.detail}</span> : null}
                  </div>
                </td>
                <td data-label="Added" title={dateTime(b.created_at)} className="whitespace-nowrap">
                  {relative(b.created_at)}
                </td>
                <td data-label="Expires">
                  <div className="min-w-0">
                  {b.expires_at ? <span title={dateTime(b.expires_at)}>{dateTime(b.expires_at)}</span> : "never"}
                  {!b.active ? <Badge className="ml-2">expired</Badge> : null}
                  </div>
                </td>
                <td data-label="">
                  <div className="flex justify-end">
                    <Button size="sm" busy={remove.isPending && remove.variables?.id === b.id} onClick={() => remove.mutate(b)} aria-label={`Remove ${b.title || b.key} from the blocklist`}>
                      Remove
                    </Button>
                  </div>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </Card>
      <Pagination total={q.data.total} limit={BLOCK_PAGE} offset={offset} onChange={setOffset} label="Blocklist pages" />
    </div>
  );
}

/** Activity → RSS: when each indexer's feed was last read and what came of it. */
export function RssStatusView() {
  const client = useQueryClient();
  const q = useQuery(rssQuery);
  const sync = useMutation({
    mutationFn: () => api.post<Enqueued>("/rss/sync"),
    onSuccess: (r) => {
      toast.ok(r.created ? "RSS sync queued" : "An RSS sync is already queued", `Job ${r.job_id}`);
      void client.invalidateQueries({ queryKey: qk.rss });
      void client.invalidateQueries({ queryKey: qk.jobs });
    },
    onError: (e) => toast.error("The sync could not be queued", e),
  });
  if (q.isPending) return <Loading />;
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  const d = q.data;
  const job = d.last_job;
  return (
    <Card data-testid="rss-status">
      <CardHeader
        title="RSS sync"
        description={d.interval_minutes > 0 ? `Every ${d.interval_minutes} minutes Kura reads each indexer's feed and judges the new releases against every monitor.` : "The scheduled sync is off (rss.interval_minutes is 0). A sync can still be run by hand."}
        actions={
          <Button variant="primary" busy={sync.isPending} onClick={() => sync.mutate()}>
            Sync now
          </Button>
        }
      />
      <p className="flex flex-wrap items-center gap-2 border-b border-line px-4 py-2.5 text-sm" data-testid="rss-last-job">
        {job ? (
          <>
            <span className="text-faint">Last sync</span> job <span className="tnum">{job.id}</span> <StateBadge value={job.state} />
            <span className="text-muted">{job.finished_at ? `finished ${relative(job.finished_at)}` : `queued ${relative(job.created_at)}`}</span>
            {job.last_error ? <span className="basis-full text-xs text-danger wrap-anywhere">{job.last_error}</span> : null}
          </>
        ) : (
          <span className="text-muted">No sync has run yet.</span>
        )}
      </p>
      {d.indexers.length === 0 ? (
        <EmptyState
          title="No indexers"
          action={
            <Link to="/settings/$section" params={{ section: "indexers" }} className="text-accent underline underline-offset-2">
              Add an indexer
            </Link>
          }
        >
          An RSS sync reads the feeds of the indexers, and none is defined.
        </EmptyState>
      ) : (
        <table className="rtable">
          <thead>
            <tr>
              <th>Indexer</th>
              <th>Feed</th>
              <th>Last read</th>
              <th className="num">Items</th>
              <th className="num">Matched</th>
              <th className="num">Grabbed</th>
            </tr>
          </thead>
          <tbody>
            {d.indexers.map((i) => (
              <tr key={i.indexer_id}>
                <td data-label="Indexer" className="font-medium">
                  {i.name}
                </td>
                <td data-label="Feed">
                  <Badge tone={i.enabled && i.rss ? "ok" : "neutral"}>{!i.enabled ? "indexer disabled" : i.rss ? "read" : "not read"}</Badge>
                </td>
                <td data-label="Last read" title={dateTime(i.last_at)}>
                  <div className="min-w-0">
                  {relative(i.last_at)}
                  {i.last_error ? <span className="mt-0.5 block text-xs text-danger wrap-anywhere">{i.last_error}</span> : null}
                  </div>
                </td>
                <td data-label="Items" className="num">{num(i.last_items)}</td>
                <td data-label="Matched" className="num">{num(i.last_matched)}</td>
                <td data-label="Grabbed" className="num">{num(i.last_grabbed)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </Card>
  );
}
