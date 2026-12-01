import { keepPreviousData, queryOptions } from "@tanstack/react-query";
import { api } from "./client";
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
  indexers: ["indexers"] as const,
  backends: ["backends"] as const,
  backendAudit: ["backend-audit"] as const,
  profiles: ["quality-profiles"] as const,
  monitors: ["monitors"] as const,
  acquisitions: ["acquisitions"] as const,
  blocklist: ["blocklist"] as const,
  rss: ["rss"] as const,
  seadex: ["seadex"] as const,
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
  limit: number;
  offset: number;
}

export const animeListQuery = (p: AnimeListParams) =>
  queryOptions({
    queryKey: [...qk.anime, "list", p] as const,
    queryFn: ({ signal }) => api.get<T.Page<T.Anime>>("/anime", { query: { ...p }, signal }),
    placeholderData: keepPreviousData,
  });

export const animeDetailQuery = (id: number) =>
  queryOptions({
    queryKey: [...qk.anime, "detail", id] as const,
    queryFn: ({ signal }) => api.get<T.AnimeDetail>("/anime/{id}", { params: { id }, signal }),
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

/** The whole review queue. The API caps a page at 500 items. */
export const REVIEW_PAGE = 500;
export const reviewQueueQuery = (reason: string | undefined) =>
  identificationListQuery({ status: "review", reason, limit: REVIEW_PAGE, offset: 0 });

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

export const jobsQuery = (p: JobListParams) =>
  queryOptions({
    queryKey: [...qk.jobs, "list", p] as const,
    queryFn: ({ signal }) => api.get<T.Page<T.Job>>("/jobs", { query: { ...p }, signal }),
    placeholderData: keepPreviousData,
    // The event log has no job-state events, so a list that shows a queued
    // or running job is polled until it settles.
    refetchInterval: (q) => (q.state.data?.items.some((j) => ACTIVE.has(j.state)) ? 1500 : false),
  });

export const jobQuery = (id: number | null) =>
  queryOptions({
    queryKey: [...qk.jobs, "detail", id] as const,
    queryFn: ({ signal }) => api.get<T.Job>("/jobs/{id}", { params: { id: id ?? 0 }, signal }),
    enabled: id !== null,
    refetchInterval: (q) => (q.state.data && ACTIVE.has(q.state.data.state) ? 1000 : false),
  });

export const settingsQuery = queryOptions({
  queryKey: qk.settings,
  queryFn: ({ signal }) => api.get<T.Settings>("/settings", { signal }),
});

export const mediaServerQuery = queryOptions({
  queryKey: qk.mediaServer,
  queryFn: ({ signal }) => api.get<T.MediaServer>("/settings/media-server", { signal }),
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

export interface AcquisitionListParams {
  state?: T.AcquisitionState | undefined;
  aid?: number | undefined;
  limit: number;
  offset: number;
}

export const acquisitionsQuery = (p: AcquisitionListParams) =>
  queryOptions({
    queryKey: [...qk.acquisitions, "list", p] as const,
    queryFn: ({ signal }) => api.get<T.AcquisitionPage>("/acquisitions", { query: { ...p }, signal }),
    placeholderData: keepPreviousData,
  });

export const acquisitionQuery = (id: number) =>
  queryOptions({
    queryKey: [...qk.acquisitions, "detail", id] as const,
    queryFn: ({ signal }) => api.get<T.AcquisitionDetail>("/acquisitions/{id}", { params: { id }, signal }),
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
  refetchInterval: (q) => (q.state.data?.last_job && ACTIVE.has(q.state.data.last_job.state) ? 1500 : false),
});

/**
 * Cache misses of the last day, counted from the event log: `not_cached` is
 * a state an acquisition passes through, so no list of acquisitions holds
 * it for long. `complete` is false when the page of events was full before
 * it reached a day back; the count is then a lower bound.
 */
export const DAY_MS = 86_400_000;
export const notCachedQuery = queryOptions({
  queryKey: [...qk.acquisitions, "not-cached-day"] as const,
  queryFn: async ({ signal }) => {
    const page = await api.get<T.Page<T.EventRow>>("/events", { query: { kind: "acquisition.transition", limit: 500, order: "desc" }, signal });
    return countNotCached(page.items, Date.now(), 500);
  },
});

export function countNotCached(events: T.EventRow[], now: number, pageSize: number): { count: number; complete: boolean } {
  const since = now - DAY_MS;
  let count = 0;
  let reachedBack = events.length < pageSize;
  for (const e of events) {
    if (new Date(e.ts).getTime() < since) {
      reachedBack = true;
      continue;
    }
    if (e.payload?.to === "not_cached") count++;
  }
  return { count, complete: reachedBack };
}
