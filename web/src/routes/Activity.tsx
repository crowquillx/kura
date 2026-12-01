import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { getRouteApi } from "@tanstack/react-router";
import { useState } from "react";
import { api } from "../api/client";
import { useEventStream } from "../api/events";
import { jobsQuery, qk } from "../api/queries";
import type { AcquisitionState, EventRow, Job, JobState, Page } from "../api/types";
import { ACQUISITION_STATES } from "../api/types";
import { AcquisitionList, Blocklist, RssStatusView } from "../features/acquisitions";
import { EventList, mergeEvents } from "../features/EventList";
import { dateTime, humanize, num, relative } from "../lib/format";
import type { ActivityTab } from "../router";
import { Pagination } from "../ui/Pagination";
import { Button, Card, EmptyState, ErrorState, Input, Loading, PageHeader, Select, StateBadge } from "../ui/primitives";
import { Tabs } from "../ui/Tabs";
import { toast } from "../ui/Toast";
import { ConnectionState } from "./AppShell";

const route = getRouteApi("/app/activity");
const JOB_STATES: JobState[] = ["queued", "running", "succeeded", "failed", "cancelled"];
const JOBS_PAGE = 50;
const EVENTS_PAGE = 100;

function JobRow({ job }: { job: Job }) {
  const client = useQueryClient();
  const [open, setOpen] = useState(false);
  const act = useMutation({
    mutationFn: (what: "retry" | "cancel") => api.post<Job>(what === "retry" ? "/jobs/{id}/retry" : "/jobs/{id}/cancel", { params: { id: job.id } }),
    onSuccess: (_j, what) => {
      toast.ok(what === "retry" ? "Job queued again" : "Job cancelled", `Job ${job.id}`);
      void client.invalidateQueries({ queryKey: qk.jobs });
      void client.invalidateQueries({ queryKey: qk.dashboard });
    },
    onError: (e, what) => toast.error(what === "retry" ? "The job was not queued again" : "The job was not cancelled", e),
  });
  const canRetry = job.state === "failed" || job.state === "cancelled";
  const canCancel = job.state === "queued" || job.state === "running";
  return (
    <>
      <tr data-testid="job-row" data-state={job.state}>
        <td data-label="Job" className="num text-muted">
          {job.id}
        </td>
        <td data-label="Kind" className="font-medium">
          {humanize(job.kind)}
          {job.dedupe_key ? <span className="block font-mono text-2xs font-normal text-faint wrap-anywhere">{job.dedupe_key}</span> : null}
        </td>
        <td data-label="State">
          <StateBadge value={job.state} />
        </td>
        <td data-label="Attempts" className="num">
          {job.attempts} / {job.max_attempts}
        </td>
        <td data-label="Created" title={dateTime(job.created_at)}>
          {relative(job.created_at)}
        </td>
        <td data-label="Finished" title={dateTime(job.finished_at)}>
          {job.finished_at ? relative(job.finished_at) : "–"}
        </td>
        <td data-label="Error" className="max-w-xs text-xs text-danger wrap-anywhere">
          {job.last_error || <span className="text-faint">–</span>}
        </td>
        <td data-label="">
          <div className="flex flex-wrap justify-end gap-1.5">
            {canRetry ? (
              <Button size="sm" busy={act.isPending && act.variables === "retry"} onClick={() => act.mutate("retry")}>
                Retry
              </Button>
            ) : null}
            {canCancel ? (
              <Button size="sm" variant="danger" busy={act.isPending && act.variables === "cancel"} onClick={() => act.mutate("cancel")}>
                Cancel
              </Button>
            ) : null}
            <Button size="sm" variant="ghost" aria-expanded={open} onClick={() => setOpen(!open)}>
              {open ? "Hide" : "Details"}
            </Button>
          </div>
        </td>
      </tr>
      {open ? (
        <tr>
          <td colSpan={8} data-label="">
            <div className="grid gap-3 md:grid-cols-2">
              <div className="min-w-0">
                <p className="mb-1 text-xs text-faint">Payload</p>
                <pre className="max-h-64 overflow-auto rounded-md bg-raised p-2 font-mono text-xs">{JSON.stringify(job.payload, null, 2)}</pre>
              </div>
              <div className="min-w-0">
                <p className="mb-1 text-xs text-faint">Result</p>
                <pre className="max-h-64 overflow-auto rounded-md bg-raised p-2 font-mono text-xs">{job.result === null || job.result === undefined ? "none" : JSON.stringify(job.result, null, 2)}</pre>
              </div>
            </div>
          </td>
        </tr>
      ) : null}
    </>
  );
}

function Jobs({ state }: { state: JobState | undefined }) {
  const navigate = route.useNavigate();
  const [offset, setOffset] = useState(0);
  const q = useQuery(jobsQuery({ state, limit: JOBS_PAGE, offset }));
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-2">
        <Select
          aria-label="Job state"
          className="w-auto"
          value={state ?? ""}
          onChange={(e) => {
            setOffset(0);
            void navigate({ search: (prev) => ({ ...prev, state: e.target.value || undefined }) });
          }}
        >
          <option value="">All states</option>
          {JOB_STATES.map((s) => (
            <option key={s} value={s}>
              {humanize(s)}
            </option>
          ))}
        </Select>
        {q.data ? <span className="text-sm text-muted tnum">{num(q.data.total)} jobs</span> : null}
      </div>
      <p className="flex flex-wrap items-center gap-2 text-xs text-faint">
        <ConnectionState compact /> A job's state changes here as the event stream reports it.
      </p>
      {q.isPending ? (
        <Loading />
      ) : q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      ) : q.data.items.length === 0 ? (
        <Card>
          <EmptyState title="No jobs">{state ? "No job is in this state." : "Scans, publishes and dataset updates appear here."}</EmptyState>
        </Card>
      ) : (
        <Card>
          <table className="rtable" data-testid="jobs-table">
            <thead>
              <tr>
                <th className="num">Job</th>
                <th>Kind</th>
                <th>State</th>
                <th className="num">Attempts</th>
                <th>Created</th>
                <th>Finished</th>
                <th>Error</th>
                <th>
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {q.data.items.map((j) => (
                <JobRow key={j.id} job={j} />
              ))}
            </tbody>
          </table>
        </Card>
      )}
      {q.data ? <Pagination total={q.data.total} limit={JOBS_PAGE} offset={offset} onChange={setOffset} label="Job pages" /> : null}
    </div>
  );
}

function Events({ kind }: { kind: string | undefined }) {
  const navigate = route.useNavigate();
  const stream = useEventStream();
  const q = useInfiniteQuery({
    // Outside the "events" family on purpose: see staleTime below.
    queryKey: ["event-log", kind ?? null],
    queryFn: ({ pageParam, signal }) =>
      api.get<Page<EventRow>>("/events", { query: { kind, before: pageParam, limit: EVENTS_PAGE, order: "desc" }, signal }),
    initialPageParam: undefined as number | undefined,
    getNextPageParam: (last) => (last.items.length === EVENTS_PAGE ? last.items[last.items.length - 1]?.id : undefined),
    // Live events arrive through the stream; refetching every loaded page on each one would be wasteful.
    staleTime: Infinity,
  });
  const fetched = q.data?.pages.flatMap((p) => p.items) ?? [];
  const events = mergeEvents(stream.recent, fetched, Number.MAX_SAFE_INTEGER, kind);
  // The kinds offered are the ones seen so far, in the log pages read and on the stream; any other can be typed.
  const [seen, setSeen] = useState<ReadonlySet<string>>(new Set());
  const [typed, setTyped] = useState(kind ?? "");
  const now = [...stream.recent, ...fetched].map((e) => e.kind);
  if (now.some((k) => !seen.has(k))) setSeen(new Set([...seen, ...now]));
  const kinds = [...seen].sort();
  const choose = (k: string) => void navigate({ search: (prev) => ({ ...prev, kind: k.trim() || undefined }) });
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-3">
        <form
          className="flex items-center gap-2"
          role="search"
          aria-label="Filter events"
          onSubmit={(e) => {
            e.preventDefault();
            choose(typed);
          }}
        >
          <Input
            aria-label="Event kind"
            list="event-kinds"
            value={typed}
            placeholder="All kinds"
            className="w-64 font-mono"
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => {
              setTyped(e.target.value);
              // Picking a listed kind, or clearing the field, applies at once; anything else waits for Enter.
              if (e.target.value === "" || seen.has(e.target.value)) choose(e.target.value);
            }}
          />
          <datalist id="event-kinds">
            {kinds.map((k) => (
              <option key={k} value={k} />
            ))}
          </datalist>
          {kind ? (
            <Button
              size="sm"
              variant="ghost"
              onClick={() => {
                setTyped("");
                choose("");
              }}
            >
              Clear
            </Button>
          ) : null}
        </form>
        <ConnectionState />
        {q.data?.pages[0] ? <span className="text-sm text-muted tnum">{num(q.data.pages[0].total)} in the log</span> : null}
      </div>
      {q.isPending ? (
        <Loading />
      ) : q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      ) : events.length === 0 ? (
        <Card>
          <EmptyState title="No events">{kind ? "No event of this kind is in the log." : "Nothing has been logged yet."}</EmptyState>
        </Card>
      ) : (
        <Card>
          <EventList events={events} label="Events, newest first" />
        </Card>
      )}
      {q.hasNextPage ? (
        <div>
          <Button busy={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
            Load older events
          </Button>
        </div>
      ) : null}
    </div>
  );
}

export function ActivityPage() {
  const search = route.useSearch();
  const navigate = route.useNavigate();
  const tab: ActivityTab = search.tab ?? "jobs";
  const state = JOB_STATES.find((s) => s === search.state);
  const acquisitionState: AcquisitionState | undefined = ACQUISITION_STATES.find((s) => s === search.state);
  return (
    <>
      <PageHeader title="Activity" description="Background jobs, acquisitions, the blocklist, RSS and the event log." />
      <Tabs
        label="Activity"
        value={tab}
        onChange={(t) => void navigate({ search: t === "jobs" ? {} : { tab: t } })}
        items={[
          { value: "jobs", label: "Jobs" },
          { value: "acquisitions", label: "Acquisitions" },
          { value: "blocklist", label: "Blocklist" },
          { value: "rss", label: "RSS" },
          { value: "events", label: "Events" },
        ]}
      >
        {tab === "jobs" ? (
          <Jobs state={state} />
        ) : tab === "acquisitions" ? (
          <AcquisitionList state={acquisitionState} status={<ConnectionState />} onState={(s) => void navigate({ search: { tab: "acquisitions", ...(s ? { state: s } : {}) } })} />
        ) : tab === "blocklist" ? (
          <Blocklist />
        ) : tab === "rss" ? (
          <RssStatusView />
        ) : (
          <Events kind={search.kind} />
        )}
      </Tabs>
    </>
  );
}
