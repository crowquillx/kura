import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { type FormEvent, useState } from "react";
import { api, ApiError, buildUrl } from "../api/client";
import { animeRelatedQuery, metadataStatusQuery, qk, settingsQuery, tmdbSettingsQuery } from "../api/queries";
import type { Anime, AnimeRelated, Franchise, MetadataRefresh, MetadataRefreshAll, MetadataStatus, TMDBSettings, TMDBSettingsInput } from "../api/types";
import { humanize, num } from "../lib/format";
import { IconRefresh } from "../ui/icons";
import { Badge, Button, Card, CardHeader, Checkbox, ErrorState, Field, Input, Loading, Skeleton, Stat } from "../ui/primitives";
import { toast } from "../ui/Toast";
import { SettingsForm, type SettingText } from "./settingsForm";

const SOURCE_NAMES: Record<string, string> = { anilist: "AniList", "ani.zip": "ani.zip", anizip: "ani.zip", anidb: "AniDB", dataset: "datasets", tmdb: "TMDB" };

export function sourceName(s: string): string {
  return SOURCE_NAMES[s] ?? s;
}

/** Why a refresh was refused, in the interface's words. */
export function refreshRefusal(e: unknown): string {
  if (e instanceof ApiError && e.code === "provisional_anime") return "A provisional anime has no AniDB ID to ask a source about. Bind it to AniDB first.";
  if (e instanceof ApiError && e.code === "anidb_not_configured") return "No metadata source can be asked: AniList and ani.zip are switched off and AniDB is not configured.";
  return "The refresh was not queued";
}

/** Queues a metadata refresh of one anime. The job asks only the sources whose stored answer is old enough. */
export function RefreshMetadataButton({ anime, size = "md" }: { anime: Pick<Anime, "id" | "provisional">; size?: "sm" | "md" }) {
  const client = useQueryClient();
  const refresh = useMutation({
    mutationFn: () => api.post<MetadataRefresh>("/anime/{id}/refresh-metadata", { params: { id: anime.id }, body: {} }),
    onSuccess: (r) => {
      const asked = (r.sources ?? []).map(sourceName).join(", ");
      toast.ok(r.created ? "Metadata refresh queued" : "A refresh of this anime is already queued", `Job ${r.job_id}${asked ? ` · asks ${asked}` : ""}`);
      void client.invalidateQueries({ queryKey: qk.jobs });
    },
    onError: (e) => toast.error(refreshRefusal(e), e instanceof ApiError && (e.code === "provisional_anime" || e.code === "anidb_not_configured") ? undefined : e),
  });
  return (
    <Button size={size} icon={<IconRefresh size={14} />} busy={refresh.isPending} disabled={anime.provisional} title={anime.provisional ? "A provisional anime has no AniDB ID to ask about" : undefined} onClick={() => refresh.mutate()} data-testid="refresh-metadata">
      Refresh metadata
    </Button>
  );
}

/** The poster of a related library anime, from Kura's image cache. It hides itself when the server has none (404). */
function RelatedPoster({ animeId }: { animeId: number }) {
  const [failed, setFailed] = useState(false);
  if (failed) return null;
  return <img src={buildUrl("/anime/{id}/poster", { params: { id: animeId } })} alt="" loading="lazy" decoding="async" onError={() => setFailed(true)} className="aspect-[2/3] w-8 shrink-0 rounded-sm bg-raised object-cover" data-testid="related-poster" />;
}

/**
 * The manual franchise override of one anime: put it into the franchise of
 * another anime, make it a franchise of its own, or remove the override.
 */
export function FranchiseOverride({ animeId, aid, related }: { animeId: number; aid: number; related: AnimeRelated }) {
  const client = useQueryClient();
  const [open, setOpen] = useState(false);
  const [target, setTarget] = useState("");
  const done = (text: string, detail?: string) => {
    toast.ok(text, detail);
    setTarget("");
    setOpen(false);
    // The franchise decides ownership conflicts and plans too; the anime family covers this panel.
    void client.invalidateQueries({ queryKey: qk.anime });
    void client.invalidateQueries({ queryKey: qk.ownership });
  };
  const put = useMutation({
    mutationFn: (franchiseId: number) => api.put<Franchise>("/anime/{id}/franchise", { params: { id: animeId }, body: { franchise_id: franchiseId } }),
    onSuccess: (f) => {
      client.setQueryData<AnimeRelated>(animeRelatedQuery(animeId).queryKey, (old) => (old ? { ...old, ...f } : old));
      done("Franchise set by hand", `Franchise AniDB ${f.franchise_id}`);
    },
  });
  const remove = useMutation({
    mutationFn: () => api.delete("/anime/{id}/franchise", { params: { id: animeId } }),
    onSuccess: () => done("Franchise override removed", "The franchise follows the relations again."),
    onError: (e) => toast.error("The override was not removed", e),
  });
  const fields = put.error instanceof ApiError ? put.error.fields : {};
  const other = put.error && Object.keys(fields).length === 0 ? put.error : null;
  const valid = /^[1-9]\d{0,8}$/.test(target.trim());
  function submit(e: FormEvent) {
    e.preventDefault();
    if (valid) put.mutate(Number(target.trim()));
  }
  return (
    <div className="flex flex-col gap-2 border-t border-line px-4 py-3 text-sm" data-testid="franchise-override" data-overridden={related.franchise_override || undefined}>
      <div className="flex flex-wrap items-center gap-2">
        <p className="min-w-0 flex-1 basis-60 text-muted" data-testid="franchise-override-state">
          {related.franchise_override ? (
            <>
              A person put this anime into franchise <span className="text-fg tnum">AniDB {related.franchise_id}</span>.
            </>
          ) : (
            <>
              Franchise <span className="text-fg tnum">AniDB {related.franchise_id}</span> is derived from the relations; no override is set.
            </>
          )}
        </p>
        {related.franchise_override ? (
          <Button size="sm" busy={remove.isPending} onClick={() => remove.mutate()}>
            Remove override
          </Button>
        ) : null}
        {!open ? (
          <Button size="sm" onClick={() => setOpen(true)}>
            Set franchise…
          </Button>
        ) : null}
      </div>
      {open ? (
        <form onSubmit={submit} className="flex flex-col gap-2" aria-label="Set the franchise by hand">
          <div className="flex flex-wrap items-end gap-2">
            <Field label="Franchise to join" hint="The AniDB ID of an anime in that franchise." error={fields.franchise_id} className="w-56">
              {(a) => <Input {...a} value={target} onChange={(e) => setTarget(e.target.value)} inputMode="numeric" autoComplete="off" className="tnum" />}
            </Field>
            <Button type="submit" variant="primary" size="sm" busy={put.isPending && put.variables !== aid} disabled={!valid}>
              Join franchise
            </Button>
            <Button size="sm" busy={put.isPending && put.variables === aid} onClick={() => put.mutate(aid)} title={`Sets the franchise to this anime's own AniDB ID, ${aid}`}>
              Own franchise
            </Button>
            <Button
              size="sm"
              variant="ghost"
              onClick={() => {
                setOpen(false);
                put.reset();
              }}
            >
              Cancel
            </Button>
          </div>
          {other ? <ErrorState error={other} title="The franchise was not set" /> : null}
        </form>
      ) : null}
      <p className="text-xs text-faint">
        An override changes the franchise this anime is derived into, which matters only until it is placed in a show: it decides the show of a first placement and never moves a season that is already stored or published. Move a placed anime in
        Settings → Presentations → Shows.
      </p>
    </div>
  );
}

/** The relations of an anime and the franchise they put it in. Empty until metadata was fetched. */
export function RelatedPanel({ animeId, aid }: { animeId: number; /** The anime's AniDB ID; with it the franchise override is offered. */ aid?: number | null | undefined }) {
  const q = useQuery(animeRelatedQuery(animeId));
  if (q.isPending) return <Skeleton className="m-4 h-16" />;
  if (q.isError) {
    return (
      <div className="p-4">
        <ErrorState error={q.error} retry={() => void q.refetch()} title="The relations could not be loaded" />
      </div>
    );
  }
  const d = q.data;
  const members = d.franchise_members.length;
  return (
    <div data-testid="related-panel">
      <p className="flex flex-wrap items-center gap-x-2 gap-y-1 border-b border-line px-4 py-2.5 text-sm">
        <span className="text-faint">Franchise</span>
        <span className="tnum" data-testid="franchise-id">AniDB {d.franchise_id}</span>
        <span className="text-muted tnum">
          · {num(members)} {members === 1 ? "member" : "members"}
        </span>
        {d.franchise_override ? <Badge tone="accent" title="A person set the franchise of this anime">set by hand</Badge> : null}
      </p>
      {d.related.length === 0 ? (
        <p className="p-4 text-sm text-muted">No relation is stored for this anime. Relations arrive with its metadata; an anime with none stays a franchise of its own.</p>
      ) : (
        <ul className="divide-y divide-line">
          {d.related.map((r) => (
            <li key={`${r.direction}:${r.type}:${r.aid}`} className="flex flex-wrap items-center gap-x-2 gap-y-1 px-4 py-2 text-sm" data-testid="related-anime">
              {r.anime_id !== null ? <RelatedPoster animeId={r.anime_id} /> : null}
              <Badge title={r.direction === "incoming" ? "The other anime names this one" : "This anime names the other"}>{humanize(r.type).toLowerCase()}</Badge>
              {r.anime_id !== null ? (
                <Link to="/anime/$id" params={{ id: String(r.anime_id) }} className="min-w-0 font-medium text-accent underline decoration-accent/40 underline-offset-2 wrap-anywhere hover:decoration-accent">
                  {r.title || `AniDB ${r.aid}`}
                </Link>
              ) : (
                <span className="min-w-0 wrap-anywhere">{r.title || `AniDB ${r.aid}`}</span>
              )}
              <span className="text-xs text-faint tnum">AniDB {r.aid}</span>
              <span className="ml-auto flex flex-wrap gap-1.5">
                {r.in_franchise ? <Badge tone="ok">same franchise</Badge> : null}
                {r.anime_id === null ? <Badge>not in the library</Badge> : null}
              </span>
            </li>
          ))}
        </ul>
      )}
      <p className="border-t border-line px-4 py-2.5 text-xs text-faint">
        Relation types that tie two anime into one franchise: {d.franchise_relations.map((t) => humanize(t).toLowerCase()).join(", ") || "none"}.
      </p>
      {aid ? <FranchiseOverride animeId={animeId} aid={aid} related={d} /> : null}
    </div>
  );
}

const IMAGE_STATES: [state: string, label: string, tone?: "warn" | "danger"][] = [
  ["ok", "Images cached"],
  ["pending", "Images waiting"],
  ["failed", "Images failed", "danger"],
  ["refused", "Images refused", "warn"],
];

/**
 * "Refresh now": one call queues the refresh of the whole library. The
 * answer says how many anime, in how many jobs, and which sources are asked.
 */
function useRefreshAll() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => api.post<MetadataRefreshAll>("/metadata/refresh", { body: {} }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: qk.jobs });
      void client.invalidateQueries({ queryKey: qk.metadata });
    },
  });
}

/** What a library-wide refresh queued, from the server's answer and nothing else. */
export function RefreshQueued({ result }: { result: MetadataRefreshAll }) {
  const jobs = result.job_ids.length;
  const already = jobs - result.created;
  return (
    <div role="status" className="flex flex-col gap-1 border-b border-line bg-accent-soft px-4 py-3 text-sm" data-testid="metadata-refresh-queued">
      <p className="font-medium">
        {result.anime === 0 && jobs === 0 ? (
          "No anime to refresh: nothing was queued."
        ) : (
          <>
            <span className="tnum">{num(result.anime)}</span> anime in <span className="tnum">{num(jobs)}</span> {jobs === 1 ? "job" : "jobs"} queued
            {already > 0 ? (
              <>
                {" "}
                (<span className="tnum">{num(already)}</span> already queued before)
              </>
            ) : null}
            .
          </>
        )}
      </p>
      <p className="text-xs text-muted">
        {result.sources.length > 0 ? `Sources asked: ${result.sources.map(sourceName).join(", ")}.` : "The answer names no source."}
        {result.anidb_job_id !== undefined ? ` The AniDB backfill is job ${result.anidb_job_id}, under its own limiter.` : ""}
        {jobs > 0 ? ` Jobs ${result.job_ids.slice(0, 8).join(", ")}${jobs > 8 ? ` and ${num(jobs - 8)} more` : ""}; follow them under Activity → Jobs.` : ""}
      </p>
    </div>
  );
}

export function MetadataStatusCard({ status }: { status: MetadataStatus }) {
  const run = useRefreshAll();
  const refused = run.error instanceof ApiError && run.error.code === "anidb_not_configured";
  const none = !status.anilist_enabled && !status.anizip_enabled;
  return (
    <Card data-testid="metadata-status">
      <CardHeader
        title="Refresh status"
        description="What the metadata sources have supplied for the library, and what is waiting."
        actions={
          <Button variant="primary" icon={<IconRefresh size={14} />} busy={run.isPending} onClick={() => run.mutate()} data-testid="metadata-refresh-all">
            Refresh now
          </Button>
        }
      />
      {run.data ? <RefreshQueued result={run.data} /> : null}
      {run.isError ? (
        refused ? (
          <p role="alert" className="border-b border-line bg-warn-soft px-4 py-3 text-sm" data-testid="metadata-refresh-refused">
            {refreshRefusal(run.error)} Nothing was queued.
          </p>
        ) : (
          <div className="border-b border-line p-4">
            <ErrorState error={run.error} title="The refresh was not queued" />
          </div>
        )
      ) : null}
      <div className="grid grid-cols-2 gap-x-4 gap-y-5 p-4 sm:grid-cols-3 xl:grid-cols-5">
        <Stat label="Library anime" value={<span data-testid="metadata-library">{num(status.library_anime)}</span>} />
        <Stat label="With metadata" value={<span data-testid="metadata-with">{num(status.with_metadata)}</span>} tone={status.library_anime > 0 && status.with_metadata === status.library_anime ? "ok" : undefined} />
        <Stat label="Due for a refresh" value={<span data-testid="metadata-due">{num(status.due)}</span>} tone={status.due > 0 ? "warn" : undefined} hint={status.due > 0 ? "never fetched, or older than its refresh age" : "nothing is due"} />
        <Stat label="AniList records" value={num(status.anilist_records)} hint={status.anilist_enabled ? "source on" : "source off"} />
        <Stat label="ani.zip replies" value={num(status.anizip_replies)} hint={status.anizip_enabled ? "source on" : "source off"} />
      </div>
      <div className="grid grid-cols-2 gap-x-4 gap-y-5 border-t border-line p-4 sm:grid-cols-4">
        {IMAGE_STATES.map(([state, label, tone]) => {
          const n = status.images[state] ?? 0;
          return <Stat key={state} label={label} value={num(n)} tone={n > 0 ? tone : undefined} />;
        })}
      </div>
      <p className="border-t border-line px-4 py-2.5 text-xs text-faint">
        {none ? "Both sources are switched off: nothing is asked, and what is stored stays in use. " : ""}
        “Refresh now” queues the whole library in one request; the server splits it into jobs. A job asks a source again only when its stored answer has reached its refresh age, so most end without a request.
        {status.images_enabled ? "" : " Image downloads are off."}
        {status.images_enabled && !status.episode_thumbnails_enabled ? " Episode stills are off." : ""}
      </p>
    </Card>
  );
}

/** Settings → Metadata → Season posters: the operator's own TMDB key. The key is write-only. */
export function TMDBSettingsCard() {
  const q = useQuery(tmdbSettingsQuery);
  return (
    <section aria-labelledby="metadata-tmdb" className="flex flex-col gap-2" data-testid="tmdb-settings">
      <h2 id="metadata-tmdb" className="text-sm font-semibold">
        Season posters from TMDB
      </h2>
      <p className="max-w-[80ch] text-sm text-muted">
        TMDB has a poster for each season of a series and for its specials, which the other sources do not. With your own TMDB API key (free for personal use, from your TMDB account's API settings), Kura asks TMDB once a month per series and publishes those posters in the season folders; a season TMDB shares between several AniDB anime keeps the anime's own poster. Kura sends TMDB the series IDs the mapping datasets name and nothing else. Needs “Download artwork”.
      </p>
      {q.isPending ? <Loading /> : q.isError ? <ErrorState error={q.error} retry={() => void q.refetch()} /> : <TMDBForm key={JSON.stringify(q.data)} initial={q.data} />}
      <p className="text-xs text-faint">This product uses the TMDB API but is not endorsed or certified by TMDB.</p>
    </section>
  );
}

function TMDBForm({ initial }: { initial: TMDBSettings }) {
  const client = useQueryClient();
  const [enabled, setEnabled] = useState(initial.enabled);
  const [apiKey, setApiKey] = useState("");
  const put = useMutation({
    mutationFn: (body: TMDBSettingsInput) => api.put<TMDBSettings>("/settings/tmdb", { body }),
    onSuccess: (_, body) => {
      toast.ok(body.clear_api_key ? "TMDB key removed" : "TMDB settings saved");
      setApiKey("");
      return client.invalidateQueries({ queryKey: qk.tmdb });
    },
  });
  const fields = put.error instanceof ApiError ? put.error.fields : {};
  function submit(e: FormEvent) {
    e.preventDefault();
    // The key is write-only: an empty value keeps the stored one.
    const body: TMDBSettingsInput = { enabled };
    if (apiKey.trim() !== "") body.api_key = apiKey.trim();
    put.mutate(body);
  }
  return (
    <Card>
      <form onSubmit={submit} className="flex flex-col gap-3 p-4" aria-label="TMDB" inert={put.isPending}>
        <Checkbox label="Ask TMDB for season posters" hint="Off, nothing is asked; posters already downloaded stay in use." checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
        <Field label="API key or read access token" hint={initial.api_key_set ? "A key is stored. Leave empty to keep it." : "No key is stored: TMDB is not asked."} error={fields.api_key}>
          {(a) => (
            <div className="flex items-center gap-2">
              <Input {...a} type="password" value={apiKey} onChange={(e) => setApiKey(e.target.value)} autoComplete="off" placeholder={initial.api_key_set ? "••••••••" : ""} data-testid="tmdb-key" />
              {initial.api_key_set ? (
                <Button onClick={() => put.mutate({ enabled, clear_api_key: true })} data-testid="tmdb-clear-key">
                  Clear
                </Button>
              ) : null}
            </div>
          )}
        </Field>
        {put.isError && Object.keys(fields).length === 0 ? <ErrorState error={put.error} title="The TMDB settings were not saved" /> : null}
        <div>
          <Button type="submit" variant="primary" busy={put.isPending} data-testid="tmdb-save">
            Save
          </Button>
        </div>
      </form>
    </Card>
  );
}

const TEXT: Record<string, SettingText> = {
  // The one-line description of each service is the server's own, shown under the switch.
  "metadata.anilist.enabled": { title: "Use AniList" },
  "metadata.anizip.enabled": { title: "Use ani.zip" },
  "metadata.source_order": { title: "Source order" },
  "metadata.anizip.file_lookups": { title: "Ask ani.zip for file records before AniDB" },
  "metadata.anizip.files_url": { title: "ani.zip file-record API" },
  "metadata.anizip.files_daily_budget": { title: "ani.zip file-record requests per day" },
  "metadata.title_language_order": { title: "Title language order" },
  "metadata.images": { title: "Download artwork" },
  "metadata.episode_thumbnails": { title: "Download episode stills" },
  "metadata.anidb_images": { title: "Download posters from AniDB" },
  "metadata.franchise_relations": { title: "Relations that make a franchise" },
};

const SOURCES = ["metadata.anilist.enabled", "metadata.anizip.enabled", "metadata.source_order", "metadata.anizip.file_lookups", "metadata.anizip.files_url", "metadata.anizip.files_daily_budget"];
const TITLES = ["metadata.title_language_order", "metadata.franchise_relations"];
const IMAGES = ["metadata.images", "metadata.episode_thumbnails", "metadata.anidb_images"];

/** Settings → Metadata: the two account-free sources, title languages, image options and the refresh status. */
export function MetadataScreen() {
  const status = useQuery(metadataStatusQuery);
  const settings = useQuery(settingsQuery);
  return (
    <div className="flex flex-col gap-4" data-testid="metadata-settings">
      {status.isPending ? <Skeleton className="h-56" /> : status.isError ? <ErrorState error={status.error} retry={() => void status.refetch()} title="The metadata status could not be loaded" /> : <MetadataStatusCard status={status.data} />}
      {settings.isPending ? (
        <Loading />
      ) : settings.isError ? (
        <ErrorState error={settings.error} retry={() => void settings.refetch()} />
      ) : (
        <>
          <section aria-labelledby="metadata-sources" className="flex flex-col gap-2">
            <h2 id="metadata-sources" className="text-sm font-semibold">
              Sources
            </h2>
            <p className="max-w-[80ch] text-sm text-muted">
              Titles, descriptions, dates, artwork and episode details come from these two services and from AniDB when that is configured (
              <Link to="/settings/$section" params={{ section: "anidb" }} className="underline underline-offset-2 hover:text-fg">
                Settings → AniDB
              </Link>
              ), merged per field in the source order below: the first source that has a value supplies it. Neither service needs an account. Kura sends them AniDB and AniList IDs; with file records on, it also sends ani.zip the ED2K hash an index supplied for a file, and nothing else about your files.
            </p>
            <SettingsForm data={settings.data} names={SOURCES} label="Metadata sources" text={TEXT} />
          </section>
          <section aria-labelledby="metadata-titles" className="flex flex-col gap-2">
            <h2 id="metadata-titles" className="text-sm font-semibold">
              Titles and franchises
            </h2>
            <SettingsForm data={settings.data} names={TITLES} label="Titles and franchises" text={TEXT} />
          </section>
          <section aria-labelledby="metadata-images" className="flex flex-col gap-2">
            <h2 id="metadata-images" className="text-sm font-semibold">
              Images
            </h2>
            <SettingsForm data={settings.data} names={IMAGES} label="Image options" text={TEXT} />
          </section>
          <TMDBSettingsCard />
        </>
      )}
    </div>
  );
}
