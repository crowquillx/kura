/**
 * Response shapes the interface relies on.
 *
 * `schema.d.ts` is generated from api/openapi.yaml, whose schemas mark almost
 * nothing as required and leave many bodies as a bare `object`. The types
 * here are the shapes the handlers in internal/api actually write, checked
 * against a running server. Where the document has a schema, the type is
 * derived from it so that a renamed field breaks the build.
 */
import type { components } from "./schema";

type S = components["schemas"];
type Req<T> = { [K in keyof T]-?: T[K] };

export type EpisodeKind = S["EpisodeKind"];
export type IdentificationStatus = S["IdentificationStatus"];
export type JobState = S["JobState"];
export type Tier = "verified" | "matched" | "inferred" | "weak";
export type Verdict = "supports" | "conflicts" | "neutral";

export interface Page<T> {
  items: T[];
  total: number;
  limit: number;
  offset: number;
}

export interface ItemList<T> {
  items: T[];
  total: number;
}

export type User = Req<S["User"]>;
export type ApiKey = Req<S["APIKey"]>;
export type ApiKeyCreated = ApiKey & { key: string };

export interface Health {
  status: "ok" | "unavailable";
  db: "ok" | "error";
  datasets: { loaded: boolean; sources: string[] | null };
  anidb?: { state: AniDBState; banned: boolean; backoff_until: string | null };
  /** Profiles that take their scoring from a Sonarr instance, and those whose last sync failed. */
  arr?: { synced_profiles: number; failing: number };
  version: string;
  commit?: string;
  build_date?: string;
}

export interface EventRow {
  id: number;
  ts: string;
  kind: string;
  payload: Record<string, unknown> | null;
}

/** GET /events/kinds: a kind of event, with how many rows of it the log holds. */
export interface EventKind {
  kind: string;
  /** Empty for a kind this build does not know. */
  description: string;
  known: boolean;
  count: number;
  last_event_id: number;
}

/** The payload of a `job.state` stream message. It is not a row of the event log. */
export interface JobChange {
  job_id: number;
  kind: string;
  state: JobState;
  attempts: number;
  updated_at: string;
  has_error: boolean;
}

export interface EpisodeRef {
  aid: number;
  kind: EpisodeKind;
  number: number;
}

export type EpisodeInput = S["EpisodeInput"];

/* ---------- library ---------- */

export type Anime = Req<S["Anime"]> & {
  created_at: string;
  /** The title in the preferred language; null or empty until metadata was fetched. */
  preferred_title: string | null;
  description: string | null;
  /** A same-origin path to the cached poster. It answers 404 until the image is cached. */
  poster_url: string | null;
  /** Which source filled which field. */
  metadata_sources: Record<string, string> | null;
};

export type AiringStatus = "airing" | "finished" | "upcoming" | "unknown";

/** GET /anime adds the monitor, whether the anime airs, and when its next episode does. */
export interface AnimeListItem extends Anime {
  monitor: { id: number; enabled: boolean; mode: MonitorMode; profile_id: number } | null;
  airing: AiringStatus;
  /** The earliest stored episode air date from today on. */
  next_air_date: string | null;
}

export interface AnimeListPage extends Page<AnimeListItem> {
  /** Every type the library holds, whatever the filter. */
  types: string[];
}

/** The body of POST /monitors/bulk. */
export type BulkMonitorAction = "monitor" | "unmonitor" | "set_profile" | "set_mode" | "search";

export interface BulkMonitorResult {
  action: BulkMonitorAction;
  results: { aid: number; ok: boolean; code: string; message: string; monitor_id: number | null }[];
  succeeded: number;
  failed: number;
}

/** The name to show for an anime: the preferred-language title when there is one. */
export function displayTitle(a: Pick<Anime, "title" | "preferred_title">): string {
  return a.preferred_title || a.title;
}

export const PROVISIONAL_TYPES = ["TV", "Movie", "OVA", "ONA", "Special", "Music Video", "Other"] as const;
export type ProvisionalType = (typeof PROVISIONAL_TYPES)[number];

/** Body of POST /identifications/{id}/confirm. */
export interface ConfirmBody {
  episodes?: EpisodeInput[];
  note?: string;
  remember?: boolean;
  /** For a show the datasets do not know. Episodes then carry kind and number only. */
  provisional?: { title: string; type: ProvisionalType; episode_count?: number };
}

export type SourceFinding = Req<S["SourceFinding"]>;
export type MatchRule = Req<S["MatchRule"]>;

export interface SourceFindingPage extends Page<SourceFinding> {
  open: number;
}

export interface AnimeTitle {
  lang: string;
  type: string;
  value: string;
}

export interface AnimeLink {
  provider: string;
  obj_kind: string;
  external_id: string;
  source: string;
}

export interface EpisodeAsset {
  asset_id: number;
  identification_id: number;
  rel_path: string;
  size: number;
  state: string;
  status: IdentificationStatus;
  tier: Tier;
  confidence: number;
  manual: boolean;
  percent_start: number;
  percent_end: number;
  published: boolean;
  release_version: number;
  resolution: number;
  storage_root: string;
  storage_root_id: number;
  /** From the release attributes; null when no profile judged the file. */
  release_group?: string | null;
  /** The source tier, such as `bd` or `web_dl`. */
  source?: string | null;
  /** The score under the profile in `AnimeDetail.quality`. */
  quality_score?: number | null;
  meets_cutoff?: boolean | null;
}

export interface PublishedLink {
  presentation_id: number;
  rel_path: string;
  target: string;
  asset_id: number;
}

export interface Episode {
  episode_id: number | null;
  anidb_eid: number | null;
  kind: EpisodeKind;
  number: number;
  label: string;
  title: string | null;
  /** The title by `metadata.title_language_order`; absent or null until metadata was fetched. */
  preferred_title?: string | null;
  titles?: Record<string, string> | null;
  air_date?: string | null;
  length_minutes?: number | null;
  summary?: string | null;
  /** The still, from Kura's image cache; null (or absent) until it was downloaded. */
  still_url?: string | null;
  available: boolean;
  /** The anime's monitor wants a better file of the episode. */
  upgrade_wanted?: boolean;
  assets: EpisodeAsset[];
  published: PublishedLink[];
  alternates: number[];
}

/** The profile that judges an anime's files: the monitor's, or the default one. */
export type AnimeQuality = Req<S["AnimeQuality"]>;

export interface AnimeDetail extends Anime {
  titles: AnimeTitle[];
  links: AnimeLink[];
  episodes: Episode[];
  /** Null for a provisional anime. */
  quality?: AnimeQuality | null;
}

/** GET /anime/{id}/history. */
export interface AnimeHistoryEntry {
  source: "acquisition" | "event";
  id: number;
  ts: string;
  kind: string;
  acquisition_id: number | null;
  acquisition_title: string | null;
  from: string | null;
  to: string | null;
  cause: string | null;
  detail: unknown;
  payload: Record<string, unknown> | null;
}

/** Where an anime, or a member of its franchise, already lives in a reference library. */
export type OwnedElsewhere = Req<S["OwnedElsewhere"]>;
export type OwnedPolicy = S["OwnedPolicy"];

/** What Kura read in a handed-over release (POST /acquisitions/handoff). */
export interface Handoff {
  title: string;
  protocol: "torrent" | "usenet";
  info_hash: string;
  size: number;
  file_count: number;
  files: { name: string; size: number }[];
  private: boolean;
  coverage: EpisodeRef[];
  coverage_from: "" | "given" | "name";
  flags: string[];
  decision: Decision;
  backends: string[];
  warnings: string[];
  owned_elsewhere: OwnedElsewhere | null;
  owned_elsewhere_policy: OwnedPolicy;
  acquisition_id?: number;
}

/** One AniDB anime a catalogue search found (GET /catalog/search). */
export type CatalogItem = Omit<Req<S["CatalogItem"]>, "owned_elsewhere"> & { owned_elsewhere: OwnedElsewhere | null };
export type CatalogOnlineState = "not_asked" | "disabled" | "fetched" | "remembered" | "error";
export interface CatalogUnmapped {
  anilist_id: number;
  title: string;
  format: string;
  year: number;
}
export interface CatalogSearch {
  query: string;
  items: CatalogItem[];
  anilist: { state: CatalogOnlineState; error?: string; unmapped: CatalogUnmapped[] };
}
export type OwnershipConflict = Req<S["OwnershipConflict"]>;

export interface OwnershipConflictPage extends Page<OwnershipConflict> {
  by_relation: Record<string, number>;
  policy: OwnedPolicy;
}

export interface RelatedAnime {
  aid: number;
  type: string;
  title: string;
  direction: "outgoing" | "incoming";
  in_franchise: boolean;
  /** The library's row of the related anime; null when the library does not hold it. */
  anime_id: number | null;
}

/** GET /anime/{id}/related. */
export interface AnimeRelated {
  aid: number;
  franchise_id: number;
  franchise_members: number[];
  franchise_override: boolean;
  franchise_relations: string[];
  related: RelatedAnime[];
}

/** PUT /anime/{id}/franchise. */
export interface Franchise {
  aid: number;
  franchise_id: number;
  franchise_members: number[];
  franchise_override: boolean;
}

/** POST /metadata/refresh: what a refresh of the whole library queued. */
export interface MetadataRefreshAll {
  anime: number;
  job_ids: number[];
  /** Jobs that were not already queued. */
  created: number;
  sources: string[];
  anidb_job_id?: number;
}

/** POST /anime/{id}/refresh-metadata. */
export interface MetadataRefresh extends Enqueued {
  aid: number;
  sources?: string[];
  anidb_job_id?: number;
}

/** GET /metadata/status. */
export interface MetadataStatus {
  anilist_enabled: boolean;
  anizip_enabled: boolean;
  images_enabled: boolean;
  episode_thumbnails_enabled: boolean;
  library_anime: number;
  with_metadata: number;
  due: number;
  anilist_records: number;
  anizip_replies: number;
  /** Images per state: pending, ok, failed, refused. */
  images: Record<string, number>;
}

/* ---------- parser ---------- */

export interface ParserToken {
  class: string;
  text: string;
  start: number;
  end: number;
  rule: string;
}

export interface ParsedName {
  raw: string;
  release_group: string;
  title: string;
  episode_title: string;
  year: number;
  season: number;
  has_season: boolean;
  version: number;
  crc32: string;
  resolution: number;
  resolution_raw: string;
  source: string;
  remux: boolean;
  service: string;
  video_codec: string;
  bit_depth: number;
  audio_codec: string;
  audio_channels: string;
  dual_audio: boolean;
  languages: string[] | null;
  container: string;
  ambiguous: boolean;
  ambiguities: unknown[] | null;
  tokens: ParserToken[] | null;
}

/* ---------- identification ---------- */

export interface Reading {
  via: string;
  refs: EpisodeRef[];
  mapping_confidence?: string;
}

export interface Evidence {
  id: number;
  kind: string;
  provenance: string;
  verdict: Verdict;
  weight: number;
  detail: Record<string, unknown> | null;
  readings: Reading[];
}

export interface Candidate {
  refs: EpisodeRef[];
  label: string;
  via: string[];
}

export interface IdentifiedEpisode extends EpisodeRef {
  anime_id: number;
  title: string;
  percent_start: number;
  percent_end: number;
}

export interface AssetBrief {
  id: number;
  rel_path: string;
  release_folder: string;
  size: number;
  state: string;
  storage_root: string;
  storage_root_id: number;
  /** In review list items: the acquisition the file came from. */
  acquisition_id?: number | null;
  /** In review list items: how many files of that acquisition are in review. */
  acquisition_review_files?: number;
}

export interface SourceLinkBrief {
  link_path: string;
  link_target: string;
  present: boolean;
}

/** An item of GET /identifications. */
export interface IdentificationListItem {
  id: number;
  asset_id: number;
  asset: AssetBrief;
  status: IdentificationStatus;
  tier: Tier;
  confidence: number;
  manual: boolean;
  reason: string;
  summary: string;
  /** The fixed wording of the tier, e.g. "Verified by AniDB file record (hash from index)". */
  tier_label?: string;
  candidates: Candidate[];
  created_at: string;
  decided_at: string | null;
}

export interface ReasonCount {
  reason: string;
  count: number;
}

export interface IdentificationPage extends Page<IdentificationListItem> {
  review_reasons: ReasonCount[];
  /** Pass as `cursor` for the page after this one; null or absent on the last page. */
  next_cursor?: string | null;
}

/** GET /identifications/{id} and the answer of confirm, reject and ignore. */
export interface Identification {
  id: number;
  asset_id: number;
  asset?: AssetBrief & { sources: SourceLinkBrief[] };
  status: IdentificationStatus;
  tier: Tier;
  confidence: number;
  manual: boolean;
  content_verified: false;
  reason: string;
  summary: string;
  tier_label?: string;
  current: boolean;
  superseded_by: number | null;
  evidence: Evidence[];
  candidates: Candidate[];
  episodes: IdentifiedEpisode[];
  created_at: string;
  decided_at: string | null;
}

/** What confirm adds to the identification it answers with. */
export interface ConfirmResult extends Identification {
  remembered?: boolean;
  /** Present when a rule was remembered; null when the re-identification could not be queued. */
  rerun_job_id?: number | null;
  provisional_anime_id?: number;
}

/** POST /identifications/{id}/reopen: the asset's new current identification. */
export interface ReopenResult extends Identification {
  reopened_identification_id: number;
}

export interface AssetSource {
  id: number;
  link_path: string;
  link_target: string;
  present: boolean;
  storage_root: string;
  storage_root_id: number;
  parsed: ParsedName | null;
  first_seen_at: string;
  last_seen_at: string;
}

/** GET /assets/{id}. */
export interface AssetDetail {
  id: number;
  rel_path: string;
  path: string;
  media_path: string;
  state: string;
  size: number;
  mtime: string | null;
  resolution: number;
  release_version: number;
  /** No library link points at the file any more and Kura did not acquire it. */
  unreferenced?: boolean;
  release_folder: string;
  storage_root: string;
  storage_root_id: number;
  storage_root_kind: string;
  sources: AssetSource[];
  release: { name: string; parsed: ParsedName | null } | null;
  identification: Identification | null;
  source_findings?: SourceFinding[];
  content_read: false;
  first_seen_at: string;
  last_seen_at: string;
  missing_since: string | null;
}

export interface CandidateEpisode {
  kind: EpisodeKind;
  number: number;
  label: string;
  in_library: boolean;
  title: string | null;
}

export interface CandidateAnime {
  aid: number;
  title: string;
  titles: AnimeTitle[];
  type: string;
  year: number;
  episode_count_known: boolean;
  episodes: CandidateEpisode[];
  episodes_truncated: boolean;
  last: Partial<Record<EpisodeKind, number>>;
}

/** What Kura has stored about one episode a candidate or a suggestion names. */
export interface CandidateRef extends EpisodeRef {
  label: string;
  title: string | null;
  air_date: string | null;
  length_minutes: number | null;
  anidb_eid: number | null;
  in_library: boolean;
  /** The file's name holds the episode's title. */
  title_in_name: boolean;
}

export interface CandidateAnimeInfo {
  aid: number;
  title: string;
  type: string;
  year: number;
  start_date: string | null;
  episode_count: number | null;
  poster_url: string | null;
}

/** An episode set no evidence names, that a person might still mean. */
export interface CandidateSuggestion {
  refs: EpisodeRef[];
  label: string;
  reason: "episode_title" | "same_number" | "only_episode";
}

export interface CandidateSearch {
  items: CandidateAnime[];
  /** The three below are filled without a query only. */
  refs: CandidateRef[];
  anime: CandidateAnimeInfo[];
  suggestions: CandidateSuggestion[];
  query: string;
  total: number;
}

export interface BulkItem {
  asset_id: number;
  rel_path: string;
  state: string;
  current: { id: number; manual: boolean; status: IdentificationStatus; summary: string } | null;
  episodes?: EpisodeRef[];
  skip_reason: string | null;
}

export interface BulkResult {
  dry_run: boolean;
  aid: number;
  kind: EpisodeKind;
  offset: number;
  release_folder: string;
  would_confirm: number;
  skipped: number;
  confirmed: number;
  remembered: boolean;
  rerun_job_id?: number | null;
  items: BulkItem[];
}

export interface BulkInput {
  root_id: number;
  release_folder: string;
  aid: number;
  kind?: EpisodeKind;
  offset?: number;
  dry_run?: boolean;
  remember?: boolean;
  note?: string;
}

/* ---------- mapping ---------- */

export interface Segment {
  aid: number;
  kind: string;
  src_start: number;
  src_end: number;
  provider: string;
  obj_kind?: string;
  external_id: string;
  ordering: string;
  season: number;
  has_season: boolean;
  tgt_start: number;
  tgt_end: number;
  src_per_step: number;
  tgt_per_step: number;
  state: string;
  provider_episode_ids?: string[] | null;
  source?: string;
  note?: string;
}

export interface ProviderEpisode {
  provider: string;
  external_id: string;
  ordering: string;
  season: number;
  number: number;
}

export interface LookupTarget {
  provider: string;
  ordering: string;
  state: string;
  confidence: string;
  origin: string;
  sources: string[] | null;
  episodes: ProviderEpisode[] | null;
  episode_ids: string[] | null;
  segment: Segment;
}

export interface LookupMatch {
  refs: EpisodeRef[] | null;
  state: string;
  confidence: string;
  origin: string;
  sources: string[] | null;
  part_index: number;
  part_count: number;
  segment: Segment;
}

export interface LookupToProvider {
  direction: "to_provider";
  dataset_version: string;
  anime: { aid: number; type: string; last: Partial<Record<EpisodeKind, number>> };
  episode: EpisodeRef;
  label: string;
  links: AnimeLink[];
  targets: LookupTarget[];
}

export interface LookupFromProvider {
  direction: "from_provider";
  dataset_version: string;
  anime: number[] | null;
  coordinate: Record<string, string | number>;
  matches: LookupMatch[];
}

export type LookupResult = LookupToProvider | LookupFromProvider;

export interface MappingConflict {
  aid: number;
  kind: string;
  provider: string;
  src_start: number;
  src_end: number;
  winner: Segment;
  loser: Segment;
}

export interface MappingOverride {
  id: number;
  action: "replace" | "add" | "suppress";
  aid: number;
  kind: string;
  src_start: number;
  src_end: number;
  provider: string;
  segments: Segment[] | null;
  reason: string;
  enabled: boolean;
  created_at: string;
}

export type OverrideInput = Omit<S["OverrideInput"], "segments"> & { segments?: Partial<Segment>[] };

/* ---------- storage and presentations ---------- */

export type StorageRoot = Req<S["StorageRoot"]>;
export type StorageRootInput = S["StorageRootInput"];

export interface RootHealthFields {
  health: string;
  healthy: boolean;
  reason: string;
}

export type StorageRootWithHealth = StorageRoot & RootHealthFields;

export interface ProbeSaw {
  exists?: boolean;
  is_directory?: boolean;
  is_mountpoint?: boolean;
  sentinel_present?: boolean;
  entries?: number;
  sample?: { name: string; type: string }[] | null;
  [key: string]: unknown;
}

export interface RootTest extends StorageRootWithHealth {
  checked_at: string;
  saw: ProbeSaw;
}

export interface RootHealth extends RootHealthFields {
  id: number;
  name: string;
  kind: string;
  checked_at: string;
  last_scan_at: string | null;
  assets_by_state: Record<string, number>;
  /** A reference root only: how many anime entries its last scan recorded. */
  reference_entries?: number;
}

export type RootKind = StorageRoot["kind"];

/* ---------- manual import ---------- */

export type RootListing = S["RootListing"];
export type RootEntry = RootListing["items"][number];
export type ImportPreview = S["ImportPreview"];
export type ImportPreviewFile = ImportPreview["files"][number];
export type ImportResult = S["ImportResult"];
export interface ImportFileInput {
  content_path: string;
  episodes: EpisodeInput[];
}

export type Presentation = Req<S["Presentation"]>;

/** `franchise`: one show per franchise, one season per AniDB anime. `anidb`: one show per AniDB anime. */
export type PresentationMode = "franchise" | "anidb";

export interface PlanNewShow {
  ref: string;
  folder_name: string;
  title: string;
  year: number | null;
}

export interface PlanNewSeason {
  anime_id: number;
  aid: number | null;
  show_id?: number;
  show_ref?: string;
  season: number;
  title: string;
}

/** A season of a show whose season numbers do not follow the order of release and that the plan does not renumber. `show_id` is 0 until the show is stored. */
export interface PlanOutOfOrderSeason {
  show_id: number;
  show: string;
  anime_id: number;
  aid: number | null;
  title: string;
  season: number;
  chronological_position: number;
}

/** A stored show a plan puts into the order of release (ADR 0026), with the stored seasons whose number changes. */
export interface PlanShowReorder {
  show_id: number;
  show: string;
  moves: { anime_id: number; aid: number | null; title: string; from: number; to: number }[];
}

/** A show out of release order that a plan does not renumber, and why (a mount its links point at is not healthy). */
export interface PlanOrderHeld {
  show_id: number;
  show: string;
  reason: string;
}

/** A show's season order: `release` (kept in the order of release by every publish) or `manual` (an order a person set). */
export type ShowSeasonOrder = "release" | "manual";
/** A presentation's season order: `release` (the default) or `frozen` (only the explicit actions renumber). */
export type PresentationSeasonOrder = "release" | "frozen";

/** A stored (frozen) name that differs from what metadata gives now. `show_id` is 0 until the show is stored. */
export interface PlanTitleChange {
  show_id: number;
  show: string;
  anime_id?: number;
  what: "show" | "season";
  stored: string;
  current: string;
}

export interface PresentationShowSeason {
  anime_id: number;
  /** 0 for a provisional anime. */
  aid: number | null;
  season: number;
  title: string;
  current_title: string;
  season_title: string;
  /** The best known start date, the one the order of release reads; empty when nothing is known. */
  start_date: string | null;
  /** Where `start_date` came from: anidb, anilist, ani.zip, first_episode (an episode's air date) or dataset. */
  start_date_source?: string;
  manual: boolean;
  chronological_position: number;
  /** The stored show holding the first-released anime of this anime's franchise, when that is another show; absent otherwise. */
  franchise_show_id?: number;
  franchise_show?: string;
}

/** A stored show of a franchise presentation, as the renumber and rename actions answer it. */
export interface PresentationShow {
  id: number;
  folder_name: string;
  title: string;
  year: number | null;
  current_folder_name: string;
  out_of_order: boolean;
  title_changed: boolean;
  seasons: PresentationShowSeason[];
  /** `release`: publishes keep the show in the order of release; `manual`: an order a person set. */
  season_order: ShowSeasonOrder;
  /** True when publishes keep the show in the order of release (show in `release`, presentation not `frozen`). */
  automatic_order: boolean;
  /** When a publish last renumbered the show into the order of release; empty when none did. */
  reordered_at: string;
  /** The show's own show ID mode; empty when it follows the presentation. */
  show_id_mode: ShowIdMode | "";
  effective_show_id_mode: ShowIdMode;
  /** Stored once and kept; empty until one was assigned. */
  synthetic_imdb_id: string;
  /** What mode tmdb writes; empty when the mode cannot be used for the show. */
  tmdb_id: string;
  tmdb_problem: string;
  /** Why a server numbering the show by TMDB would put files on the wrong episodes; empty when the seasons are TMDB's. */
  tmdb_layout_problem?: string;
  /** The provider ID the show's tvshow.nfo carries under the effective mode. */
  nfo_id: { type: "imdb" | "tmdb"; value: string } | null;
  show_id_error: string;
}

/** Which provider ID the tvshow.nfo of a franchise show carries. */
export type ShowIdMode = S["ShowIDMode"];
export type ApiKeyScope = S["APIKeyScope"];

export interface LayoutMove {
  kind: string;
  from: string;
  to: string;
}

/** What a layout action answers with `dry_run`: nothing was stored or moved. */
export interface LayoutPreview {
  dry_run: true;
  /** The show as stored now; null when the action creates it. */
  before: PresentationShow | null;
  /** The show as the action would store it; its `id` is -1 when it would be created. */
  show: PresentationShow;
  /** Folders of shows the action leaves without seasons. */
  removed_shows: string[];
  plan: {
    /** False when the publish plan could not be computed; `reason` says why. */
    available: boolean;
    reason?: string;
    op_counts: Record<string, number>;
    ops_total: number;
    removals: number;
    /** At most 50; `moves_total` counts all. */
    moves: LayoutMove[];
    moves_total: number;
  };
}

/** POST /presentations/{id}/convert, with or without `dry_run`. */
export interface Conversion {
  presentation: Presentation;
  dry_run: boolean;
  from_mode: PresentationMode;
  to_mode: PresentationMode;
  desired: { shows: number; links: number; sidecars: number };
  op_counts: Record<string, number> | null;
  ops_total: number;
  removals: number;
  remove_fraction: number;
  owned_links: number;
  conflicts_total: number;
  drifted_total: number;
  held_total: number;
  foreign_total: number;
  /** What the publish did, by operation; empty for a dry run. */
  result: Record<string, number> | null;
  new_shows: PlanNewShow[];
  new_seasons: PlanNewSeason[];
  out_of_order_seasons: PlanOutOfOrderSeason[];
  title_changes: PlanTitleChange[];
  reordered_shows?: PlanShowReorder[];
  order_held?: PlanOrderHeld[];
}

export interface PlanOp {
  kind: string;
  rel_path: string;
  old_rel_path: string;
  key: string;
  target: string;
  old_target: string;
}

export interface PlanIssue {
  rel_path: string;
  key: string;
  reason: string;
}

export interface Plan {
  presentation: Presentation;
  dry_run: true;
  desired: { shows: number; links: number; sidecars: number; new_folder_names: number };
  op_counts: Record<string, number>;
  ops_total: number;
  ops_sample: PlanOp[];
  removals: number;
  remove_fraction: number;
  owned_links: number;
  foreign_total: number;
  foreign_sample: { rel_path: string; type: string }[];
  held_total: number;
  held_sample: { kind: string; rel_path: string; target: string; health: string }[];
  conflicts_total: number;
  conflicts: PlanIssue[];
  drifted_total: number;
  drifted: PlanIssue[];
  alternates_total: number;
  alternates: { aid: number; episodes: string; published_asset: number; alternate_assets: number[] }[];
  unpublished_kinds: Record<string, number> | null;
  missing_kept: number;
  missing_expired: number;
  mount_unavailable_kept: number;
  provisional_anime_skipped: number;
  notes: { aid: number; asset_id: number; what: string }[];
  mounts: Record<string, string> | null;
  new_shows: PlanNewShow[];
  new_seasons: PlanNewSeason[];
  out_of_order_seasons: PlanOutOfOrderSeason[];
  title_changes: PlanTitleChange[];
  /** Shows this plan would put into the order of release, with the moves (ADR 0026). */
  reordered_shows?: PlanShowReorder[];
  /** Shows out of release order this plan holds back, and why. */
  order_held?: PlanOrderHeld[];
  /** New anime not placed yet: their relations are unknown (ADR 0032). */
  deferred_new_shows?: { anime_id: number; aid: number; title: string }[];
}

export interface Enqueued {
  job_id: number;
  created: boolean;
  force?: boolean;
}

/* ---------- system ---------- */

export interface DatasetImport {
  id: number;
  source: string;
  status: string;
  sha256: string;
  size: number;
  fetched_at: string;
  activated_at: string | null;
  reject_reason: string;
  row_counts: Record<string, number> | null;
  upstream_ref: string;
}

export interface DatasetState {
  loaded: boolean;
  version?: string;
  sources?: string[] | null;
  loaded_at?: string;
}

export interface Datasets {
  imports: DatasetImport[];
  known_sources: string[];
  state: DatasetState;
  stats?: Record<string, number> | null;
  total: number;
}

export type Job = Req<Omit<S["Job"], "payload" | "result">> & {
  payload: Record<string, unknown> | null;
  result: unknown;
};

export interface SettingEntry {
  value: unknown;
  default: unknown;
  type: string;
  description: string;
  /** The allowed values of a setting of type `enum`. */
  options?: string[] | null;
}

export interface Settings {
  settings: Record<string, SettingEntry>;
}

export type MediaServer = Req<S["MediaServer"]>;
export type MediaServerInput = S["MediaServerInput"] & { clear_api_key?: boolean };

export type TMDBSettings = Req<S["TMDBSettings"]>;
export type TMDBSettingsInput = S["TMDBSettingsInput"];

export interface MediaServerTest {
  ok: boolean;
  status?: number;
  state?: string;
  detail?: string;
  note?: string;
}

export interface RootIo {
  root: string;
  snapshots: number;
  readdir_calls: number;
  lstat_calls: number;
  stat_calls: number;
  readlink_calls: number;
  errors: number;
  timeouts: number;
  content_opens: number;
  content_bytes_read: number;
}

export interface Dashboard {
  anime: number;
  episodes: number;
  assets: { total: number; by_state: Record<string, number> };
  identifications: { status: string; tier: string; count: number }[];
  review: { count: number; by_reason: ReasonCount[] };
  source_findings?: { open: number; by_kind: { kind: string; count: number }[] };
  missing_episodes: {
    anime_with_known_count: number;
    incomplete_anime: number;
    missing_episodes: number;
    datasets_loaded: boolean;
  };
  storage_roots: StorageRootWithHealth[];
  jobs: {
    failed: number;
    by_kind_state: { kind: string; state: string; count: number }[];
    recent_failed: Job[];
  };
  recent_events: EventRow[];
  io: { roots: RootIo[]; metadata_calls: number; content_opens: number; content_bytes_read: number };
  datasets: DatasetState;
  /** Counted by the server; `not_cached_24h` comes from the acquisition history. */
  acquisitions: { in_flight: number; failed: number; not_cached_24h: number };
  /** Acquisitions in `replacement_pending`: upgrades under way, not upgrades wanted. */
  pending_upgrades: number;
  /** Library anime that a reference library already holds, itself or through its franchise. */
  ownership_conflicts: number;
  /** `locked`: the key file does not fit the database, so stored secrets cannot be read. */
  secrets: "ok" | "locked";
  /** What automatic downloads need; indexers, backends and monitors count enabled rows. Absent from a server older than 2026-12-03. */
  setup?: { indexers: number; backends: number; monitors: number; quality_profiles: number };
}

/** GET /system/tasks: one recurring task, from the scheduler's plan and its newest job. */
export type SystemTask = Omit<S["SystemTask"], "last_job"> & { last_job: Job | null };

/* ---------- AniDB ---------- */

export type AniDBState = "disabled" | "not_configured" | "ok" | "backoff";

/** GET /settings/anidb. The password is never returned. */
export interface AniDBSettings {
  enabled: boolean;
  http_enabled: boolean;
  udp_enabled: boolean;
  http_client: string;
  http_client_version: number;
  udp_client: string;
  udp_client_version: number;
  username: string;
  password_set: boolean;
  http_daily_budget: number;
  udp_daily_budget: number;
  udp_local_port: number;
  udp_keepalive: boolean;
  metadata_backfill: boolean;
  file_lookups: boolean;
  http_configured: boolean;
  udp_configured: boolean;
  limits: { http_daily_budget_max: number; udp_daily_budget_max: number };
}

export type AniDBSettingsInput = Partial<Omit<AniDBSettings, "password_set" | "http_configured" | "udp_configured" | "limits">> & {
  password?: string;
  clear_password?: boolean;
};

export interface AniDBLimiter {
  channel: "http" | "udp" | "images";
  min_interval_seconds: number;
  daily_budget: number;
  used_today: number;
  day: string;
  last_request_at: string | null;
  next_allowed_at: string | null;
  backoff_until: string | null;
  backoff_kind?: "banned" | "server" | "timeout" | "auth" | "client" | (string & {});
  backoff_reason?: string;
  banned: boolean;
}

export interface AniDBCount {
  channel: string;
  label: string;
  n: number;
}

/** GET /anidb/status. Reading it sends nothing to AniDB. */
export interface AniDBStatus {
  enabled: boolean;
  http_configured: boolean;
  udp_configured: boolean;
  images_enabled: boolean;
  state: AniDBState;
  banned: boolean;
  http: AniDBLimiter;
  udp: AniDBLimiter;
  images: AniDBLimiter;
  udp_session: boolean;
  cache: { entries: number; bytes: number };
  metadata: { anime: number; due: number; due_covered?: number };
  file_lookups: Record<string, number>;
  /** Found lookups by who supplied the record: `anizip-files` or `anidb-udp`. */
  file_lookups_found_by?: Record<string, number>;
  /** ani.zip's file-record channel, asked before the UDP API. */
  anizip_files?: {
    enabled: boolean;
    state: "disabled" | "ok" | "backoff";
    daily_budget: number;
    used_today: number;
    backoff_until: string | null;
    backoff_reason?: string;
    lookups: Record<string, number>;
  };
  queue_length: number;
  requests: AniDBCount[] | null;
  cache_hits: AniDBCount[] | null;
  backoffs: AniDBCount[] | null;
}

export interface AniDBTestStep {
  outcome: "ok" | "skipped" | "failed";
  detail: string;
}

export interface AniDBTestResult {
  ok: boolean;
  /** True when the test ran with values from the request; nothing was stored. */
  draft?: boolean;
  udp_ping: AniDBTestStep;
  udp_auth: AniDBTestStep;
  http: AniDBTestStep;
  http_aid: number;
  status: AniDBStatus;
}

/* ---------- AniList account ---------- */

export type AniListRule = S["AniListRule"];
export type AniListAction = AniListRule["action"];
export type AniListList = S["AniListList"];
export type AniListOutbound = S["AniListOutbound"];
export type AniListChange = S["AniListChange"];

/** GET /settings/anilist, as the handler writes it: the dates are empty strings until there is a connection. */
export type AniListSettings = Omit<S["AniListSettings"], "last_sync" | "user_id" | "connected_at" | "token_expires_at" | "token_refused"> & {
  user_id: number;
  connected_at: string;
  token_expires_at: string;
  token_refused: boolean;
  last_sync: { at: string; ok: boolean; error?: string; entries: number; unmapped: number; created: number; stopped: number; resumed: number } | null;
};

export interface AniListInput {
  client_id?: string;
  /** Write-only; empty keeps the stored one. */
  client_secret?: string;
  clear_client_secret?: boolean;
  inbound_enabled?: boolean;
  outbound_enabled?: boolean;
  /** Replaces every rule; a list without one is ignored. */
  rules?: Record<string, AniListRule>;
}

export type AniListSkip = Omit<S["AniListSyncReport"]["skipped"][number], "owned_elsewhere"> & { owned_elsewhere?: OwnedElsewhere | null };
export type AniListSyncReport = Omit<S["AniListSyncReport"], "skipped"> & { skipped: AniListSkip[] };

/** GET /anilist/entries: one entry of the account's lists, as last synced. */
export interface AniListEntry {
  anilist_id: number;
  list: string;
  status: string;
  progress: number;
  title: string;
  format: string;
  air_status: string;
  episodes: number;
  start_date: string;
  aids: number[] | null;
  mapped_by: string;
  synced_at: string;
}

/** GET /anilist/suggestions: a sequel or prequel of a monitored anime that Kura neither holds nor monitors. */
export interface AniListSuggestion {
  anilist_id: number;
  title: string;
  format: string;
  air_status: string;
  start_date: string;
  episodes: number;
  relation: "SEQUEL" | "PREQUEL" | (string & {});
  /** False when the relation runs through another entry. */
  direct: boolean;
  from_aid: number;
  from_title: string;
  /** The quality profile and mode of the monitor the suggestion was reached from. */
  from_profile_id?: number;
  from_mode?: string;
  aids: number[] | null;
  /** Its AniList record was not fetched yet. */
  pending: boolean;
  owned_elsewhere: OwnedElsewhere | null;
  monitorable: boolean;
}

export interface AniListSuggestions extends ItemList<AniListSuggestion> {
  auto_monitor_sequels: boolean;
}

/* ---------- webhooks ---------- */

/** An outbound webhook. The URL is never returned, only its host; `secret` only in the answer that generated it. */
export type Webhook = S["Webhook"];
export type WebhookInput = S["WebhookInput"];
export type WebhookFormat = Webhook["format"];
export type WebhookService = S["WebhookService"];
export type WebhookDelivery = Omit<S["WebhookDelivery"], "data"> & { data: Record<string, unknown> | null };
export type WebhookDeliveryStatus = WebhookDelivery["status"];

/** GET /webhooks/kinds: what a webhook can filter on, and the facts of delivery. */
export interface WebhookKinds {
  items: { kind: string; title: string; description: string }[];
  payload_version: string;
  formats: string[];
  /** Every format with the fields it takes. */
  services?: WebhookService[];
  window_seconds: number;
  max_attempts: number;
  signature_header: string;
}

/** POST /webhooks/{id}/test. A receiver that refused is a completed test with `ok` false. */
export interface WebhookTest {
  ok: boolean;
  http_status: number;
  error?: string;
}

/* ---------- backups ---------- */

export type BackupList = Req<S["BackupList"]>;
export type Backup = BackupList["items"][number];

/* ---------- acquisition ---------- */

/*
 * Written from the handlers in internal/api/acquire.go and the Go types
 * they marshal (internal/quality, internal/release, internal/indexer,
 * internal/acquire), checked on 2026-11-30.
 */

export const INDEXER_KINDS = ["prowlarr", "torznab", "newznab"] as const;
export type IndexerKind = (typeof INDEXER_KINDS)[number];

export interface Indexer {
  id: number;
  name: string;
  kind: IndexerKind;
  base_url: string;
  /** The key itself is write-only and never returned. */
  api_key_set: boolean;
  enabled: boolean;
  rss: boolean;
  priority: number;
  categories: number[] | null;
  rate_per_minute: number;
  rss_last_at: string | null;
  rss_last_error: string;
  rss_last_items: number;
  rss_last_matched: number;
  rss_last_grabbed: number;
  created_at: string;
  updated_at: string;
}

export interface IndexerInput {
  name?: string;
  kind?: IndexerKind;
  base_url?: string;
  api_key?: string;
  enabled?: boolean;
  rss?: boolean;
  priority?: number;
  categories?: number[];
  rate_per_minute?: number;
}

export interface IndexerUpstream {
  id: number;
  name: string;
  protocol: string;
  enabled: boolean;
  privacy?: string;
}

export interface IndexerCaps {
  search_available: boolean;
  tv_search_params: string[] | null;
  limit_max: number;
  limit_default: number;
  categories: number[] | null;
  indexers?: IndexerUpstream[];
  rss: boolean;
}

export interface IndexerTest {
  ok: boolean;
  code?: string;
  detail?: string;
  capabilities?: IndexerCaps;
}

export const BACKEND_KINDS = ["decypharr-torrent", "decypharr-usenet", "sabnzbd", "qbittorrent", "manual"] as const;
export type BackendKind = (typeof BACKEND_KINDS)[number];

export interface BackendCaps {
  protocols: string[] | null;
  submit: boolean;
  manifest_api: boolean;
  manifest_full_paths: boolean;
  manifest_may_be_filtered: boolean;
  file_selection: boolean;
  cache_probe: "none" | "by_submit" | (string & {});
  idempotent_submit: boolean;
  remove_content: boolean;
  symlink_tree: boolean;
}

export interface Backend {
  id: number;
  name: string;
  kind: BackendKind;
  base_url: string;
  username: string;
  /** The secret itself is write-only and never returned. */
  secret_set: boolean;
  category: string;
  download_dir: string;
  enabled: boolean;
  uncached: boolean;
  priority: number;
  capabilities?: BackendCaps;
  created_at: string;
  updated_at: string;
}

export interface BackendInput {
  name?: string;
  kind?: BackendKind;
  base_url?: string;
  username?: string;
  secret?: string;
  category?: string;
  download_dir?: string;
  enabled?: boolean;
  uncached?: boolean;
  priority?: number;
}

export interface BackendTest {
  ok: boolean;
  version?: string;
  code?: "auth" | "busy" | "unsupported" | "unavailable";
  detail?: string;
  capabilities?: BackendCaps;
}

export interface BackendAuditRow {
  id: number;
  ts: string;
  backend_id: number | null;
  backend: string;
  acquisition_id: number | null;
  action: "cancel" | "forget" | "remove" | (string & {});
  job_id: string;
  info_hash: string;
  reason: string;
  outcome: "requested" | "ok" | "error" | "refused" | (string & {});
  error: string;
}

export type Level3 = "ignore" | "prefer" | "avoid";

/** The quality profile document, schema version 1 (internal/quality/profile.go). */
export interface ProfileDocument {
  schema_version: number;
  sources: string[];
  source_strict: boolean;
  resolution: { min: number; max: number; preferred: number; strict: boolean };
  video: { prefer_codecs: string[] | null; reject_codecs: string[] | null; ten_bit: Level3; hdr: Level3 };
  audio: {
    required_languages: string[] | null;
    strict: boolean;
    dual_audio: "ignore" | "wanted" | "required" | "unwanted";
    dual_audio_strict: boolean;
    codec_ranks: string[] | null;
  };
  subtitles: {
    required_languages: string[] | null;
    strict: boolean;
    ass: "ignore" | "prefer" | "require";
    ass_strict: boolean;
    reject_signs_only: boolean;
  };
  groups: { tiers: Record<string, string[][]> | null; rejected: string[] | null };
  prefer_higher_version: boolean;
  size: { min_mb_per_minute: number; max_mb_per_minute: number; min_mb_per_episode: number; max_mb_per_episode: number };
  preferred_indexers: string[] | null;
  preferred_backends: string[] | null;
  batch: "prefer" | "neutral" | "avoid";
  seadex: "ignore" | "prefer" | "require" | "upgrade_target";
  uncensored: "ignore" | "prefer";
  /** Missing in a document stored before the field existed; the server reads that as "reject". */
  foreign_release?: "reject" | "ignore";
  cutoff: { source: string; resolution: number };
  upgrades: { allowed: boolean; min_increment: number };
  uncached: "never" | "fallback" | "prefer_best";
  comparable_margin: number;
  /** Present when the profile takes its scoring from a Sonarr profile. Written by a sync, never by the editor. */
  arr?: ArrSection | null;
}

/** A Sonarr quality profile and its custom formats (internal/quality/arr.go). */
export interface ArrSection {
  source: { instance: string; kind: string; url: string; profile_id: number; profile_name: string; synced_at: string; hash: string };
  upgrade_allowed: boolean;
  min_format_score: number;
  cutoff_format_score: number;
  min_upgrade_format_score: number;
  cutoff: number;
  qualities: { id: number; name: string; allowed: boolean; qualities: { id: number; name: string; source: string; resolution: number }[] | null }[] | null;
  formats: { id: number; name: string; score: number; specifications: unknown[] | null }[] | null;
  skipped: { name: string; score: number; reason: string }[] | null;
  seadex?: { best: string[] | null; alt: string[] | null; remux: string[] | null };
}

/** The sync state of a profile that is linked to an Arr source. */
export interface ArrSyncStatus {
  source_id: number;
  source: string;
  arr_profile: string;
  last_attempt_at?: string | null;
  last_success_at?: string | null;
  last_changed_at?: string | null;
  last_error: string;
  state: "ok" | "failing" | "never";
}

export interface ArrSyncResponse {
  result: { stored: boolean; dry_run: boolean; summary: string[]; diff: { changed: boolean; formats: number } };
  profile: QualityProfile | null;
}

export interface QualityProfile {
  id: number;
  name: string;
  schema_version: number;
  document: ProfileDocument;
  created_at: string;
  updated_at: string;
  arr_sync?: ArrSyncStatus | null;
}

export interface ProfileDefault {
  schema_version: number;
  document: ProfileDocument;
  source_tiers: string[];
}

export interface ProfileValidation {
  valid: boolean;
  /** Keyed `document.<path>`, for example `document.resolution.preferred`. */
  fields: Record<string, string>;
  document?: ProfileDocument;
}

export type Provenance = "confirmed" | "declared" | "parsed" | "inferred" | "";

export interface Attr<V = string | number | boolean | string[] | null> {
  value: V;
  provenance: Provenance;
  source?: string;
}

export type ReleaseAttrs = Record<string, Attr>;

export interface Rejection {
  code: string;
  detail: string;
  attr?: string;
  provenance?: Provenance;
}

export interface Contribution {
  rule: string;
  points: number;
  attr: string;
  provenance: Provenance;
  band: string;
  note?: string;
}

export interface Decision {
  accepted: boolean;
  rejections: Rejection[] | null;
  score: number;
  contributions: Contribution[] | null;
  meets_cutoff: boolean;
  /** Set under a profile that takes its scoring from a Sonarr profile. */
  arr?: ArrDecision | null;
}

export interface ArrDecision {
  quality: string;
  quality_item: string;
  quality_rank: number;
  quality_allowed: boolean;
  format_score: number;
  min_format_score: number;
  cutoff_format_score: number;
  formats: { name: string; score: number; via?: string }[] | null;
}

export interface ExplainInput {
  title: string;
  size?: number;
  indexer?: string;
  episodes?: number;
  seadex?: "best" | "alt";
  seadex_listed?: boolean;
}

export interface Explanation {
  title: string;
  attrs: ReleaseAttrs;
  source_tier: string;
  source_class: string;
  parsed: Partial<ParsedName> | null;
  decision: Decision;
  profile: { id: number; name: string };
}

export const MONITOR_MODES = ["all", "future", "missing", "existing_upgrades", "selected", "specials", "none"] as const;
export type MonitorMode = (typeof MONITOR_MODES)[number];

export interface IndexerFailure {
  indexer: string;
  query: string;
  code: string;
  detail: string;
}

/** The result of a monitor's search job, also kept as `last_search`. */
export interface SearchReport {
  monitor_id: number;
  aid: number;
  skipped?: string;
  wanted: number;
  in_flight: number;
  queries: number;
  candidates: number;
  accepted: number;
  grabbed: number[] | null;
  duplicates_prevented: number;
  uncovered: number;
  failures: IndexerFailure[] | null;
  explanation: string[] | null;
}

export interface Monitor {
  id: number;
  aid: number;
  title: string;
  mode: MonitorMode;
  profile_id: number;
  episodes: EpisodeRef[] | null;
  baseline: Record<string, number> | null;
  enabled: boolean;
  last_search_at: string | null;
  last_search: Partial<SearchReport> | null;
  created_at: string;
  updated_at: string;
}

export interface MonitorList extends ItemList<Monitor> {
  modes: MonitorMode[];
}

export interface WantedItem extends EpisodeRef {
  label: string;
  reason: "missing" | "upgrade";
  in_flight: boolean;
  /** Only on GET /wanted. */
  air_date?: string | null;
}

export interface Wanted {
  monitor_id: number;
  aid: number;
  mode: MonitorMode;
  items: WantedItem[];
  total: number;
  missing: number;
  upgrades: number;
  in_flight: number;
  episodes_in_library: number;
}

/** GET /calendar. */
export type CalendarStatus = "in_flight" | "upgrade_wanted" | "have" | "not_aired" | "missing";

export interface CalendarEntry extends EpisodeRef {
  /** Null for a monitored anime the library holds no file of. */
  anime_id: number | null;
  title: string;
  poster_url: string | null;
  /** An enabled monitor wants the anime. */
  monitored: boolean;
  monitor_id: number | null;
  label: string;
  episode_title: string;
  air_date: string;
  /** Always null: no stored source gives a time of day. */
  air_time: null;
  status: CalendarStatus;
}

export interface Calendar {
  start: string;
  end: string;
  /** The server's local date. */
  today: string;
  items: CalendarEntry[];
  total: number;
}

/** GET /wanted: what every monitor wants, as one paged list. */
export type WantedKind = "all" | "missing" | "upgrades" | "in_flight";

export interface WantedAllItem extends WantedItem {
  monitor_id: number;
  anime_id: number | null;
  title: string;
  poster_url: string | null;
  /** The stored air date (YYYY-MM-DD), or null. */
  air_date: string | null;
}

export interface WantedMonitorSummary {
  monitor_id: number;
  aid: number;
  /** Null while the library holds no file of the anime. */
  anime_id: number | null;
  title: string;
  poster_url: string | null;
  mode: MonitorMode;
  profile_id: number;
  enabled: boolean;
  last_search_at: string | null;
  episodes_in_library: number;
  total: number;
  missing: number;
  upgrades: number;
  in_flight: number;
  /** How many of the monitor's episodes are on the filtered list. */
  shown: number;
}

export interface WantedAll {
  items: WantedAllItem[];
  total: number;
  page: number;
  page_size: number;
  kind: WantedKind;
  counts: Record<WantedKind, number>;
  monitors: WantedMonitorSummary[];
}

/** The body of POST /wanted/search. */
export type WantedSearchKind = "missing" | "upgrades" | "all";

export interface SearchQuery {
  text: string;
  type: string;
  season?: number;
  episode?: number;
  why: string;
}

export type CandidateFlag =
  | "seadex_best"
  | "seadex_alt"
  | "off_target"
  | "blocklisted"
  | "in_library"
  | "in_flight"
  | "coverage_assumed"
  | "low_confidence"
  | "likely_other_work"
  | "no_payload"
  | "owned_elsewhere"
  | "chosen";

export interface Resolution {
  coverage: EpisodeRef[] | null;
  confidence: number;
  aid: number;
  off_target: boolean;
  coverage_assumed: boolean;
  reason?: string;
  summary: string;
}

export interface CandidateVerdict {
  action: "grab" | "upgrade" | "skip";
  reason: string;
  grab: EpisodeRef[] | null;
  upgrade: EpisodeRef[] | null;
  needless: EpisodeRef[] | null;
}

/** One release of POST /search. The magnet and the download URL never leave the server. */
export interface SearchCandidate {
  /** A better name than the indexer title, when one is known (a SeaDex record matched by info hash). */
  display_title?: string;
  key: string;
  title: string;
  protocol: string;
  indexer: string;
  indexer_id: string;
  info_hash?: string;
  info_url?: string;
  size: number;
  files?: number;
  seeders?: number;
  leechers?: number;
  /** Go's zero time ("0001-01-01T00:00:00Z") when the indexer gave none. */
  published_at?: string;
  source_ids?: Record<string, string> | null;
  attrs: ReleaseAttrs;
  coverage: EpisodeRef[] | null;
  confidence: number;
  resolution: Resolution;
  queries: string[] | null;
  flags: CandidateFlag[] | null;
  decision: Decision;
  verdict: CandidateVerdict;
  chosen: boolean;
  /** A reference library holds the anime this release is for, itself or through its franchise. */
  owned_elsewhere?: boolean;
}

export interface PlanChoice {
  index: number;
  key: string;
  covers: EpisodeRef[] | null;
  needless: EpisodeRef[] | null;
  action: string;
  cost: number;
  alternatives: number[] | null;
  reason?: string;
}

export interface SearchResult {
  search_id: string;
  aid: number;
  wanted: EpisodeRef[] | null;
  queries: SearchQuery[] | null;
  candidates: SearchCandidate[];
  plan: { chosen: PlanChoice[] | null; uncovered: EpisodeRef[] | null; explanation: string[] | null };
  failures: IndexerFailure[] | null;
  seadex: { used: boolean; listed: boolean };
  expires_in_seconds: number;
  /** Where the searched anime already lives, when a reference library holds it. */
  owned_elsewhere?: OwnedElsewhere | null;
  owned_elsewhere_policy?: OwnedPolicy;
}

export const ACQUISITION_STATES = [
  "pending",
  "searching",
  "submitted",
  "processing",
  "available",
  "not_cached",
  "failed",
  "temporarily_unavailable",
  "mount_unavailable",
  "auth_failure",
  "permanently_removed",
  "replacement_pending",
  "retired",
] as const;
export type AcquisitionState = (typeof ACQUISITION_STATES)[number];

export interface AcquisitionEpisode extends EpisodeRef {
  in_flight: boolean;
}

export interface Acquisition {
  id: number;
  aid: number;
  title: string;
  anime_title: string;
  monitor_id: number | null;
  profile_id: number | null;
  backend_id: number | null;
  ownership: "managed" | "external" | (string & {});
  state: AcquisitionState;
  resume_state: string;
  import_step: string;
  protocol: string;
  info_hash: string;
  job_id: string;
  score: number;
  action: string;
  content_path: string;
  candidate_index: number;
  candidates_total: number;
  missing_checks: number;
  last_error: string;
  in_flight: boolean;
  episodes: AcquisitionEpisode[];
  created_at: string;
  updated_at: string;
  /** List only: the display title of the release being got (the current candidate). */
  candidate_title?: string | null;
  /** List only: the current candidate's size in bytes, or the backend's. */
  size?: number | null;
  /** List only: what the engine's last status poll saw; null when not in flight or not polled since the server started. */
  progress?: AcquisitionProgress | null;
  /** List only: when the acquisition entered its current state. */
  state_since?: string | null;
  /** List only: why it is not moving, when it has been in a state long enough to say so. */
  stuck?: StuckReason | null;
}

export interface AcquisitionProgress {
  backend_state: "queued" | "downloading" | "processing" | "complete" | "failed" | "gone" | (string & {});
  /** From 0 to 1. */
  fraction: number;
  size: number;
  downloaded: number;
  at: string;
  eta_seconds: number | null;
}

export type StuckCode = "not_cached" | "backend_auth" | "mount_unavailable" | "file_missing" | "failed" | "slow_search" | "no_progress" | "waiting_for_files";

export interface StuckReason {
  code: StuckCode | (string & {});
  since: string | null;
  detail: string | null;
}

export type BulkAcquisitionAction = "retry" | "cancel" | "blocklist" | "remove";

export interface BulkAcquisitionResult {
  action: BulkAcquisitionAction;
  succeeded: number;
  failed: number;
  results: { id: number; ok: boolean; code: string | null; message: string | null }[];
}

export interface Transition {
  id: number;
  ts: string;
  from: string;
  to: string;
  cause: string;
  detail: Record<string, unknown> | null;
}

export interface TriedCandidate {
  index: number;
  current: boolean;
  title: string;
  indexer: string;
  protocol: string;
  info_hash: string;
  info_url: string;
  size: number;
  seadex: string;
  score: number;
  coverage: EpisodeRef[] | null;
  confidence: number;
  attrs: ReleaseAttrs | null;
  decision: Decision | null;
  indexer_id?: string;
  /** What became of the candidate, stored with the acquisition; null while it has not been reached. */
  outcome?: CandidateOutcome | null;
}

export interface CandidateOutcome {
  state: "not_cached" | "rejected" | "submitted" | "skipped" | "obfuscated_pack" | (string & {});
  reason: string;
  at: string;
}

export interface AcquisitionAsset {
  asset_id: number;
  rel_path: string;
  size: number;
  state: string;
  quality_score: number | null;
}

/** One file of an acquisition's NZB, where the NZB lists it (`index` counts every `<file>` element from 0). */
export type NZBFile = S["NZBFile"];

/** GET /acquisitions/{id}/assignment: the files, the episodes, and a suggested pairing the server never applies. */
export type AcquisitionAssignment = S["AcquisitionAssignment"];
export type AssignmentFile = S["AssignmentFile"];
export type AssignmentEpisode = S["AssignmentEpisode"];
export type AssignmentInput = S["AssignmentInput"];
export type AssignmentResult = S["AssignmentResult"];
export type AssignmentResultItem = AssignmentResult["items"][number];

export interface AcquisitionDetail extends Acquisition {
  history: Transition[];
  candidates: TriedCandidate[];
  assets: AcquisitionAsset[];
  /** The NZB's files in its order; empty when Kura did not read the NZB. */
  nzb_files?: NZBFile[];
  /** Two or more of the NZB's video files have scrambled names. */
  nzb_obfuscated?: boolean;
  /** Taken only because every other candidate failed (search.obfuscated_packs avoid). */
  last_resort?: boolean;
}

/** What `POST /acquisitions/{id}/remove` did. */
export interface AcquisitionRemoval {
  id: number;
  from: string;
  blocklisted: boolean;
  cancelled: boolean;
  assets_retired: number;
  republished: boolean;
  publish_error?: string;
  content: "none" | "kept" | "removed" | "error" | "requested";
  content_detail?: string;
  monitor_id?: number;
  search_queued: boolean;
}

export interface AcquisitionRemoved {
  acquisition: AcquisitionDetail;
  removal: AcquisitionRemoval;
}

export interface AcquisitionPage extends Page<Acquisition> {
  by_state: Record<string, number>;
  states: AcquisitionState[];
}

export interface BlocklistEntry {
  id: number;
  key: string;
  title: string;
  reason: string;
  detail: string;
  acquisition_id: number | null;
  created_at: string;
  expires_at: string | null;
  active: boolean;
}

export interface SeaDexConfig {
  enabled: boolean;
  base_url: string;
  cache_hours: number;
}

export interface SeaDexTest {
  ok: boolean;
  base_url: string;
  anilist_id?: number;
  found?: boolean;
  torrents?: number;
  detail?: string;
}

export interface RssIndexer {
  indexer_id: number;
  name: string;
  enabled: boolean;
  rss: boolean;
  last_at: string | null;
  last_error: string;
  last_items: number;
  last_matched: number;
  last_grabbed: number;
}

export interface RssStatus {
  interval_minutes: number;
  indexers: RssIndexer[];
  last_job: { id: number; state: JobState; created_at: string; finished_at: string | null; last_error: string; result: unknown } | null;
}

/* ---------- Arr sources and the import from Sonarr ---------- */

export type ArrSource = S["ArrSource"];
export type ArrSourceTest = S["ArrSourceTest"];
export type SonarrImportInput = S["SonarrImportInput"];
export type SonarrImportRow = S["SonarrImportRow"];
export type SonarrImportStatus = SonarrImportRow["status"];
export type SonarrImportPreview = S["SonarrImportPreview"];
export type SonarrImportResult = S["SonarrImportResult"];
