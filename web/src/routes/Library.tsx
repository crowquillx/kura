import { useQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { useEffect, useRef, useState } from "react";
import { animeListQuery, profilesQuery, wantedAllQuery } from "../api/queries";
import { type Anime, type AnimeListItem, type BulkMonitorAction, displayTitle } from "../api/types";
import { BulkMonitorDialog } from "../features/librarybulk";
import { MODE } from "../features/monitor";
import { shortDate } from "../lib/dates";
import { cx, num } from "../lib/format";
import { readPref, writePref } from "../lib/prefs";
import type { LibrarySearch, LibrarySort } from "../router";
import { OwnedBadge } from "../features/ownership";
import { Cover } from "../ui/Cover";
import { IconChevronDown, IconGrid, IconPlus, IconRows, IconSearch } from "../ui/icons";
import { Pagination } from "../ui/Pagination";
import { Badge, Button, buttonClass, Card, EmptyState, ErrorState, Input, PageHeader, Progress, Select, Skeleton } from "../ui/primitives";

const route = getRouteApi("/app/library");
const PAGE = 60;
const VIEW_KEY = "kura.library.view";
type View = "grid" | "table";

const SORT_LABELS: [LibrarySort, string][] = [
  ["title", "Title A–Z"],
  ["-title", "Title Z–A"],
  ["-added", "Recently added"],
  ["added", "First added"],
  ["-missing", "Most missing"],
  ["missing", "Fewest missing"],
  ["-review", "Most to review"],
  ["aid", "AniDB ID"],
  ["-aid", "AniDB ID, descending"],
  ["-year", "Newest year"],
  ["year", "Oldest year"],
];

export function Completeness({ a, compact }: { a: Anime; compact?: boolean }) {
  if (a.episodes_expected === null) {
    return (
      <p className="text-xs text-muted tnum">
        {num(a.episodes_have)} episodes <span className="text-faint">· total unknown</span>
      </p>
    );
  }
  const done = a.episodes_missing === 0;
  return (
    <div className="flex flex-col gap-1">
      <Progress value={Math.min(a.episodes_have, a.episodes_expected)} max={a.episodes_expected} label={`${displayTitle(a)}: episodes in library`} tone={done ? "ok" : "accent"} />
      <p className="flex justify-between gap-2 text-xs text-muted tnum">
        <span>
          {num(a.episodes_have)} / {num(a.episodes_expected)}
        </span>
        {!compact && !done ? <span className="text-faint">{num(a.episodes_missing)} missing</span> : null}
        {done ? <span className="text-ok">complete</span> : null}
      </p>
    </div>
  );
}

/**
 * Whether an anime is monitored, as a badge; nothing when it has no
 * monitor. Inside a link (a grid card) the meaning is spoken with the
 * badge and kept as a hover hint, because a link cannot hold a button.
 */
function MonitorBadge({ a, className, inLink = false }: { a: AnimeListItem; className?: string; inLink?: boolean }) {
  if (!a.monitor) return null;
  const meaning = a.monitor.enabled ? `Kura looks for this anime's episodes by itself: ${MODE[a.monitor.mode]?.name ?? a.monitor.mode}.` : "The monitor is switched off: Kura looks for nothing by itself.";
  const text = a.monitor.enabled ? "monitored" : "not monitored";
  if (inLink) {
    return (
      <Badge tone={a.monitor.enabled ? "accent" : "neutral"} className={className} title={meaning}>
        {text}
        <span className="sr-only">. {meaning}</span>
      </Badge>
    );
  }
  return (
    <Badge tone={a.monitor.enabled ? "accent" : "neutral"} className={className} help={meaning}>
      {text}
    </Badge>
  );
}

const BULK_ACTIONS: [BulkMonitorAction, string][] = [
  ["monitor", "Monitor…"],
  ["unmonitor", "Stop monitoring…"],
  ["set_profile", "Change profile…"],
  ["set_mode", "Change mode…"],
  ["search", "Search now…"],
];

/** A card is a link to the anime, or, while selecting, a checkbox for it. */
function CardLink({ a, selecting, checked, onToggle, children }: { a: AnimeListItem; selecting: boolean; checked: boolean; onToggle: (aid: number) => void; children: React.ReactNode }) {
  if (!selecting)
    return (
      <Link to="/anime/$id" params={{ id: String(a.id) }} className="group flex flex-col gap-2 rounded-lg">
        {children}
      </Link>
    );
  return (
    <label className={cx("group relative flex cursor-pointer flex-col gap-2 rounded-lg", a.aid === null && "cursor-not-allowed opacity-50", checked && "ring-2 ring-accent ring-offset-2 ring-offset-bg")}>
      <input
        type="checkbox"
        className="absolute left-2 top-2 z-10 size-5 accent-accent"
        aria-label={`Select ${displayTitle(a)}`}
        disabled={a.aid === null}
        checked={checked}
        onChange={() => a.aid !== null && onToggle(a.aid)}
      />
      {children}
    </label>
  );
}

function ToggleChip({ pressed, onChange, children }: { pressed: boolean; onChange: (v: boolean) => void; children: React.ReactNode }) {
  return (
    <button
      type="button"
      aria-pressed={pressed}
      onClick={() => onChange(!pressed)}
      className={cx(
        "h-8.5 rounded-md border px-3 text-sm transition-colors",
        pressed ? "border-accent/50 bg-accent-soft text-accent" : "border-line bg-surface text-muted hover:border-line-strong hover:text-fg",
      )}
    >
      {children}
    </button>
  );
}

export function LibraryPage() {
  const search = route.useSearch();
  const navigate = route.useNavigate();
  return <LibraryView search={search} onSearch={(next, replace) => void navigate({ search: next, replace })} />;
}

/** The library, driven by its search parameters. */
export function LibraryView({ search, onSearch }: { search: LibrarySearch; onSearch: (next: LibrarySearch, replace?: boolean) => void }) {
  // The latest callback, for the debounced search box.
  const onSearchRef = useRef(onSearch);
  const searchRef = useRef(search);
  useEffect(() => {
    onSearchRef.current = onSearch;
    searchRef.current = search;
  });
  const [view, setView] = useState<View>(() => (readPref(VIEW_KEY) === "table" ? "table" : "grid"));
  const [text, setText] = useState(search.q ?? "");
  const [selecting, setSelecting] = useState(false);
  const [selected, setSelected] = useState<Set<number>>(new Set());
  const [bulk, setBulk] = useState<BulkMonitorAction | null>(null);
  const profiles = useQuery(profilesQuery);

  const page = search.page ?? 1;
  const q = useQuery(
    animeListQuery({
      q: search.q,
      sort: search.sort ?? "title",
      has_review: search.review,
      incomplete: search.incomplete,
      monitored: search.monitored === undefined ? undefined : search.monitored === "yes",
      profile_id: search.profile,
      type: search.type,
      airing: search.airing,
      limit: PAGE,
      offset: (page - 1) * PAGE,
    }),
  );

  const update = (patch: Partial<LibrarySearch>, replace = false) =>
    onSearch({ ...search, page: undefined, ...patch }, replace);

  // The search box writes to the URL after a pause, so typing does not fill the history.
  useEffect(() => {
    const next = text.trim() || undefined;
    if (next === search.q) return;
    const t = setTimeout(() => onSearchRef.current({ ...searchRef.current, page: undefined, q: next }, true), 250);
    return () => clearTimeout(t);
  }, [text, search.q]);

  function chooseView(v: View) {
    setView(v);
    writePref(VIEW_KEY, v);
  }

  const filterCount = [search.review, search.incomplete, search.monitored, search.profile, search.type, search.airing].filter(Boolean).length;
  const filtered = !!search.q || filterCount > 0;
  const [filtersOpen, setFiltersOpen] = useState(filterCount > 0);
  const items: AnimeListItem[] = q.data?.items ?? [];
  const selectable = items.filter((a) => a.aid !== null);
  const toggle = (aid: number) =>
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(aid)) next.delete(aid);
      else next.add(aid);
      return next;
    });
  const allOnPage = selectable.length > 0 && selectable.every((a) => selected.has(a.aid as number));
  const types = [...new Set([...(q.data?.types ?? []), ...(search.type ? [search.type] : [])])];

  return (
    <>
      <PageHeader
        title="Library"
        description={q.data ? `${num(q.data.total)} anime${filtered ? " match" : ""}` : undefined}
        actions={
          <Link to="/add" className={buttonClass("primary")} data-testid="library-add">
            <IconPlus size={14} /> Add anime
          </Link>
        }
      />
      <div className="mb-6 flex flex-wrap items-center gap-2" role="search" aria-label="Library filters">
        <div className="relative min-w-36 flex-1 max-sm:basis-[calc(100%-5.5rem)] sm:max-w-sm">
          <IconSearch className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-faint" />
          <Input type="search" aria-label="Search titles" placeholder="Search titles" value={text} onChange={(e) => setText(e.target.value)} className="pl-8" />
        </div>
        <Select aria-label="Sort" className="w-auto max-sm:order-1 max-sm:w-28 max-sm:flex-1" value={search.sort ?? "title"} onChange={(e) => update({ sort: e.target.value as LibrarySort })}>
          {SORT_LABELS.map(([v, label]) => (
            <option key={v} value={v}>
              {label}
            </option>
          ))}
        </Select>
        <Button className="max-sm:order-1" aria-expanded={filtersOpen} aria-controls="library-options" onClick={() => setFiltersOpen(!filtersOpen)}>
          Filters{filterCount > 0 && ` (${filterCount})`} <IconChevronDown className={filtersOpen ? "rotate-180" : undefined} />
        </Button>
        <Button
          className="max-sm:order-1"
          variant={selecting ? "primary" : "secondary"}
          aria-pressed={selecting}
          onClick={() => {
            setSelecting(!selecting);
            setSelected(new Set());
          }}
        >
          {selecting ? "Done selecting" : "Select"}
        </Button>
        <div className="ml-auto flex rounded-md border border-line bg-surface p-0.5" role="group" aria-label="View">
          {(
            [
              ["grid", "Poster grid", IconGrid],
              ["table", "Table", IconRows],
            ] as const
          ).map(([v, label, Icon]) => (
            <button
              key={v}
              type="button"
              aria-label={label}
              title={label}
              aria-pressed={view === v}
              onClick={() => chooseView(v)}
              className={cx("flex h-8 w-9 items-center justify-center rounded-sm", view === v ? "bg-accent-soft text-accent" : "text-faint hover:text-fg")}
            >
              <Icon />
            </button>
          ))}
        </div>
        <div id="library-options" className={cx("order-last w-full flex-wrap items-center gap-2 rounded-lg border border-line bg-surface p-3", filtersOpen ? "flex" : "hidden")}>
          <ToggleChip pressed={!!search.review} onChange={(v) => update({ review: v ? true : undefined })}>
            Has review items
          </ToggleChip>
          <ToggleChip pressed={!!search.incomplete} onChange={(v) => update({ incomplete: v ? true : undefined })}>
            Missing episodes
          </ToggleChip>
          <Select aria-label="Monitored" className="w-auto" value={search.monitored ?? ""} onChange={(e) => update({ monitored: (e.target.value || undefined) as "yes" | "no" | undefined })}>
            <option value="">Monitored or not</option>
            <option value="yes">Monitored</option>
            <option value="no">Not monitored</option>
          </Select>
          <Select aria-label="Quality profile" className="w-auto" value={search.profile ?? ""} onChange={(e) => update({ profile: e.target.value ? Number(e.target.value) : undefined })}>
            <option value="">Any profile</option>
            {(profiles.data?.items ?? []).map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </Select>
          <Select aria-label="Type" className="w-auto" value={search.type ?? ""} onChange={(e) => update({ type: e.target.value || undefined })}>
            <option value="">Any type</option>
            {types.map((t) => (
              <option key={t} value={t}>
                {t}
              </option>
            ))}
          </Select>
          <Select aria-label="Airing" className="w-auto" value={search.airing ?? ""} onChange={(e) => update({ airing: (e.target.value || undefined) as LibrarySearch["airing"] })}>
            <option value="">Airing or not</option>
            <option value="airing">Airing</option>
            <option value="finished">Finished</option>
            <option value="upcoming">Not started</option>
            <option value="unknown">Unknown</option>
          </Select>
          {filterCount > 0 && <Button variant="ghost" onClick={() => onSearch({ q: search.q, sort: search.sort })}>Clear filters</Button>}
        </div>
      </div>

      {selecting ? (
        <div role="toolbar" aria-label="Selected anime" className="sticky top-12 z-10 mb-4 flex flex-wrap items-center gap-2 rounded-md border border-accent/40 bg-accent-soft px-3 py-2 text-sm lg:top-0" data-testid="library-toolbar">
          <span className="font-medium tnum" aria-live="polite">
            {num(selected.size)} selected
          </span>
          <Button
            size="sm"
            variant="ghost"
            onClick={() =>
              setSelected((prev) => {
                const next = new Set(prev);
                for (const a of selectable) {
                  if (allOnPage) next.delete(a.aid as number);
                  else next.add(a.aid as number);
                }
                return next;
              })
            }
          >
            {allOnPage ? "Clear this page" : "Select this page"}
          </Button>
          <span className="flex-1" />
          {BULK_ACTIONS.map(([action, label]) => (
            <Button key={action} size="sm" variant={action === "unmonitor" ? "danger" : "secondary"} disabled={selected.size === 0} onClick={() => setBulk(action)}>
              {label}
            </Button>
          ))}
        </div>
      ) : null}
      {bulk ? (
        <BulkMonitorDialog
          action={bulk}
          aids={[...selected]}
          onClose={() => setBulk(null)}
          onDone={(refused) => {
            setBulk(null);
            setSelected(new Set(refused));
          }}
        />
      ) : null}
      {!filtered && page === 1 && !selecting ? <Waiting /> : null}
      {q.isPending ? (
        <div className="grid grid-cols-[repeat(auto-fill,minmax(10.5rem,1fr))] gap-4" aria-busy="true">
          {Array.from({ length: 12 }, (_, i) => (
            <Skeleton key={i} className="aspect-[2/3]" />
          ))}
        </div>
      ) : q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      ) : q.data.items.length === 0 ? (
        <Card>
          <EmptyState
            title={filtered ? "No anime match these filters" : "The library is empty"}
            action={
              filtered ? undefined : (
                <Link to="/add" className={buttonClass("primary")}>
                  <IconPlus size={14} /> Add anime
                </Link>
              )
            }
          >
            {filtered ? "Change the search or clear a filter." : "Add an anime to have Kura look for it, or add a storage root and scan it. Identified files appear here grouped by AniDB entry."}
          </EmptyState>
        </Card>
      ) : view === "grid" ? (
        <ul className={cx("grid grid-cols-[repeat(auto-fill,minmax(10.5rem,1fr))] gap-x-5 gap-y-7 max-sm:grid-cols-2", q.isPlaceholderData && "opacity-60")} data-testid="library-grid">
          {items.map((a) => (
            <li key={a.id} data-testid="anime-card" data-selected={a.aid !== null && selected.has(a.aid) ? true : undefined}>
              <CardLink a={a} selecting={selecting} checked={a.aid !== null && selected.has(a.aid)} onToggle={toggle}>
                <div className="relative">
                  <Cover aid={a.aid} id={a.id} title={displayTitle(a)} src={a.poster_url} className="transition-transform duration-150 group-hover:-translate-y-0.5" />
                  {a.review_count > 0 ? (
                    <Badge tone="warn" className="absolute right-1.5 top-1.5 shadow-pop">
                      {num(a.review_count)} to review
                    </Badge>
                  ) : null}
                  {a.provisional ? (
                    <Badge className="absolute left-1.5 top-1.5" title="Not matched to an AniDB entry yet">
                      provisional<span className="sr-only">: not matched to an AniDB entry yet</span>
                    </Badge>
                  ) : null}
                  {a.owned_elsewhere ? <OwnedBadge owned={a.owned_elsewhere} className="absolute bottom-1.5 left-1.5 shadow-pop" /> : null}
                  <MonitorBadge a={a} inLink className="absolute bottom-1.5 right-1.5 shadow-pop" />
                </div>
                <div className="min-w-0">
                  <p className="line-clamp-2 text-sm font-medium leading-snug group-hover:text-accent" title={displayTitle(a)}>
                    {displayTitle(a)}
                  </p>
                  <p className="mb-1.5 mt-0.5 text-xs text-faint">{[a.type, a.year, a.next_air_date ? `next ${shortDate(a.next_air_date)}` : ""].filter(Boolean).join(" · ") || " "}</p>
                  <Completeness a={a} compact />
                </div>
              </CardLink>
            </li>
          ))}
        </ul>
      ) : (
        <Card className={cx(q.isPlaceholderData && "opacity-60")}>
          <table className="rtable" data-testid="library-table">
            <thead>
              <tr>
                {selecting ? (
                  <th className="w-8">
                    <span className="sr-only">Selected</span>
                  </th>
                ) : null}
                <th>Title</th>
                <th>Type</th>
                <th className="num">AniDB</th>
                <th className="w-56">Episodes</th>
                <th className="num">Missing</th>
                <th className="num">Review</th>
                <th>Monitor</th>
                <th>Next episode</th>
              </tr>
            </thead>
            <tbody>
              {items.map((a) => (
                <tr key={a.id} data-testid="anime-row">
                  {selecting ? (
                    <td data-label="">
                      <input
                        type="checkbox"
                        className="size-4 accent-accent"
                        aria-label={`Select ${displayTitle(a)}`}
                        disabled={a.aid === null}
                        checked={a.aid !== null && selected.has(a.aid)}
                        onChange={() => a.aid !== null && toggle(a.aid)}
                      />
                    </td>
                  ) : null}
                  <td data-label="Title">
                    <Link to="/anime/$id" params={{ id: String(a.id) }} className="font-medium hover:text-accent">
                      {displayTitle(a)}
                    </Link>
                    {a.provisional ? (
                      <Badge className="ml-2" help="Not matched to an AniDB entry yet. Bind it to one from its page.">
                        provisional
                      </Badge>
                    ) : null}
                    {a.owned_elsewhere ? <OwnedBadge owned={a.owned_elsewhere} interactive className="ml-2 align-middle" /> : null}
                  </td>
                  <td data-label="Type" className="text-muted">
                    {[a.type, a.year].filter(Boolean).join(" · ") || "–"}
                  </td>
                  <td data-label="AniDB" className="num text-muted">
                    {a.aid ?? "–"}
                  </td>
                  <td data-label="Episodes">
                    <Completeness a={a} compact />
                  </td>
                  <td data-label="Missing" className="num">
                    {a.episodes_missing === null ? "–" : num(a.episodes_missing)}
                  </td>
                  <td data-label="Review" className="num">
                    {a.review_count > 0 ? <Badge tone="warn">{num(a.review_count)}</Badge> : <span className="text-faint">0</span>}
                  </td>
                  <td data-label="Monitor">{a.monitor ? <MonitorBadge a={a} /> : <span className="text-faint">–</span>}</td>
                  <td data-label="Next episode" className="text-muted">
                    {a.next_air_date ? shortDate(a.next_air_date) : <span className="text-faint">–</span>}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </Card>
      )}
      {q.data ? (
        <Pagination total={q.data.total} limit={PAGE} offset={(page - 1) * PAGE} stale={q.isPlaceholderData} onChange={(o, replace) => onSearch({ ...search, page: o / PAGE + 1 > 1 ? o / PAGE + 1 : undefined }, replace)} label="Library pages" />
      ) : null}
    </>
  );
}

/**
 * The monitored anime the library has no file of yet: added from the Add
 * page, waiting for a search or RSS to find their episodes. A poster shows
 * once their metadata was fetched, which starting a monitor queues.
 */
export function Waiting() {
  // GET /wanted answers with a summary of every monitor; one item is enough.
  const q = useQuery(wantedAllQuery({ page_size: 1 }));
  const waiting = (q.data?.monitors ?? []).filter((m) => m.anime_id === null);
  if (waiting.length === 0) return null;
  return (
    <section className="mb-6" aria-labelledby="waiting-heading" data-testid="library-waiting">
      <div className="mb-2 flex flex-wrap items-baseline justify-between gap-2">
        <h2 id="waiting-heading" className="text-sm font-semibold">
          Waiting for files <span className="font-normal text-muted tnum">· {num(waiting.length)}</span>
        </h2>
        <Link to="/wanted" className="text-sm text-accent underline underline-offset-2">
          Wanted
        </Link>
      </div>
      <ul className="grid grid-cols-[repeat(auto-fill,minmax(7.5rem,1fr))] gap-x-3 gap-y-4 max-sm:grid-cols-3">
        {waiting.slice(0, 24).map((m) => {
          const title = m.title || `AniDB ${m.aid}`;
          return (
            <li key={m.monitor_id} data-testid="waiting-card" data-aid={m.aid}>
              <Link to="/search/$aid" params={{ aid: String(m.aid) }} className="group flex flex-col gap-1.5 rounded-lg" title={`Search for ${title}`}>
                <div className="relative opacity-80 transition-opacity group-hover:opacity-100">
                  <Cover aid={m.aid} id={m.monitor_id} title={title} src={m.poster_url} />
                  <Badge className="absolute left-1 top-1 shadow-pop">{m.enabled ? (m.missing > 0 ? `${num(m.missing)} missing` : "wanted") : "disabled"}</Badge>
                </div>
                <p className="line-clamp-2 text-xs font-medium leading-snug group-hover:text-accent">{title}</p>
              </Link>
            </li>
          );
        })}
      </ul>
      {waiting.length > 24 ? <p className="mt-2 text-xs text-muted">And {num(waiting.length - 24)} more on the Wanted page.</p> : null}
    </section>
  );
}
