import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { useMemo, useState } from "react";
import { api, ApiError } from "../api/client";
import { animeDetailQuery, qk } from "../api/queries";
import { type Anime, type AnimeDetail, type AnimeLink, displayTitle, type Episode, type EpisodeAsset } from "../api/types";
import { RefreshMetadataButton, RelatedPanel, sourceName } from "../features/metadata";
import { HandoffButton } from "../features/handoff";
import { MonitorControl } from "../features/monitor";
import { OwnedBadge, OwnedNote } from "../features/ownership";
import { AnimeHistory } from "../features/history";
import { SOURCE_NAMES } from "../features/quality/logic";
import { ReidentifyDialog } from "../features/reidentify";
import { WhyDrawer } from "../features/why";
import { basename, bytes, cx, KIND_NAMES, KIND_ORDER, num, relative } from "../lib/format";
import { GLOSSARY } from "../lib/glossary";
import { STATUS_HELP } from "../lib/identification";
import { Cover } from "../ui/Cover";
import { IconChevronLeft, IconExternal, IconHelp, IconLink, IconSearch } from "../ui/icons";
import { Dialog } from "../ui/Dialog";
import { Badge, Button, buttonClass, Card, CardHeader, ErrorState, Field, Input, Select, Skeleton, StateBadge } from "../ui/primitives";
import { Tabs } from "../ui/Tabs";
import { Term } from "../ui/Term";
import { toast } from "../ui/Toast";
import { Completeness } from "./Library";

const route = getRouteApi("/app/anime/$id");

const PROVIDER_NAMES: Record<string, string> = { tvdb: "TheTVDB", tmdb: "TMDB", anilist: "AniList", mal: "MyAnimeList", imdb: "IMDb" };

/** The public page of a provider entry, or null when the shape is unknown. */
export function providerUrl(l: AnimeLink): string | null {
  const id = encodeURIComponent(l.external_id);
  switch (l.provider) {
    case "tvdb":
      return `https://www.thetvdb.com/dereferrer/${l.obj_kind === "movie" ? "movie" : "series"}/${id}`;
    case "tmdb":
      return `https://www.themoviedb.org/${l.obj_kind === "movie" ? "movie" : "tv"}/${id}`;
    case "anilist":
      return `https://anilist.co/anime/${id}`;
    case "mal":
      return `https://myanimelist.net/anime/${id}`;
    case "imdb":
      return `https://www.imdb.com/title/${id}/`;
    default:
      return null;
  }
}

function uniqueLinks(links: AnimeLink[]): (AnimeLink & { sources: string[] })[] {
  const by = new Map<string, AnimeLink & { sources: string[] }>();
  for (const l of links) {
    const key = `${l.provider}:${l.obj_kind}:${l.external_id}`;
    const have = by.get(key);
    if (have) {
      if (!have.sources.includes(l.source)) have.sources.push(l.source);
    } else by.set(key, { ...l, sources: [l.source] });
  }
  return [...by.values()].sort((a, b) => a.provider.localeCompare(b.provider) || a.external_id.localeCompare(b.external_id, undefined, { numeric: true }));
}

function ExternalLink({ href, children }: { href: string; children: React.ReactNode }) {
  return (
    <a href={href} target="_blank" rel="noreferrer noopener" className="inline-flex items-center gap-1 text-accent underline decoration-accent/40 underline-offset-2 hover:decoration-accent">
      {children}
      <IconExternal size={12} />
      <span className="sr-only">(opens in a new tab)</span>
    </a>
  );
}

function AssetLine({ asset, role, onWhy, onReidentify }: { asset: EpisodeAsset; role: "published" | "alternate" | "asset"; onWhy: (id: number) => void; onReidentify?: ((id: number) => void) | undefined }) {
  const split = asset.percent_start !== 0 || asset.percent_end !== 100;
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1" data-testid="episode-asset">
      <span className="min-w-0 basis-full font-mono text-xs text-muted wrap-anywhere sm:basis-auto sm:flex-1" title={asset.rel_path}>
        {basename(asset.rel_path)}
      </span>
      <span className="flex min-w-0 flex-wrap items-center gap-1.5 sm:shrink-0">
        {role === "alternate" ? <Badge>alternate</Badge> : null}
        {asset.release_group ? (
          <Badge>
            <span className="sr-only">Release group </span>
            {asset.release_group}
          </Badge>
        ) : null}
        {asset.source ? (
          <Badge>
            <span className="sr-only">Source </span>
            {SOURCE_NAMES[asset.source] ?? asset.source}
          </Badge>
        ) : null}
        {asset.resolution > 0 ? <Badge>{asset.resolution}p</Badge> : null}
        {asset.quality_score !== null && asset.quality_score !== undefined ? (
          <span data-testid="asset-score" data-score={asset.quality_score} className="inline-flex">
            <Badge
              tone={asset.meets_cutoff ? "ok" : "warn"}
              help={`Quality score ${num(asset.quality_score)} under this anime's profile. ${
                asset.meets_cutoff ? "It meets the profile's cutoff: Kura looks for nothing better." : "It is below the profile's cutoff: Kura may look for a better release."
              }`}
            >
              {asset.meets_cutoff ? "good enough" : "below cutoff"}
            </Badge>
          </span>
        ) : null}
        {asset.release_version > 1 ? <Badge>v{asset.release_version}</Badge> : null}
        {split ? (
          <Badge tone="info" help="This file holds part of the episode, from and to these points of its length.">
            {asset.percent_start}–{asset.percent_end}%
          </Badge>
        ) : null}
        <span className="w-16 text-right text-xs text-muted tnum">{bytes(asset.size)}</span>
        <StateBadge value={asset.status} help={STATUS_HELP[asset.status]} />
        {asset.state !== "available" ? <StateBadge value={asset.state} help={STATUS_HELP[asset.state]} /> : null}
        <Button size="sm" variant="ghost" icon={<IconHelp size={14} />} onClick={() => onWhy(asset.asset_id)} aria-label={`Why: ${basename(asset.rel_path)}`}>
          Why
        </Button>
        {onReidentify ? (
          <Button size="sm" variant="ghost" onClick={() => onReidentify(asset.asset_id)} aria-label={`Re-identify: ${basename(asset.rel_path)}`}>
            Re-identify
          </Button>
        ) : null}
      </span>
    </div>
  );
}

/**
 * The still of an episode in a fixed 16:9 box, from Kura's image cache. The
 * box stays empty when the episode has none or the image does not load, so
 * the rows of a group stay aligned.
 */
export function EpisodeStill({ src }: { src: string | null | undefined }) {
  const [failed, setFailed] = useState<string | null>(null);
  return (
    <div className="hidden aspect-video w-32 shrink-0 overflow-hidden rounded-md bg-raised sm:block" data-testid="episode-still" data-empty={!src || failed === src || undefined}>
      {src && failed !== src ? <img src={src} alt="" loading="lazy" decoding="async" onError={() => setFailed(src)} className="size-full object-cover" /> : null}
    </div>
  );
}

export function EpisodeRow({
  ep,
  aid,
  onWhy,
  onReidentify,
  stills = false,
}: {
  ep: Episode;
  aid: number | null;
  onWhy: (id: number) => void;
  /** Offers "Re-identify" on each file when set. */
  onReidentify?: (id: number) => void;
  /** True when some episode of the group has a still: every row then keeps the box. */ stills?: boolean;
}) {
  const alternates = new Set(ep.alternates);
  const search =
    aid !== null ? (
      <Link to="/search/$aid" params={{ aid: String(aid) }} search={{ kind: ep.kind, number: ep.number }} className={buttonClass("ghost", "sm", "-my-1")} aria-label={`Search for episode ${ep.label}`} data-testid="episode-search">
        <IconSearch size={14} /> Search
      </Link>
    ) : null;
  // The title in the preferred language when metadata has one; the other is kept beside it.
  const title = ep.preferred_title || ep.title;
  const facts = [ep.air_date ? `aired ${ep.air_date}` : "", ep.length_minutes ? `${ep.length_minutes} min` : ""].filter(Boolean);
  return (
    <li className={cx("grid gap-x-3 px-4 py-2.5", stills ? "grid-cols-[2.75rem_minmax(0,1fr)] sm:grid-cols-[2.75rem_auto_minmax(0,1fr)]" : "grid-cols-[2.75rem_minmax(0,1fr)]")} data-testid="episode-row" data-available={ep.available}>
      <div className="pt-0.5">
        <span className={cx("text-sm font-semibold tnum", ep.available ? "text-fg" : "text-faint")}>{ep.label}</span>
      </div>
      {stills ? <EpisodeStill src={ep.still_url} /> : null}
      <div className="flex min-w-0 flex-col gap-1.5">
        {title || search || facts.length > 0 ? (
          <div className="flex items-start justify-between gap-2">
            <div className="min-w-0">
              <p className="text-sm" data-testid="episode-title">
                {ep.upgrade_wanted ? (
                  <Badge tone="info" className="mr-2" help="The monitor wants a better file of this episode than the one in the library.">
                    upgrade wanted
                  </Badge>
                ) : null}
                {title}
                {ep.title && title !== ep.title ? <span className="ml-2 text-xs text-faint">{ep.title}</span> : null}
              </p>
              {facts.length > 0 ? (
                <p className="text-xs text-faint tnum" data-testid="episode-facts">
                  {facts.join(" · ")}
                </p>
              ) : null}
            </div>
            {ep.assets.length > 0 ? search : null}
          </div>
        ) : null}
        {ep.summary ? (
          <details className="text-xs text-muted" data-testid="episode-summary">
            <summary className="cursor-pointer text-faint hover:text-fg">Summary</summary>
            <p className="mt-1 max-w-prose whitespace-pre-line wrap-anywhere">{ep.summary}</p>
          </details>
        ) : null}
        {ep.assets.length === 0 ? (
          <div className="flex items-center justify-between gap-2">
            <p className="text-sm text-faint">Not in the library</p>
            {search}
          </div>
        ) : (
          ep.assets.map((a) => <AssetLine key={a.asset_id} asset={a} role={alternates.has(a.asset_id) ? "alternate" : a.published ? "published" : "asset"} onWhy={onWhy} onReidentify={onReidentify} />)
        )}
        {ep.published.map((p) => (
          <p key={`${p.presentation_id}:${p.rel_path}`} className="flex items-start gap-1.5 text-xs text-ok" data-testid="published-path">
            <IconLink size={12} className="mt-0.5 shrink-0" />
            <span className="font-mono wrap-anywhere">{p.rel_path}</span>
          </p>
        ))}
      </div>
    </li>
  );
}

/** Binds a provisional anime (created in review for a show the datasets lacked) to an AniDB entry. */
function PromoteDialog({ anime, onClose }: { anime: Anime; onClose: () => void }) {
  const client = useQueryClient();
  const [aid, setAid] = useState("");
  const promote = useMutation({
    mutationFn: () => api.post<Anime>("/anime/{id}/promote", { params: { id: anime.id }, body: { aid: Number(aid) } }),
    onSuccess: (a) => {
      toast.ok("Bound to AniDB", `${a.title} · AniDB ${a.aid ?? ""}`);
      void client.invalidateQueries({ queryKey: qk.anime });
      void client.invalidateQueries({ queryKey: qk.dashboard });
      onClose();
    },
  });
  const fields = promote.error instanceof ApiError ? promote.error.fields : {};
  const other = promote.error && Object.keys(fields).length === 0 ? promote.error : null;
  return (
    <Dialog
      open
      onClose={onClose}
      size="sm"
      title="Bind to an AniDB entry"
      description="The anime gets the AniDB ID, type, year and titles. Its episodes keep their numbers, and its published folder stays where it is."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" busy={promote.isPending} disabled={!/^[1-9]\d*$/.test(aid)} onClick={() => promote.mutate()}>
            Bind
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3">
        <Field label="AniDB anime ID" hint="The entry must be in the loaded datasets and not be in the library already." error={fields.aid}>
          {(a) => <Input {...a} value={aid} onChange={(e) => setAid(e.target.value)} inputMode="numeric" data-autofocus="" />}
        </Field>
        {other ? <ErrorState error={other} title="The anime was not bound" /> : null}
      </div>
    </Dialog>
  );
}

type Show = "all" | "have" | "missing";

/** Which profile judges the files, its cutoff, and how many episodes it wants better. */
export function QualityLine({ a }: { a: AnimeDetail }) {
  const q = a.quality;
  if (!q) return <span />;
  const cutoff = q.arr_scored ? "its quality rank and format score" : [q.cutoff.source ? (SOURCE_NAMES[q.cutoff.source] ?? q.cutoff.source) : "", q.cutoff.resolution ? `${q.cutoff.resolution}p` : ""].filter(Boolean).join(" ") || "none";
  const upgrades = a.episodes.filter((e) => e.upgrade_wanted).length;
  return (
    <p className="text-sm text-muted" data-testid="quality-line">
      Scored under <span className="font-medium text-fg">{q.profile_name}</span>
      {q.monitored ? "" : " (nothing monitors this anime, so the default profile)"} · <Term term="cutoff" /> {cutoff}
      {upgrades > 0 ? (
        <>
          {" "}
          · <span className="tnum">{num(upgrades)}</span> {upgrades === 1 ? "episode" : "episodes"} to upgrade
        </>
      ) : null}
    </p>
  );
}

export function AnimeDetailPage() {
  const { id } = route.useParams();
  const animeId = Number(id);
  const q = useQuery({ ...animeDetailQuery(animeId), enabled: Number.isInteger(animeId) && animeId > 0 });
  const [why, setWhy] = useState<number | null>(null);
  const [show, setShow] = useState<Show>("all");
  const [tab, setTab] = useState<"episodes" | "history">("episodes");
  const [reidentify, setReidentify] = useState<number | null>(null);
  const [promoting, setPromoting] = useState(false);
  const navigate = route.useNavigate();

  const groups = useMemo(() => {
    const by = new Map<string, Episode[]>();
    for (const e of q.data?.episodes ?? []) {
      const list = by.get(e.kind) ?? [];
      list.push(e);
      by.set(e.kind, list);
    }
    for (const list of by.values()) list.sort((a, b) => a.number - b.number);
    const order: readonly string[] = KIND_ORDER;
    return [...by.entries()].sort((a, b) => order.indexOf(a[0]) - order.indexOf(b[0]));
  }, [q.data]);

  const back = (
    <Link to="/library" className="mb-4 inline-flex items-center gap-1 rounded-sm text-sm text-muted hover:text-fg">
      <IconChevronLeft /> Library
    </Link>
  );

  if (!Number.isInteger(animeId) || animeId <= 0) return <ErrorState error={new Error("This is not an anime ID.")} />;
  if (q.isPending) {
    return (
      <>
        {back}
        <div className="flex gap-5" aria-busy="true">
          <Skeleton className="aspect-[2/3] w-36 shrink-0" />
          <div className="flex flex-1 flex-col gap-3">
            <Skeleton className="h-8 w-2/3" />
            <Skeleton className="h-4 w-1/3" />
            <Skeleton className="h-24" />
          </div>
        </div>
      </>
    );
  }
  if (q.isError)
    return (
      <>
        {back}
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      </>
    );

  const a = q.data;
  const links = uniqueLinks(a.links);
  const name = displayTitle(a);
  // The original title stays visible, first among the other titles, when the preferred one replaces it.
  const altTitles = [...new Set([a.title, ...a.titles.map((t) => t.value)])].filter((t) => t !== name);
  const anyPublished = a.episodes.some((e) => e.published.length > 0);
  const bySource = new Map<string, string[]>();
  for (const [field, source] of Object.entries(a.metadata_sources ?? {})) bySource.set(source, [...(bySource.get(source) ?? []), field.replace(/_/g, " ")]);
  const sources = [...bySource.entries()].sort((x, y) => y[1].length - x[1].length);

  return (
    <>
      {back}
      <header className="mb-6 flex flex-col gap-5 sm:flex-row">
        <div className="w-28 shrink-0 sm:w-40">
          <Cover aid={a.aid} id={a.id} title={name} src={a.poster_url} />
        </div>
        <div className="flex min-w-0 flex-1 flex-col gap-3">
          <div>
            <h1 className="text-2xl font-semibold tracking-tight wrap-anywhere">{name}</h1>
            {altTitles.length > 0 ? (
              <p className="mt-1 text-sm text-muted wrap-anywhere" data-testid="other-titles">{altTitles.join(" · ")}</p>
            ) : null}
          </div>
          <p className="flex flex-wrap items-center gap-2 text-sm">
            {a.aid !== null ? (
              <ExternalLink href={`https://anidb.net/anime/${a.aid}`}>
                <span data-testid="anidb-id">AniDB {a.aid}</span>
              </ExternalLink>
            ) : (
              <Badge tone="warn">no AniDB entry</Badge>
            )}
            {a.type ? <Badge>{a.type}</Badge> : null}
            {a.year ? <Badge>{a.year}</Badge> : null}
            {a.provisional ? (
              <Badge tone="warn" help={GLOSSARY.provisional}>
                provisional
              </Badge>
            ) : null}
            {a.owned_elsewhere ? <OwnedBadge owned={a.owned_elsewhere} interactive /> : null}
            {a.review_count > 0 ? (
              <Link to="/review" className="rounded-sm">
                <Badge tone="warn">{num(a.review_count)} to review</Badge>
              </Link>
            ) : null}
          </p>
          {a.description ? (
            <p className="max-w-prose whitespace-pre-line text-sm text-muted wrap-anywhere" data-testid="anime-description">
              {a.description}
            </p>
          ) : null}
          {a.start_date || a.end_date ? (
            <p className="text-xs text-faint tnum" data-testid="anime-dates">
              {a.start_date ? `Aired from ${a.start_date}` : "Start unknown"}
              {a.end_date ? ` to ${a.end_date}` : a.start_date ? ", still airing or end unknown" : ""}
            </p>
          ) : null}
          <div className="max-w-sm">
            <Completeness a={a} />
          </div>
          {a.owned_elsewhere ? <OwnedNote owned={a.owned_elsewhere} className="max-w-prose" /> : null}
          {a.provisional ? (
            <div className="flex flex-wrap items-center gap-3 rounded-md border border-warn/30 bg-warn-soft p-3 text-sm">
              <p className="min-w-0 flex-1 basis-60">
                This anime was created by hand because the datasets did not know it
                {a.episode_count ? <> (stated length: <span className="tnum">{a.episode_count}</span> episodes)</> : null}. It has no AniDB identity yet.
              </p>
              <Button onClick={() => setPromoting(true)}>Bind to AniDB</Button>
            </div>
          ) : null}
          {links.length > 0 ? (
            <ul className="flex flex-wrap gap-x-4 gap-y-1 text-sm" aria-label="Other providers">
              {links.map((l) => {
                const url = providerUrl(l);
                const text = `${PROVIDER_NAMES[l.provider] ?? l.provider} ${l.external_id}`;
                return (
                  <li key={`${l.provider}:${l.obj_kind}:${l.external_id}`} title={`${l.obj_kind} · from ${l.sources.join(", ")}`}>
                    {url ? <ExternalLink href={url}>{text}</ExternalLink> : <span className="text-muted">{text}</span>}
                  </li>
                );
              })}
            </ul>
          ) : null}
          {a.aid !== null ? (
            <p className="text-sm">
              <Link to="/mapping" search={{ tab: "conflicts", aid: a.aid }} className="text-muted underline decoration-line-strong underline-offset-2 hover:text-fg">
                Mapping conflicts for this anime
              </Link>
            </p>
          ) : null}
        </div>
      </header>

      <div className="mb-6 grid items-start gap-4 xl:grid-cols-2">
        <Card data-testid="metadata-card">
          <CardHeader
            title="Metadata"
            description="Titles, description, dates and artwork, from the sources that are switched on."
            actions={<RefreshMetadataButton anime={a} size="sm" />}
          />
          <div className="flex flex-col gap-1.5 p-4 text-sm">
            {sources.length > 0 ? (
              <ul className="flex flex-wrap gap-1.5" aria-label="Where each field came from" data-testid="metadata-sources">
                {sources.map(([source, fields]) => (
                  <li key={source}>
                    <Badge help={`From ${sourceName(source)}: ${fields.join(", ")}.`}>
                      <span className="text-faint">{sourceName(source)}</span> {fields.length} {fields.length === 1 ? "field" : "fields"}
                    </Badge>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="text-muted">{a.provisional ? "A provisional anime has no AniDB ID, so no source can be asked about it." : "No metadata is stored yet. The title comes from the mapping data; a refresh asks the sources."}</p>
            )}
            {a.metadata ? <p className="text-xs text-faint">AniDB's own record was fetched {relative(a.metadata.fetched_at)}.</p> : null}
            <p className="text-xs text-faint">{a.poster_url ? "The poster is in Kura's image cache." : "No poster is cached; the cover shown is generated."}</p>
          </div>
        </Card>
        {a.aid !== null ? (
          <Card data-testid="related-card">
            <CardHeader
              title="Franchise and related anime"
              description={
                <>
                  Relations decide which anime share a show in a franchise <Term term="presentation" />.
                </>
              }
            />
            <RelatedPanel animeId={a.id} aid={a.aid} />
          </Card>
        ) : null}
      </div>

      {a.aid !== null ? (
        <Card className="mb-6" data-testid="monitor-card">
          <CardHeader title="Monitoring" description="What Kura looks for by itself for this anime, and under which quality profile." />
          <div className="p-4">
            <MonitorControl
              aid={a.aid}
              title={name}
              onSearch={() => void navigate({ to: "/search/$aid", params: { aid: String(a.aid) } })}
            />
            <div className="mt-4 flex flex-wrap items-center gap-3 border-t border-line pt-4 text-sm text-muted">
              <HandoffButton aid={a.aid} title={name} size="sm" />
              <span>A magnet, .torrent or .nzb you found yourself, sent to your download client as this anime.</span>
            </div>
          </div>
        </Card>
      ) : null}

      <Tabs
        label="Anime"
        value={tab}
        onChange={setTab}
        items={[
          { value: "episodes", label: "Episodes" },
          { value: "history", label: "History" },
        ]}
      >
        {tab === "episodes" ? (
          <>
            <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
              <h2 className="sr-only">Episodes</h2>
              <QualityLine a={a} />
              <Select aria-label="Show episodes" className="w-auto" value={show} onChange={(e) => setShow(e.target.value as Show)}>
                <option value="all">All episodes</option>
                <option value="have">In the library</option>
                <option value="missing">Missing</option>
              </Select>
            </div>

            <div className="mb-4 flex flex-col gap-2">
              {!anyPublished ? (
                <p className="text-xs text-faint">
                  No library link yet: nothing of this anime has been published to a <Term term="presentation" />.
                </p>
              ) : null}
            </div>

            {a.episodes.length === 0 ? (
              <Card>
                <p className="p-4 text-sm text-muted">The mapping data lists no episodes for this anime, and no file is identified as one.</p>
              </Card>
            ) : (
              <div className="flex flex-col gap-4">
                {groups.map(([kind, eps]) => {
                  const have = eps.filter((e) => e.available).length;
                  const visible = eps.filter((e) => (show === "all" ? true : show === "have" ? e.available : !e.available));
                  const stills = eps.some((e) => Boolean(e.still_url));
                  return (
                    <Card key={kind} data-testid={`episode-group-${kind}`}>
                      <div className="flex items-baseline justify-between gap-3 border-b border-line px-4 py-2.5">
                        <h3 className="text-sm font-semibold">{KIND_NAMES[kind] ?? kind}</h3>
                        <p className="text-xs text-muted tnum">
                          {num(have)} of {num(eps.length)} in the library
                        </p>
                      </div>
                      {visible.length === 0 ? (
                        <p className="px-4 py-3 text-sm text-faint">None.</p>
                      ) : (
                        <ol className="divide-y divide-line">
                          {visible.map((e) => (
                            <EpisodeRow key={`${e.kind}:${e.number}`} ep={e} aid={a.aid} onWhy={setWhy} onReidentify={setReidentify} stills={stills} />
                          ))}
                        </ol>
                      )}
                    </Card>
                  );
                })}
              </div>
            )}
          </>
        ) : (
          <AnimeHistory animeId={a.id} />
        )}
      </Tabs>
      <WhyDrawer
        assetId={why}
        onClose={() => setWhy(null)}
        onReidentify={(id) => {
          setWhy(null);
          setReidentify(id);
        }}
      />
      {reidentify !== null ? <ReidentifyDialog assetId={reidentify} onClose={() => setReidentify(null)} /> : null}
      {promoting ? <PromoteDialog anime={a} onClose={() => setPromoting(false)} /> : null}
    </>
  );
}
