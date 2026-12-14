import { infiniteQueryOptions, keepPreviousData, queryOptions } from "@tanstack/react-query";
import { api } from "./client";
import { streamIsOpen } from "./live";
import type * as T from "./types";

/**
 * Query keys. The first element is the resource family; the event stream
 * invalidates by family (see events.ts).
 */
export const qk = {
  setup: ["setup"] as const,
  me: ["me"] as const,
  health: ["health"] as const,
  apiKeys: ["api-keys"] as const,
  dashboard: ["dashboard"] as const,
  anime: ["anime"] as const,
  assets: ["assets"] as const,
  identifications: ["identifications"] as const,
  findings: ["source-findings"] as const,
  rules: ["match-rules"] as const,
  mapping: ["mapping"] as const,
  storage: ["storage"] as const,
  presentations: ["presentations"] as const,
  datasets: ["datasets"] as const,
  jobs: ["jobs"] as const,
  events: ["events"] as const,
  settings: ["settings"] as const,
  mediaServer: ["media-server"] as const,
  tmdb: ["tmdb-settings"] as const,
  indexers: ["indexers"] as const,
  backends: ["backends"] as const,
  backendAudit: ["backend-audit"] as const,
  profiles: ["quality-profiles"] as const,
  monitors: ["monitors"] as const,
  acquisitions: ["acquisitions"] as const,
  blocklist: ["blocklist"] as const,
  rss: ["rss"] as const,
  seadex: ["seadex"] as const,
  ownership: ["ownership"] as const,
  metadata: ["metadata"] as const,
  anidb: ["anidb"] as const,
  backups: ["backups"] as const,
  webhooks: ["webhooks"] as const,
  anilist: ["anilist"] as const,
  calendar: ["calendar"] as const,
  animeHistory: ["anime-history"] as const,
};

export const setupStatusQuery = queryOptions({
  queryKey: qk.setup,
  queryFn: ({ signal }) => api.get<{ needs_setup: boolean; token_required?: boolean }>("/setup/status", { signal }),
  staleTime: 0,
});

export const meQuery = queryOptions({
  queryKey: qk.me,
  queryFn: ({ signal }) => api.get<{ user: T.User; auth: "session" | "api_key" }>("/auth/me", { signal }),
  staleTime: 60_000,
  retry: false,
});

export const healthQuery = queryOptions({
  queryKey: qk.health,
  queryFn: ({ signal }) => api.get<T.Health>("/health", { signal }),
  staleTime: 30_000,
});

export const apiKeysQuery = queryOptions({
  queryKey: qk.apiKeys,
  queryFn: ({ signal }) => api.get<T.ItemList<T.ApiKey>>("/auth/api-keys", { signal }),
});

export const dashboardQuery = queryOptions({
  queryKey: qk.dashboard,
  queryFn: ({ signal }) => api.get<T.Dashboard>("/dashboard", { signal }),
});

export interface AnimeListParams {
  q?: string;
  has_review?: boolean;
  incomplete?: boolean;
  sort?: string;
  monitored?: boolean | undefined;
  profile_id?: number | undefined;
  type?: string | undefined;
  airing?: T.AiringStatus | undefined;
  limit: number;
  offset: number;
}

export const animeListQuery = (p: AnimeListParams) =>
  queryOptions({
    queryKey: [...qk.anime, "list", p] as const,
    queryFn: ({ signal }) => api.get<T.AnimeListPage>("/anime", { query: { ...p }, signal }),
    placeholderData: keepPreviousData,
  });

/** The catalogue search of the Add page. AniList is asked only when `online` is set. */
export const catalogSearchQuery = (q: string, online: boolean) =>
  queryOptions({
    queryKey: [...qk.anime, "catalog", q, online] as const,
    queryFn: ({ signal }) => api.get<T.CatalogSearch>("/catalog/search", { query: { q, ...(online ? { online: true } : {}), limit: 40 }, signal }),
    enabled: q.trim().length >= 2,
    placeholderData: keepPreviousData,
    staleTime: 60_000,
    retry: false,
  });

export const animeDetailQuery = (id: number) =>
  queryOptions({
    queryKey: [...qk.anime, "detail", id] as const,
    queryFn: ({ signal }) => api.get<T.AnimeDetail>("/anime/{id}", { params: { id }, signal }),
  });

export const animeHistoryQuery = (id: number, limit: number, offset: number) =>
  queryOptions({
    queryKey: [...qk.animeHistory, id, limit, offset] as const,
    queryFn: ({ signal }) => api.get<T.Page<T.AnimeHistoryEntry>>("/anime/{id}/history", { params: { id }, query: { limit, offset }, signal }),
    placeholderData: keepPreviousData,
  });

/**
 * A library anime by its AniDB ID. 404 means the library does not hold it,
 * which is an answer and is not asked again: `retry` is off and the error
 * stays cached like data. Use `useAnimeByAid` for the common reading.
 */
export const animeByAidQuery = (aid: number) =>
  queryOptions({
    queryKey: [...qk.anime, "by-aid", aid] as const,
    queryFn: ({ signal }) => api.get<T.AnimeDetail>("/anime/by-aid/{aid}", { params: { aid }, signal }),
    enabled: Number.isInteger(aid) && aid > 0,
    retry: false,
    staleTime: 60_000,
  });

export const animeRelatedQuery = (id: number) =>
  queryOptions({
    queryKey: [...qk.anime, "related", id] as const,
    queryFn: ({ signal }) => api.get<T.AnimeRelated>("/anime/{id}/related", { params: { id }, signal }),
  });

export const ownershipConflictsQuery = (relation: "same" | "franchise" | undefined, limit: number, offset: number) =>
  queryOptions({
    queryKey: [...qk.ownership, "conflicts", relation ?? null, limit, offset] as const,
    queryFn: ({ signal }) => api.get<T.OwnershipConflictPage>("/ownership/conflicts", { query: { relation, limit, offset }, signal }),
    placeholderData: keepPreviousData,
  });

export const metadataStatusQuery = queryOptions({
  queryKey: [...qk.metadata, "status"] as const,
  queryFn: ({ signal }) => api.get<T.MetadataStatus>("/metadata/status", { signal }),
});

export const anidbSettingsQuery = queryOptions({
  queryKey: [...qk.anidb, "settings"] as const,
  queryFn: ({ signal }) => api.get<T.AniDBSettings>("/settings/anidb", { signal }),
});

/** Reading the status sends nothing to AniDB; the limiter clocks move, so it is read again every half minute while shown. */
export const anidbStatusQuery = queryOptions({
  queryKey: [...qk.anidb, "status"] as const,
  queryFn: ({ signal }) => api.get<T.AniDBStatus>("/anidb/status", { signal }),
  refetchInterval: 30_000,
});

export const backupsQuery = queryOptions({
  queryKey: [...qk.backups, "list"] as const,
  queryFn: ({ signal }) => api.get<T.BackupList>("/backups", { signal }),
});

export const presentationShowsQuery = (id: number) =>
  queryOptions({
    queryKey: [...qk.presentations, "shows", id] as const,
    queryFn: ({ signal }) => api.get<T.ItemList<T.PresentationShow>>("/presentations/{id}/shows", { params: { id }, signal }),
    retry: false,
  });

export const assetQuery = (id: number) =>
  queryOptions({
    queryKey: [...qk.assets, "detail", id] as const,
    queryFn: ({ signal }) => api.get<T.AssetDetail>("/assets/{id}", { params: { id }, signal }),
  });

export interface IdentificationListParams {
  status?: T.IdentificationStatus;
  reason?: string;
  limit: number;
  offset: number;
}

export const identificationListQuery = (p: IdentificationListParams) =>
  queryOptions({
    queryKey: [...qk.identifications, "list", p] as const,
    queryFn: ({ signal }) => api.get<T.IdentificationPage>("/identifications", { query: { ...p }, signal }),
    placeholderData: keepPreviousData,
  });

export interface ReviewQueueParams {
  reason?: string | undefined;
  /** With `root_id`: only the files of one release folder. */
  release_folder?: string | undefined;
  root_id?: number | undefined;
}

/**
 * The review queue, a page at a time by cursor: a page starts after the last
 * item of the one before, in the list's own order, so nothing is skipped when
 * earlier items leave the queue and there is no upper bound.
 */
export const REVIEW_PAGE = 100;
export const reviewQueueQuery = (p: ReviewQueueParams) =>
  infiniteQueryOptions({
    queryKey: [...qk.identifications, "queue", { reason: p.reason ?? null, release_folder: p.release_folder ?? null, root_id: p.root_id ?? null }] as const,
    queryFn: ({ pageParam, signal }) =>
      api.get<T.IdentificationPage>("/identifications", {
        query: { status: "review", reason: p.reason, release_folder: p.release_folder, root_id: p.release_folder ? p.root_id : undefined, limit: REVIEW_PAGE, cursor: pageParam },
        signal,
      }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
  });

/** Decisions a person made, newest first: the items an undo applies to. */
export const decidedQuery = (status: "confirmed" | "rejected" | "ignored", limit: number, offset: number) =>
  queryOptions({
    queryKey: [...qk.identifications, "decided", status, limit, offset] as const,
    queryFn: ({ signal }) => api.get<T.IdentificationPage>("/identifications", { query: { status, limit, offset }, signal }),
    placeholderData: keepPreviousData,
  });

export const identificationQuery = (id: number) =>
  queryOptions({
    queryKey: [...qk.identifications, "detail", id] as const,
    queryFn: ({ signal }) => api.get<T.Identification>("/identifications/{id}", { params: { id }, signal }),
  });

export const candidatesQuery = (id: number, q: string) =>
  queryOptions({
    queryKey: [...qk.identifications, "candidates", id, q] as const,
    queryFn: ({ signal }) =>
      api.get<T.CandidateSearch>("/identifications/{id}/candidates", { params: { id }, query: { q }, signal }),
    staleTime: 60_000,
    placeholderData: keepPreviousData,
  });

export const sourceFindingsQuery = (resolved: boolean | undefined, limit: number, offset: number) =>
  queryOptions({
    queryKey: [...qk.findings, "list", resolved ?? null, limit, offset] as const,
    queryFn: ({ signal }) => api.get<T.SourceFindingPage>("/source-findings", { query: { resolved, limit, offset }, signal }),
    placeholderData: keepPreviousData,
  });

export const matchRulesQuery = queryOptions({
  queryKey: [...qk.rules, "list"] as const,
  queryFn: ({ signal }) => api.get<T.Page<T.MatchRule>>("/match-rules", { query: { limit: 500 }, signal }),
});

export type LookupParams = Record<string, string | number | undefined>;

export const mappingLookupQuery = (p: LookupParams | null) =>
  queryOptions({
    queryKey: [...qk.mapping, "lookup", p] as const,
    queryFn: ({ signal }) => api.get<T.LookupResult>("/mapping/lookup", { query: p ?? {}, signal }),
    enabled: p !== null,
    retry: false,
  });

export const mappingConflictsQuery = (aid: number | undefined, limit: number, offset: number) =>
  queryOptions({
    queryKey: [...qk.mapping, "conflicts", aid ?? null, limit, offset] as const,
    queryFn: ({ signal }) =>
      api.get<T.Page<T.MappingConflict>>("/mapping/conflicts", { query: { aid, limit, offset }, signal }),
    placeholderData: keepPreviousData,
    retry: false,
  });

export const overridesQuery = queryOptions({
  queryKey: [...qk.mapping, "overrides"] as const,
  queryFn: ({ signal }) => api.get<T.ItemList<T.MappingOverride>>("/mapping/overrides", { signal }),
});

export const storageRootsQuery = queryOptions({
  queryKey: [...qk.storage, "roots"] as const,
  queryFn: ({ signal }) => api.get<T.ItemList<T.StorageRoot>>("/storage/roots", { signal }),
});

/**
 * One folder of a storage root, listed for a manual import. Not under
 * qk.storage: a scan's event need not list a remote folder again.
 */
export const rootListingQuery = (id: number, path: string) =>
  queryOptions({
    queryKey: ["import", "browse", id, path] as const,
    queryFn: ({ signal }) => api.get<T.RootListing>("/storage/roots/{id}/browse", { params: { id }, query: { path }, signal }),
    staleTime: 30_000,
  });

export const rootHealthQuery = (id: number) =>
  queryOptions({
    queryKey: [...qk.storage, "health", id] as const,
    queryFn: ({ signal }) => api.get<T.RootHealth>("/storage/roots/{id}/health", { params: { id }, signal }),
    staleTime: 15_000,
  });

export const presentationsQuery = queryOptions({
  queryKey: qk.presentations,
  queryFn: ({ signal }) => api.get<T.ItemList<T.Presentation>>("/presentations", { signal }),
});

export const datasetsQuery = queryOptions({
  queryKey: qk.datasets,
  queryFn: ({ signal }) => api.get<T.Datasets>("/datasets", { signal }),
});

export interface JobListParams {
  state?: T.JobState;
  kind?: string;
  limit: number;
  offset: number;
}

const ACTIVE: ReadonlySet<string> = new Set(["queued", "running"]);

/**
 * Job lists are kept current by `job.state` messages of the event stream
 * (events.ts), not by polling. Only while the stream is not connected, and
 * something shown is still queued or running, is the list read every few
 * seconds, so a page behind a broken stream does not sit still.
 */
export const FALLBACK_POLL_MS = 5000;
export function fallbackPoll(active: boolean): number | false {
  return active && !streamIsOpen() ? FALLBACK_POLL_MS : false;
}

export const jobsQuery = (p: JobListParams) =>
  queryOptions({
    queryKey: [...qk.jobs, "list", p] as const,
    queryFn: ({ signal }) => api.get<T.Page<T.Job>>("/jobs", { query: { ...p }, signal }),
    placeholderData: keepPreviousData,
    refetchInterval: (q) => fallbackPoll(q.state.data?.items.some((j) => ACTIVE.has(j.state)) ?? false),
  });

/** GET /system/tasks. Under the jobs family, so a job's state change reads it again. */
export const systemTasksQuery = queryOptions({
  queryKey: [...qk.jobs, "system-tasks"] as const,
  queryFn: ({ signal }) => api.get<T.ItemList<T.SystemTask>>("/system/tasks", { signal }),
});

export const jobQuery = (id: number | null) =>
  queryOptions({
    queryKey: [...qk.jobs, "detail", id] as const,
    queryFn: ({ signal }) => api.get<T.Job>("/jobs/{id}", { params: { id: id ?? 0 }, signal }),
    enabled: id !== null,
    refetchInterval: (q) => fallbackPoll(q.state.data !== undefined && ACTIVE.has(q.state.data.state)),
  });

/** Every kind of event the server writes, and any other the log holds, with counts. */
export const eventKindsQuery = queryOptions({
  queryKey: [...qk.events, "kinds"] as const,
  queryFn: ({ signal }) => api.get<T.ItemList<T.EventKind>>("/events/kinds", { signal }),
  staleTime: 30_000,
});

export const settingsQuery = queryOptions({
  queryKey: qk.settings,
  queryFn: ({ signal }) => api.get<T.Settings>("/settings", { signal }),
});

export const mediaServerQuery = queryOptions({
  queryKey: qk.mediaServer,
  queryFn: ({ signal }) => api.get<T.MediaServer>("/settings/media-server", { signal }),
});

export const tmdbSettingsQuery = queryOptions({
  queryKey: qk.tmdb,
  queryFn: ({ signal }) => api.get<T.TMDBSettings>("/settings/tmdb", { signal }),
});

/* ---------- acquisition ---------- */

export const indexersQuery = queryOptions({
  queryKey: [...qk.indexers, "list"] as const,
  queryFn: ({ signal }) => api.get<T.ItemList<T.Indexer>>("/indexers", { signal }),
});

export const indexerCapsQuery = (id: number | null) =>
  queryOptions({
    queryKey: [...qk.indexers, "caps", id] as const,
    queryFn: ({ signal }) => api.get<T.IndexerCaps>("/indexers/{id}/capabilities", { params: { id: id ?? 0 }, signal }),
    enabled: id !== null,
    retry: false,
    staleTime: 60_000,
  });

export const backendsQuery = queryOptions({
  queryKey: [...qk.backends, "list"] as const,
  queryFn: ({ signal }) => api.get<T.ItemList<T.Backend> & { kinds: T.BackendKind[] }>("/backends", { signal }),
});

export const backendAuditQuery = queryOptions({
  queryKey: [...qk.backendAudit, 200] as const,
  queryFn: ({ signal }) => api.get<T.ItemList<T.BackendAuditRow>>("/backend-audit", { query: { limit: 200 }, signal }),
});

export const profilesQuery = queryOptions({
  queryKey: [...qk.profiles, "list"] as const,
  queryFn: ({ signal }) => api.get<T.ItemList<T.QualityProfile>>("/quality-profiles", { signal }),
});

export const profileDefaultQuery = queryOptions({
  queryKey: [...qk.profiles, "default"] as const,
  queryFn: ({ signal }) => api.get<T.ProfileDefault>("/quality-profiles/default", { signal }),
  staleTime: Infinity,
});

export const seadexQuery = queryOptions({
  queryKey: qk.seadex,
  queryFn: ({ signal }) => api.get<T.SeaDexConfig>("/settings/seadex", { signal }),
});

export const monitorsQuery = queryOptions({
  queryKey: [...qk.monitors, "list"] as const,
  queryFn: ({ signal }) => api.get<T.MonitorList>("/monitors", { signal }),
});

export const wantedQuery = (monitorId: number) =>
  queryOptions({
    queryKey: [...qk.monitors, "wanted", monitorId] as const,
    queryFn: ({ signal }) => api.get<T.Wanted>("/monitors/{id}/wanted", { params: { id: monitorId }, signal }),
    retry: false,
  });

export interface WantedAllParams {
  kind?: T.WantedKind | undefined;
  page?: number | undefined;
  page_size?: number | undefined;
}

/** GET /wanted: one request for what every monitor wants. */
export const wantedAllQuery = (p: WantedAllParams = {}) =>
  queryOptions({
    queryKey: [...qk.monitors, "wanted-all", p.kind ?? "all", p.page ?? 1, p.page_size ?? 100] as const,
    queryFn: ({ signal }) => api.get<T.WantedAll>("/wanted", { query: { kind: p.kind, page: p.page, page_size: p.page_size }, signal }),
    retry: false,
    placeholderData: keepPreviousData,
  });

/** GET /calendar for a range of dates, both included. */
export const calendarQuery = (start: string, end: string, monitoredOnly: boolean) =>
  queryOptions({
    queryKey: [...qk.calendar, start, end, monitoredOnly] as const,
    queryFn: ({ signal }) => api.get<T.Calendar>("/calendar", { query: { start, end, monitored_only: monitoredOnly || undefined }, signal }),
    placeholderData: keepPreviousData,
  });

export interface AcquisitionListParams {
  state?: T.AcquisitionState | undefined;
  aid?: number | undefined;
  /** Only what is on its way or waits for a person. */
  queue?: boolean | undefined;
  limit: number;
  offset: number;
}

/**
 * Progress is not an event: a backend's progress reaches Kura only through
 * the engine's own polls. While something shown is on its way the list is
 * read again at this interval, which asks Kura, never the backend.
 */
export const QUEUE_REFRESH_MS = 15_000;

export const acquisitionsQuery = (p: AcquisitionListParams) =>
  queryOptions({
    queryKey: [...qk.acquisitions, "list", p] as const,
    queryFn: ({ signal }) => api.get<T.AcquisitionPage>("/acquisitions", { query: { ...p }, signal }),
    placeholderData: keepPreviousData,
    refetchInterval: (q) => (q.state.data?.items.some((a) => a.in_flight) ? QUEUE_REFRESH_MS : false),
  });

export const acquisitionQuery = (id: number) =>
  queryOptions({
    queryKey: [...qk.acquisitions, "detail", id] as const,
    queryFn: ({ signal }) => api.get<T.AcquisitionDetail>("/acquisitions/{id}", { params: { id }, signal }),
  });

export const assignmentQuery = (id: number, includeIdentified: boolean) =>
  queryOptions({
    queryKey: [...qk.acquisitions, "assignment", id, includeIdentified] as const,
    queryFn: ({ signal }) =>
      api.get<T.AcquisitionAssignment>("/acquisitions/{id}/assignment", { params: { id }, query: includeIdentified ? { include_identified: true } : {}, signal }),
  });

export const blocklistQuery = (limit: number, offset: number) =>
  queryOptions({
    queryKey: [...qk.blocklist, "list", limit, offset] as const,
    queryFn: ({ signal }) => api.get<T.Page<T.BlocklistEntry>>("/blocklist", { query: { limit, offset }, signal }),
    placeholderData: keepPreviousData,
  });

export const rssQuery = queryOptions({
  queryKey: qk.rss,
  queryFn: ({ signal }) => api.get<T.RssStatus>("/rss", { signal }),
  refetchInterval: (q) => fallbackPoll(q.state.data?.last_job !== null && q.state.data?.last_job !== undefined && ACTIVE.has(q.state.data.last_job.state)),
});

/* ---------- webhooks ---------- */

export const webhooksQuery = queryOptions({
  queryKey: [...qk.webhooks, "list"] as const,
  queryFn: ({ signal }) => api.get<T.ItemList<T.Webhook>>("/webhooks", { signal }),
});

export const webhookKindsQuery = queryOptions({
  queryKey: [...qk.webhooks, "kinds"] as const,
  queryFn: ({ signal }) => api.get<T.WebhookKinds>("/webhooks/kinds", { signal }),
  staleTime: Infinity,
});

export const WEBHOOK_DELIVERIES_POLL_MS = 10_000;

/** The messages of one webhook, newest first. Read again every ten seconds while one of those shown is still pending. */
export const webhookDeliveriesQuery = (id: number, status: T.WebhookDeliveryStatus | undefined, limit: number, offset: number) =>
  queryOptions({
    queryKey: [...qk.webhooks, "deliveries", id, status ?? null, limit, offset] as const,
    queryFn: ({ signal }) => api.get<T.Page<T.WebhookDelivery>>("/webhooks/{id}/deliveries", { params: { id }, query: { status, limit, offset }, signal }),
    placeholderData: keepPreviousData,
    refetchInterval: (q) => (q.state.data?.items.some((d) => d.status === "pending") ? WEBHOOK_DELIVERIES_POLL_MS : false),
  });

/* ---------- AniList account ---------- */

export const anilistSettingsQuery = queryOptions({
  queryKey: [...qk.anilist, "settings"] as const,
  queryFn: ({ signal }) => api.get<T.AniListSettings>("/settings/anilist", { signal }),
});

export const anilistUnmappedQuery = (limit: number, offset: number) =>
  queryOptions({
    queryKey: [...qk.anilist, "entries", "unmapped", limit, offset] as const,
    queryFn: ({ signal }) => api.get<T.Page<T.AniListEntry>>("/anilist/entries", { query: { mapped: false, limit, offset }, signal }),
    placeholderData: keepPreviousData,
  });

export const anilistSuggestionsQuery = queryOptions({
  queryKey: [...qk.anilist, "suggestions"] as const,
  queryFn: ({ signal }) => api.get<T.AniListSuggestions>("/anilist/suggestions", { signal }),
});
