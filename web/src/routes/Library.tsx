import { useQueries, useQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { useEffect, useState } from "react";
import { animeByAidQuery, animeListQuery, monitorsQuery } from "../api/queries";
import { type Anime, displayTitle } from "../api/types";
import { cx, num } from "../lib/format";
import { readPref, writePref } from "../lib/prefs";
import type { LibrarySearch, LibrarySort } from "../router";
import { OwnedBadge } from "../features/ownership";
import { Cover } from "../ui/Cover";
import { IconGrid, IconPlus, IconRows, IconSearch } from "../ui/icons";
import { Pagination } from "../ui/Pagination";
import { Badge, buttonClass, Card, EmptyState, ErrorState, Input, PageHeader, Progress, Select, Skeleton } from "../ui/primitives";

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
  const [view, setView] = useState<View>(() => (readPref(VIEW_KEY) === "table" ? "table" : "grid"));
  const [text, setText] = useState(search.q ?? "");

  const page = search.page ?? 1;
  const q = useQuery(
    animeListQuery({
      q: search.q,
      sort: search.sort ?? "title",
      has_review: search.review,
      incomplete: search.incomplete,
      limit: PAGE,
      offset: (page - 1) * PAGE,
    }),
  );

  const update = (patch: Partial<LibrarySearch>, replace = false) =>
    void navigate({ search: (prev) => ({ ...prev, page: undefined, ...patch }), replace });

  // The search box writes to the URL after a pause, so typing does not fill the history.
  useEffect(() => {
    const next = text.trim() || undefined;
    if (next === search.q) return;
    const t = setTimeout(() => void navigate({ search: (prev) => ({ ...prev, page: undefined, q: next }), replace: true }), 250);
    return () => clearTimeout(t);
  }, [text, search.q, navigate]);

  function chooseView(v: View) {
    setView(v);
    writePref(VIEW_KEY, v);
  }

  const filtered = !!(search.q || search.review || search.incomplete);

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
      <div className="mb-4 flex flex-wrap items-center gap-2" role="search" aria-label="Library filters">
        <div className="relative min-w-48 flex-1 sm:max-w-xs">
          <IconSearch className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-faint" />
          <Input type="search" aria-label="Search titles" placeholder="Search titles" value={text} onChange={(e) => setText(e.target.value)} className="pl-8" />
        </div>
        <Select aria-label="Sort" className="w-auto" value={search.sort ?? "title"} onChange={(e) => update({ sort: e.target.value as LibrarySort })}>
          {SORT_LABELS.map(([v, label]) => (
            <option key={v} value={v}>
              {label}
            </option>
          ))}
        </Select>
        <ToggleChip pressed={!!search.review} onChange={(v) => update({ review: v ? true : undefined })}>
          Has review items
        </ToggleChip>
        <ToggleChip pressed={!!search.incomplete} onChange={(v) => update({ incomplete: v ? true : undefined })}>
          Incomplete
        </ToggleChip>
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
              className={cx("flex h-7 w-8 items-center justify-center rounded-sm", view === v ? "bg-raised text-fg" : "text-faint hover:text-fg")}
            >
              <Icon />
            </button>
          ))}
        </div>
      </div>

      {!filtered && page === 1 ? <Waiting /> : null}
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
        <ul className={cx("grid grid-cols-[repeat(auto-fill,minmax(10.5rem,1fr))] gap-x-4 gap-y-6 max-sm:grid-cols-2", q.isPlaceholderData && "opacity-60")} data-testid="library-grid">
          {q.data.items.map((a) => (
            <li key={a.id} data-testid="anime-card">
              <Link to="/anime/$id" params={{ id: String(a.id) }} className="group flex flex-col gap-2 rounded-lg">
                <div className="relative">
                  <Cover aid={a.aid} id={a.id} title={displayTitle(a)} src={a.poster_url} className="transition-transform duration-150 group-hover:-translate-y-0.5" />
                  {a.review_count > 0 ? (
                    <Badge tone="warn" className="absolute right-1.5 top-1.5 shadow-pop">
                      {num(a.review_count)} to review
                    </Badge>
                  ) : null}
                  {a.provisional ? (
                    <Badge className="absolute left-1.5 top-1.5" title="Not matched to an AniDB entry yet">
                      provisional
                    </Badge>
                  ) : null}
                  {a.owned_elsewhere ? <OwnedBadge owned={a.owned_elsewhere} className="absolute bottom-1.5 left-1.5 shadow-pop" /> : null}
                </div>
                <div className="min-w-0">
                  <p className="line-clamp-2 text-sm font-medium leading-snug group-hover:text-accent" title={displayTitle(a)}>
                    {displayTitle(a)}
                  </p>
                  <p className="mb-1.5 mt-0.5 text-xs text-faint">{[a.type, a.year].filter(Boolean).join(" · ") || " "}</p>
                  <Completeness a={a} compact />
                </div>
              </Link>
            </li>
          ))}
        </ul>
      ) : (
        <Card className={cx(q.isPlaceholderData && "opacity-60")}>
          <table className="rtable" data-testid="library-table">
            <thead>
              <tr>
                <th>Title</th>
                <th>Type</th>
                <th className="num">AniDB</th>
                <th className="w-56">Episodes</th>
                <th className="num">Missing</th>
                <th className="num">Review</th>
              </tr>
            </thead>
            <tbody>
              {q.data.items.map((a) => (
                <tr key={a.id}>
                  <td data-label="Title">
                    <Link to="/anime/$id" params={{ id: String(a.id) }} className="font-medium hover:text-accent">
                      {displayTitle(a)}
                    </Link>
                    {a.provisional ? <Badge className="ml-2">provisional</Badge> : null}
                    {a.owned_elsewhere ? <OwnedBadge owned={a.owned_elsewhere} className="ml-2 align-middle" /> : null}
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
                </tr>
              ))}
            </tbody>
          </table>
        </Card>
      )}
      {q.data ? (
        <Pagination total={q.data.total} limit={PAGE} offset={(page - 1) * PAGE} onChange={(o) => void navigate({ search: (prev) => ({ ...prev, page: o / PAGE + 1 > 1 ? o / PAGE + 1 : undefined }) })} label="Library pages" />
      ) : null}
    </>
  );
}

/**
 * The monitored anime the library has no file of yet: added from the Add
 * page, waiting for a search or RSS to find their episodes. A poster shows
 * once their metadata was fetched, which starting a monitor queues.
 */
function Waiting() {
  const monitors = useQuery(monitorsQuery);
  const list = monitors.data?.items ?? [];
  // A 404 is the answer "not in the library"; the cards wait for every answer.
  const lookups = useQueries({ queries: list.map((m) => animeByAidQuery(m.aid)) });
  if (lookups.some((l) => l.isPending)) return null;
  const waiting = list.filter((_, i) => !lookups[i]?.data);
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
            <li key={m.id} data-testid="waiting-card" data-aid={m.aid}>
              <Link to="/search/$aid" params={{ aid: String(m.aid) }} className="group flex flex-col gap-1.5 rounded-lg" title={`Search for ${title}`}>
                <div className="relative opacity-80 transition-opacity group-hover:opacity-100">
                  <Cover aid={m.aid} id={m.id} title={title} src={`/api/v1/catalog/${m.aid}/poster`} />
                  <Badge className="absolute left-1 top-1 shadow-pop">{m.enabled ? "wanted" : "disabled"}</Badge>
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
