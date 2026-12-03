import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { api, type PathFor } from "../api/client";
import { profilesQuery, qk, wantedAllQuery } from "../api/queries";
import type { WantedAllItem, WantedKind, WantedMonitorSummary, WantedSearchKind } from "../api/types";
import { MODE, MonitorForm, useCreateDefaultProfile, useMonitorSearch, WantedChips } from "../features/monitor";
import { num, relative } from "../lib/format";
import { Dialog } from "../ui/Dialog";
import { IconPlus, IconSearch } from "../ui/icons";
import { Pagination } from "../ui/Pagination";
import { Badge, Button, buttonClass, Card, EmptyState, ErrorState, Field, Input, Loading, PageHeader, Select } from "../ui/primitives";
import { toast } from "../ui/Toast";

const PAGE_SIZE = 200;

/**
 * POST /wanted/search queues one search of every monitor for what it
 * wants. The route is not in this branch's OpenAPI document yet, so its
 * path is cast; the contract is `{kind}` in, `202 {job_id}` out.
 */
const WANTED_SEARCH = "/wanted/search" as PathFor<"post">;

const SEARCH_KIND: Record<WantedSearchKind, string> = {
  missing: "Missing episodes",
  upgrades: "Upgrades",
  all: "Missing episodes and upgrades",
};

/** Search all: one search job for every monitor, after a confirmation. */
export function SearchAll({ counts, initial, onClose }: { counts: Record<WantedKind, number>; initial: WantedSearchKind; onClose: () => void }) {
  const client = useQueryClient();
  const [kind, setKind] = useState<WantedSearchKind>(initial);
  const go = useMutation({
    mutationFn: () => api.post<{ job_id: number }>(WANTED_SEARCH, { body: { kind } }),
    onSuccess: (r) => {
      toast.ok("Search of every monitor queued", `Job ${r.job_id}`);
      void client.invalidateQueries({ queryKey: qk.jobs });
      onClose();
    },
    onError: (e) => toast.error("The search could not be queued", e),
  });
  const n = kind === "all" ? counts.missing + counts.upgrades : counts[kind];
  return (
    <Dialog
      open
      onClose={onClose}
      size="sm"
      title="Search every monitor now?"
      description="Kura asks the indexers for what each enabled monitor wants, one anime after another, and grabs what the quality profile accepts. Searching many anime at once uses many indexer requests."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Not now
          </Button>
          <Button variant="primary" busy={go.isPending} disabled={n === 0} onClick={() => go.mutate()} data-autofocus="">
            Search for {num(n)} episode{n === 1 ? "" : "s"}
          </Button>
        </>
      }
    >
      <Field label="Search for">
        {(a) => (
          <Select {...a} value={kind} onChange={(e) => setKind(e.target.value as WantedSearchKind)}>
            {(Object.keys(SEARCH_KIND) as WantedSearchKind[]).map((k) => (
              <option key={k} value={k}>
                {SEARCH_KIND[k]}
              </option>
            ))}
          </Select>
        )}
      </Field>
    </Dialog>
  );
}

function AddMonitor({ onClose }: { onClose: () => void }) {
  const profiles = useQuery(profilesQuery);
  const createDefault = useCreateDefaultProfile();
  const [aid, setAid] = useState("");
  const valid = /^[1-9]\d*$/.test(aid);
  const list = profiles.data?.items ?? [];
  return (
    <Dialog open onClose={onClose} title="Monitor an anime" description="For an anime that is not in the library yet. One that is has its monitor on its own page.">
      <div className="flex flex-col gap-3">
        <Field label="AniDB anime ID" hint="The number in the anime's AniDB address. It must be in the loaded datasets.">
          {(a) => <Input {...a} value={aid} onChange={(e) => setAid(e.target.value.trim())} inputMode="numeric" className="max-w-40 tnum" data-autofocus="" />}
        </Field>
        {profiles.isPending ? (
          <Loading />
        ) : list.length === 0 ? (
          <div className="flex flex-wrap items-center gap-3 rounded-md border border-warn/30 bg-warn-soft p-3 text-sm">
            <p className="min-w-0 flex-1 basis-60">A monitor needs a quality profile, and none exists yet.</p>
            <Button busy={createDefault.isPending} onClick={() => createDefault.mutate()}>
              Create the default profile
            </Button>
          </div>
        ) : valid ? (
          <MonitorForm key={aid} aid={Number(aid)} profiles={list} onSaved={onClose} />
        ) : (
          <p className="text-sm text-muted">Enter the AniDB ID to choose what to monitor.</p>
        )}
      </div>
    </Dialog>
  );
}

function MonitorCard({ m, items, shownTotal }: { m: WantedMonitorSummary; items: WantedAllItem[]; shownTotal: number }) {
  const search = useMonitorSearch();
  const title = m.title || `AniDB ${m.aid}`;
  return (
    <li data-testid="wanted-monitor" data-aid={m.aid}>
      <Card>
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2 border-b border-line px-4 py-3">
          <div className="min-w-0 flex-1 basis-64">
            <p className="flex flex-wrap items-center gap-2">
              {m.anime_id !== null ? (
                <Link to="/anime/$id" params={{ id: String(m.anime_id) }} className="font-semibold underline decoration-line-strong underline-offset-2 hover:decoration-fg">
                  {title}
                </Link>
              ) : (
                <span className="font-semibold">{title}</span>
              )}
              <Badge>{MODE[m.mode]?.name ?? m.mode}</Badge>
              {!m.enabled ? <Badge tone="warn">disabled</Badge> : null}
              {m.anime_id === null ? <Badge title="No file of this anime is in the library yet">not in the library</Badge> : null}
            </p>
            <p className="mt-0.5 text-xs text-faint">
              AniDB <span className="tnum">{m.aid}</span> · {m.last_search_at ? `searched ${relative(m.last_search_at)}` : "not searched yet"} · <span className="tnum">{num(m.episodes_in_library)}</span> episodes in the library
              {items.length < shownTotal ? (
                <>
                  {" "}
                  · <span className="tnum">{num(items.length)}</span> of <span className="tnum">{num(shownTotal)}</span> on this page
                </>
              ) : null}
            </p>
          </div>
          <div className="flex flex-wrap gap-2">
            <Link to="/search/$aid" params={{ aid: String(m.aid) }} className={buttonClass("secondary", "sm")}>
              <IconSearch size={14} /> Interactive search
            </Link>
            <Button size="sm" variant="primary" disabled={!m.enabled} busy={search.isPending} onClick={() => search.mutate(m.monitor_id)} aria-label={`Search now for ${title}`}>
              Search now
            </Button>
          </div>
        </div>
        <div className="px-4 py-3">
          <WantedChips items={items} aid={m.aid} title={title} />
        </div>
      </Card>
    </li>
  );
}

const SHOW: { value: WantedKind; label: string }[] = [
  { value: "all", label: "All wanted" },
  { value: "missing", label: "Missing" },
  { value: "upgrades", label: "Upgrades" },
  { value: "in_flight", label: "On their way" },
];

/**
 * Wanted: every episode a monitor is looking for, across all monitored
 * anime, from one request to GET /wanted, a page at a time.
 */
export function WantedPage() {
  const [show, setShow] = useState<WantedKind>("all");
  const [page, setPage] = useState(1);
  const [adding, setAdding] = useState(false);
  const [searching, setSearching] = useState(false);
  const q = useQuery(wantedAllQuery({ kind: show, page, page_size: PAGE_SIZE }));
  const counts = q.data?.counts;

  const header = (
    <PageHeader
      title="Wanted"
      description="The episodes Kura is looking for, by monitored anime, in AniDB numbering. A monitor is searched on a schedule; “Search now” does it at once."
      actions={
        <>
          <Button variant="ghost" onClick={() => setAdding(true)}>
            By AniDB ID
          </Button>
          {q.data && q.data.monitors.length > 0 ? (
            <Button onClick={() => setSearching(true)} disabled={(counts?.missing ?? 0) + (counts?.upgrades ?? 0) === 0} data-testid="wanted-search-all">
              <IconSearch size={14} /> Search all
            </Button>
          ) : null}
          <Link to="/add" className={buttonClass("primary")} data-testid="wanted-add">
            <IconPlus size={14} /> Add anime
          </Link>
        </>
      }
    />
  );
  const dialogs = (
    <>
      {adding ? <AddMonitor onClose={() => setAdding(false)} /> : null}
      {searching && counts ? <SearchAll counts={counts} initial={show === "upgrades" ? "upgrades" : show === "missing" ? "missing" : "all"} onClose={() => setSearching(false)} /> : null}
    </>
  );

  if (q.isPending)
    return (
      <>
        {header}
        <Loading label="Working out what is wanted" />
      </>
    );
  if (q.isError)
    return (
      <>
        {header}
        <ErrorState error={q.error} retry={() => void q.refetch()} title="The wanted episodes could not be worked out" />
        {dialogs}
      </>
    );
  const data = q.data;
  if (data.monitors.length === 0)
    return (
      <>
        {header}
        <Card data-testid="wanted-empty">
          <EmptyState
            title="Nothing is monitored"
            action={
              <Link to="/library" className={buttonClass("secondary")}>
                Open the library
              </Link>
            }
          >
            Use “Add anime” to find one by title, or open an anime in the library and start monitoring it. Its wanted episodes then appear here.
          </EmptyState>
        </Card>
        {dialogs}
      </>
    );

  // The page is in monitor order, so a monitor's episodes are together.
  const byMonitor = new Map<number, WantedAllItem[]>();
  for (const it of data.items) byMonitor.set(it.monitor_id, [...(byMonitor.get(it.monitor_id) ?? []), it]);
  const summaries = new Map(data.monitors.map((m) => [m.monitor_id, m]));
  const lastPage = page * data.page_size >= data.total;
  const quiet = data.monitors.filter((m) => m.shown === 0);
  return (
    <>
      {header}
      <div className="mb-3 flex flex-wrap items-center gap-3">
        <Select
          aria-label="Show wanted episodes"
          className="w-auto"
          value={show}
          onChange={(e) => {
            setShow(e.target.value as WantedKind);
            setPage(1);
          }}
        >
          {SHOW.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </Select>
        <p className="flex flex-wrap items-center gap-2 text-sm text-muted" data-testid="wanted-totals">
          <span className="tnum">
            <strong className="font-semibold text-fg" data-testid="wanted-total">
              {num(data.counts.all)}
            </strong>{" "}
            wanted in {num(data.monitors.length)} monitored anime
          </span>
          {data.counts.missing > 0 ? <Badge tone="warn">{num(data.counts.missing)} missing</Badge> : null}
          {data.counts.upgrades > 0 ? <Badge tone="info">{num(data.counts.upgrades)} to upgrade</Badge> : null}
          {data.counts.in_flight > 0 ? <Badge tone="accent">{num(data.counts.in_flight)} on their way</Badge> : null}
        </p>
      </div>
      {data.items.length === 0 ? (
        <Card>
          <EmptyState title="Nothing to show">{data.counts.all === 0 ? "No monitor wants anything under its mode." : "No wanted episode matches this filter."}</EmptyState>
        </Card>
      ) : (
        <ul className="flex flex-col gap-3" data-testid="wanted-monitors">
          {[...byMonitor].map(([id, items]) => {
            const m = summaries.get(id);
            return m ? <MonitorCard key={id} m={m} items={items} shownTotal={m.shown} /> : null;
          })}
        </ul>
      )}
      <Pagination total={data.total} limit={data.page_size} offset={(page - 1) * data.page_size} onChange={(o) => setPage(Math.floor(o / data.page_size) + 1)} label="Wanted pages" />
      {lastPage && quiet.length > 0 ? (
        <section className="mt-4" aria-labelledby="wanted-quiet" data-testid="wanted-quiet">
          <h2 id="wanted-quiet" className="mb-1 text-sm font-semibold">
            Monitored, nothing {show === "all" ? "wanted" : "on this list"} <span className="font-normal text-muted tnum">· {num(quiet.length)}</span>
          </h2>
          <p className="text-sm text-muted">
            {quiet.map((m, i) => (
              <span key={m.monitor_id}>
                {i > 0 ? ", " : ""}
                {m.anime_id !== null ? (
                  <Link to="/anime/$id" params={{ id: String(m.anime_id) }} className="underline underline-offset-2">
                    {m.title || `AniDB ${m.aid}`}
                  </Link>
                ) : (
                  m.title || `AniDB ${m.aid}`
                )}
              </span>
            ))}
          </p>
        </section>
      ) : null}
      {dialogs}
    </>
  );
}
