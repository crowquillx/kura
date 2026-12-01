import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { api, ApiError } from "../api/client";
import { animeRelatedQuery, metadataStatusQuery, qk, settingsQuery } from "../api/queries";
import type { Anime, MetadataRefresh, MetadataStatus, Page } from "../api/types";
import { humanize, num } from "../lib/format";
import { IconRefresh } from "../ui/icons";
import { Badge, Button, Card, CardHeader, ErrorState, Loading, Progress, Skeleton, Stat } from "../ui/primitives";
import { toast } from "../ui/Toast";
import { SettingsForm, type SettingText } from "./settingsForm";

const SOURCE_NAMES: Record<string, string> = { anilist: "AniList", "ani.zip": "ani.zip", anizip: "ani.zip", anidb: "AniDB", dataset: "datasets" };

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

/** The relations of an anime and the franchise they put it in. Empty until metadata was fetched. */
export function RelatedPanel({ animeId }: { animeId: number }) {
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
        <span className="tnum">AniDB {d.franchise_id}</span>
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
    </div>
  );
}

const IMAGE_STATES: [state: string, label: string, tone?: "warn" | "danger"][] = [
  ["ok", "Images cached"],
  ["pending", "Images waiting"],
  ["failed", "Images failed", "danger"],
  ["refused", "Images refused", "warn"],
];

const REFRESH_MAX = 500;

/**
 * "Refresh now": the API has no route for the whole library, so this queues
 * one refresh per library anime, one request after another.
 */
function useRefreshAll() {
  const client = useQueryClient();
  const [progress, setProgress] = useState<{ done: number; total: number } | null>(null);
  const run = useMutation({
    mutationFn: async () => {
      const page = await api.get<Page<Anime>>("/anime", { query: { limit: REFRESH_MAX, offset: 0, sort: "title" } });
      const targets = page.items.filter((a) => !a.provisional);
      let queued = 0;
      let already = 0;
      let refused = 0;
      setProgress({ done: 0, total: targets.length });
      for (const [i, a] of targets.entries()) {
        try {
          const r = await api.post<MetadataRefresh>("/anime/{id}/refresh-metadata", { params: { id: a.id }, body: {} });
          if (r.created) queued++;
          else already++;
        } catch (e) {
          // No source to ask is the same answer for every anime: stop at once.
          if (e instanceof ApiError && e.code === "anidb_not_configured") throw e;
          refused++;
        }
        setProgress({ done: i + 1, total: targets.length });
      }
      return { queued, already, refused, total: targets.length, more: page.total > page.items.length };
    },
    onSuccess: (r) => {
      toast.ok(
        r.total === 0 ? "No anime to refresh" : `${num(r.queued)} ${r.queued === 1 ? "refresh" : "refreshes"} queued`,
        [r.already > 0 ? `${num(r.already)} already queued` : "", r.refused > 0 ? `${num(r.refused)} refused` : "", r.more ? `only the first ${REFRESH_MAX} anime were asked for` : ""].filter(Boolean).join(" · ") || undefined,
      );
      void client.invalidateQueries({ queryKey: qk.jobs });
      void client.invalidateQueries({ queryKey: qk.metadata });
    },
    onError: (e) => toast.error(refreshRefusal(e), e),
    onSettled: () => setProgress(null),
  });
  return { run, progress };
}

export function MetadataStatusCard({ status }: { status: MetadataStatus }) {
  const { run, progress } = useRefreshAll();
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
      {progress ? (
        <div className="flex flex-col gap-1.5 border-b border-line px-4 py-3" role="status">
          <p className="text-xs text-muted tnum">
            Queueing refreshes: {num(progress.done)} of {num(progress.total)}
          </p>
          <Progress value={progress.done} max={progress.total} label="Refreshes queued" />
        </div>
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
        “Refresh now” queues one job per library anime (at most {REFRESH_MAX}). A job asks a source again only when its stored answer has reached its refresh age, so most end without a request.
        {status.images_enabled ? "" : " Image downloads are off."}
        {status.images_enabled && !status.episode_thumbnails_enabled ? " Episode stills are off." : ""}
      </p>
    </Card>
  );
}

const TEXT: Record<string, SettingText> = {
  // The one-line description of each service is the server's own, shown under the switch.
  "metadata.anilist.enabled": { title: "Use AniList" },
  "metadata.anizip.enabled": { title: "Use ani.zip" },
  "metadata.title_language_order": { title: "Title language order" },
  "metadata.images": { title: "Download artwork" },
  "metadata.episode_thumbnails": { title: "Download episode stills" },
  "metadata.anidb_images": { title: "Download posters from AniDB" },
  "metadata.franchise_relations": { title: "Relations that make a franchise" },
};

const SOURCES = ["metadata.anilist.enabled", "metadata.anizip.enabled"];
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
              Titles, descriptions, dates, artwork and episode details come from these two services, merged per field behind AniDB when that is configured (
              <Link to="/settings/$section" params={{ section: "anidb" }} className="underline underline-offset-2 hover:text-fg">
                Settings → AniDB
              </Link>
              ). Neither needs an account. Kura sends them AniDB and AniList IDs and nothing about your files.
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
        </>
      )}
    </div>
  );
}
