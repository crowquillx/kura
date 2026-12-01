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
  version: string;
}

export interface EventRow {
  id: number;
  ts: string;
  kind: string;
  payload: Record<string, unknown> | null;
}

export interface EpisodeRef {
  aid: number;
  kind: EpisodeKind;
  number: number;
}

export type EpisodeInput = S["EpisodeInput"];

/* ---------- library ---------- */

export type Anime = Req<S["Anime"]> & { created_at: string };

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
  available: boolean;
  assets: EpisodeAsset[];
  published: PublishedLink[];
  alternates: number[];
}

export interface AnimeDetail extends Anime {
  titles: AnimeTitle[];
  links: AnimeLink[];
  episodes: Episode[];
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

export interface CandidateSearch {
  items: CandidateAnime[];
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
}

export type Presentation = Req<S["Presentation"]>;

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
}

export interface Settings {
  settings: Record<string, SettingEntry>;
}

export type MediaServer = Req<S["MediaServer"]>;
export type MediaServerInput = S["MediaServerInput"];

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
}
