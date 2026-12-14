import { type UseQueryResult, useQuery, useQueryClient } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { type FormEvent, useEffect, useState } from "react";
import { catalogSearchQuery, profilesQuery, qk } from "../api/queries";
import type { CatalogItem, CatalogSearch, Monitor } from "../api/types";
import { MonitorForm, useCreateDefaultProfile, useMonitorSearch } from "../features/monitor";
import { OwnedBadge } from "../features/ownership";
import { anidbAnimeUrl } from "../lib/anidb";
import { cx, num } from "../lib/format";
import { Cover } from "../ui/Cover";
import { IconExternal, IconPlus, IconSearch } from "../ui/icons";
import { Badge, Button, buttonClass, Card, Checkbox, EmptyState, ErrorState, Input, Loading, PageHeader } from "../ui/primitives";

const route = getRouteApi("/app/add");

const VIA: Record<CatalogItem["via"], string> = {
  id: "by ID",
  title: "by title",
  anilist: "found by AniList",
};

/**
 * Add: find an anime by any title, AniDB ID or address, or AniList address,
 * and start monitoring it. Kura's own titles answer as you type; Enter (or
 * the AniList button) asks AniList as well, for the English titles Kura has
 * not stored.
 */
export function AddPage() {
  const search = route.useSearch();
  const navigate = route.useNavigate();
  const [text, setText] = useState(search.q ?? "");
  const q = search.q ?? "";
  const online = !!search.online;
  const results = useQuery(catalogSearchQuery(q, online));

  // Typing writes to the URL after a pause, and a new text is searched
  // locally until AniList is asked again.
  useEffect(() => {
    const next = text.trim() || undefined;
    if (next === search.q) return;
    const t = setTimeout(() => void navigate({ search: { q: next }, replace: true }), 250);
    return () => clearTimeout(t);
  }, [text, search.q, navigate]);

  function askOnline(e?: FormEvent) {
    e?.preventDefault();
    const next = text.trim();
    if (next.length < 3) return;
    void navigate({ search: { q: next, online: true }, replace: true });
  }

  return (
    <>
      <PageHeader
        title="Add anime"
        description="Find an anime by any title, its AniDB ID or address, or its AniList address. Adding it starts a monitor: Kura searches for its episodes, and it appears in the library as files arrive."
      />
      <form onSubmit={askOnline} role="search" aria-label="Find an anime" className="mb-4 flex flex-wrap items-center gap-2">
        <div className="relative min-w-60 flex-1 sm:max-w-xl">
          <IconSearch className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-faint" />
          <Input
            type="search"
            aria-label="Title, AniDB ID or address"
            placeholder="Title, AniDB ID, anidb.net or anilist.co address"
            value={text}
            onChange={(e) => setText(e.target.value)}
            className="pl-8"
            autoFocus
            data-testid="add-search"
          />
        </div>
        <Button type="submit" disabled={text.trim().length < 3} busy={online && results.isFetching} title="Also search AniList, which knows English titles Kura has not stored">
          Search AniList too
        </Button>
      </form>
      <Results q={q} online={online} results={results} onAskOnline={() => askOnline()} />
    </>
  );
}

interface ResultsProps {
  q: string;
  online: boolean;
  results: UseQueryResult<CatalogSearch>;
  onAskOnline: () => void;
}

function Results({ q, online, results, onAskOnline }: ResultsProps) {
  const [open, setOpen] = useState<number | null>(null);
  if (q.trim().length < 2)
    return (
      <Card>
        <EmptyState title="Type a title to begin">
          Kura matches every title it knows: the mapping datasets hold one for each AniDB anime, and the anime whose metadata was fetched have their English and Japanese titles too. Press Enter to ask AniList as well.
        </EmptyState>
      </Card>
    );
  if (results.isPending) return <Loading label="Searching" />;
  if (results.isError) return <ErrorState error={results.error} retry={() => void results.refetch()} title="The search failed" />;
  const r = results.data;
  const st = r.anilist;
  return (
    <div className={cx("flex flex-col gap-3", results.isPlaceholderData && "opacity-60")}>
      <p className="flex flex-wrap items-center gap-2 text-sm text-muted" data-testid="add-summary">
        <span>
          <strong className="font-semibold text-fg tnum">{num(r.items.length)}</strong> anime for “{r.query}”
        </span>
        {online ? <OnlineState state={st.state} error={st.error} /> : null}
      </p>
      {r.items.length === 0 ? (
        <Card>
          <EmptyState
            title="No anime matches"
            action={
              !online && q.trim().length >= 3 ? (
                <Button onClick={onAskOnline} icon={<IconSearch size={14} />}>
                  Search AniList too
                </Button>
              ) : undefined
            }
          >
            {online ? "Neither Kura's titles nor AniList's search found it. Try the Japanese title, or paste its AniDB address." : "No title Kura knows contains this. AniList knows English titles Kura may not have stored."}
          </EmptyState>
        </Card>
      ) : (
        <ul className="flex flex-col gap-2" data-testid="add-results">
          {r.items.map((it) => (
            <ResultRow key={it.aid} item={it} open={open === it.aid} onToggle={() => setOpen(open === it.aid ? null : it.aid)} />
          ))}
        </ul>
      )}
      {!online && r.items.length > 0 && q.trim().length >= 3 ? (
        <p className="text-sm text-muted">
          Not the one?{" "}
          <button type="button" onClick={onAskOnline} className="text-accent underline underline-offset-2">
            Search AniList too
          </button>{" "}
          for titles Kura has not stored.
        </p>
      ) : null}
      {st.unmapped.length > 0 ? (
        <details className="text-sm text-muted">
          <summary className="cursor-pointer">
            {num(st.unmapped.length)} AniList {st.unmapped.length === 1 ? "result is" : "results are"} not tied to an AniDB anime and cannot be added
          </summary>
          <ul className="mt-2 flex flex-col gap-1 pl-4">
            {st.unmapped.map((u) => (
              <li key={u.anilist_id}>
                {u.title} <span className="text-faint">· {[u.format, u.year || null].filter(Boolean).join(" · ")} · AniList {u.anilist_id}</span>
              </li>
            ))}
          </ul>
          <p className="mt-2 text-xs text-faint">The mapping datasets tie AniList entries to AniDB. A new entry is usually tied within days of a dataset update.</p>
        </details>
      ) : null}
    </div>
  );
}

function OnlineState({ state, error }: { state: CatalogSearch["anilist"]["state"]; error?: string | undefined }) {
  switch (state) {
    case "fetched":
    case "remembered":
      return <Badge tone="ok">AniList asked</Badge>;
    case "disabled":
      return <Badge title="Settings → Metadata turns AniList on">AniList is switched off</Badge>;
    case "error":
      return (
        <Badge tone="warn" title={error}>
          AniList did not answer
        </Badge>
      );
    default:
      return null;
  }
}

function ResultRow({ item, open, onToggle }: { item: CatalogItem; open: boolean; onToggle: () => void }) {
  const facts = [item.type, item.year, item.episodes ? `${num(item.episodes)} ${item.episodes === 1 ? "episode" : "episodes"}` : null].filter(Boolean).join(" · ");
  const matchedOther = item.matched_title && item.matched_title.toLowerCase() !== item.title.toLowerCase();
  return (
    <li data-testid="add-result" data-aid={item.aid}>
      <Card>
        <div className="flex gap-3 p-3">
          <div className="w-16 shrink-0 sm:w-20">
            <Cover aid={item.aid} id={item.aid} title={item.title} src={item.poster_url} />
          </div>
          <div className="flex min-w-0 flex-1 flex-col gap-1">
            <p className="font-semibold leading-snug">{item.title}</p>
            {matchedOther ? <p className="text-xs text-muted">Matched “{item.matched_title}”</p> : null}
            <p className="text-xs text-faint">
              {facts ? <>{facts} · </> : null}AniDB <span className="tnum">{item.aid}</span>
              {item.anilist_id ? (
                <>
                  {" "}
                  · AniList <span className="tnum">{item.anilist_id}</span>
                </>
              ) : null}{" "}
              · {VIA[item.via]}
            </p>
            <div className="mt-1 flex flex-wrap items-center gap-2">
              {item.anime_id ? (
                <Link to="/anime/$id" params={{ id: String(item.anime_id) }} className="rounded-sm">
                  <Badge tone="ok">in the library</Badge>
                </Link>
              ) : null}
              {item.monitor_id ? (
                <Link to="/wanted" className="rounded-sm">
                  <Badge tone="accent">monitored</Badge>
                </Link>
              ) : null}
              {item.owned_elsewhere ? <OwnedBadge owned={item.owned_elsewhere} /> : null}
              <a href={anidbAnimeUrl(item.aid)} target="_blank" rel="noreferrer noopener" className="inline-flex items-center gap-1 text-xs text-muted hover:text-fg">
                AniDB <IconExternal size={12} />
              </a>
            </div>
          </div>
          <div className="flex shrink-0 flex-col items-end gap-2">
            {item.monitor_id ? (
              <Link to="/search/$aid" params={{ aid: String(item.aid) }} className={buttonClass("secondary", "sm")}>
                <IconSearch size={14} /> Search
              </Link>
            ) : (
              <Button size="sm" variant={open ? "ghost" : "primary"} icon={open ? undefined : <IconPlus size={14} />} onClick={onToggle} aria-expanded={open} data-testid="add-open">
                {open ? "Cancel" : "Add"}
              </Button>
            )}
          </div>
        </div>
        {open && !item.monitor_id ? <AddPanel item={item} onDone={onToggle} /> : null}
      </Card>
    </li>
  );
}

function AddPanel({ item, onDone }: { item: CatalogItem; onDone: () => void }) {
  const client = useQueryClient();
  const profiles = useQuery(profilesQuery);
  const createDefault = useCreateDefaultProfile();
  const search = useMonitorSearch();
  const [searchNow, setSearchNow] = useState(true);
  const list = profiles.data?.items ?? [];

  function saved(m: Monitor) {
    if (searchNow && m.enabled) search.mutate(m.id);
    void client.invalidateQueries({ queryKey: [...qk.anime, "catalog"] });
    onDone();
  }

  return (
    <div className="flex flex-col gap-3 border-t border-line p-3" data-testid="add-panel">
      {item.owned_elsewhere ? (
        <p className="rounded-md border border-warn/30 bg-warn-soft p-3 text-sm">
          A reference library already holds this anime or its franchise. The ownership policy decides whether Kura grabs anything for it; see Ownership.
        </p>
      ) : null}
      {profiles.isPending ? (
        <Loading />
      ) : profiles.isError ? (
        <ErrorState error={profiles.error} retry={() => void profiles.refetch()} />
      ) : list.length === 0 ? (
        <div className="flex flex-wrap items-center gap-3 rounded-md border border-warn/30 bg-warn-soft p-3 text-sm">
          <p className="min-w-0 flex-1 basis-60">A monitor needs a quality profile, and none exists yet.</p>
          <Button busy={createDefault.isPending} onClick={() => createDefault.mutate()}>
            Create the default profile
          </Button>
        </div>
      ) : (
        <>
          <Checkbox label="Search for releases as soon as it is added" hint="Otherwise the scheduled search and RSS find them." checked={searchNow} onChange={(e) => setSearchNow(e.target.checked)} />
          <MonitorForm aid={item.aid} profiles={list} onSaved={saved} />
        </>
      )}
    </div>
  );
}
