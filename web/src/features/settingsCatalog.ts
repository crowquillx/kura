/**
 * Human names for the typed settings of GET /settings, and the areas the
 * General screen groups them into. The server's description stays the
 * explanation; the key is shown as secondary text. A key the server knows
 * and this file does not is still shown, under "Other", with a name made
 * from the key.
 */

export const SETTING_TITLES: Record<string, string> = {
  "identify.auto_threshold": "Confidence needed to identify a file without review",
  "identify.min_bytes_per_episode": "Smallest size per episode of a file that claims many",
  "identify.folder_consensus_min_files": "Release-folder agreement: files needed",
  "identify.folder_consensus_min_agreement": "Release-folder agreement: share that must agree",
  "import.events_per_run": "Events one scan writes per kind",
  "import.path_map": "Link target translation",
  "library.missing_grace_hours": "Hours a missing file keeps its link",
  "scan.interval_minutes": "Library scan interval (minutes)",
  "publish.auto": "Publish automatically after a change",
  "publish.new_show_wait_minutes": "Wait for relations before a new show (minutes)",

  "search.air_search": "Search when an episode airs",
  "monitor.air_delay_hours": "Wait after an episode airs (hours)",
  "search.sweep_interval_minutes": "Wanted search interval (minutes)",
  "search.sweep_batch": "Anime per wanted search",
  "search.sweep_cooldown_hours": "Wait before the wanted search tries an anime again (hours)",
  "search.indexer_hourly_cap": "Most requests per indexer per hour",
  "search.floor_minutes": "Least time between two searches of one anime (minutes)",
  "search.max_queries": "Most queries per search and indexer",
  "search.pack_min_missing": "Look for season packs from this many missing episodes",
  "search.pack_retry_hours": "Retry a pack search that found nothing after (hours)",
  "search.obfuscated_packs": "Usenet packs with scrambled file names",
  "search.interval_hours": "Search every monitored anime on a timer (hours)",
  "rss.interval_minutes": "RSS sync interval (minutes)",
  "index.animetosho.enabled": "Ask the AnimeTosho-successor index for file lists",
  "index.animetosho.base_url": "AnimeTosho-successor index address",

  "acquire.min_confidence": "Confidence needed to grab a release without a person",
  "acquire.owned_elsewhere": "Anime a reference library already holds",
  "acquire.not_cached_block_hours": "Block a release the debrid cache did not hold (hours)",
  "acquire.failed_block_hours": "Block a release a backend failed on (hours)",
  "acquire.stall_timeout_hours": "Give up on a stalled download after (hours)",
  "acquire.resolve_timeout_hours": "Wait for a finished download's files (hours)",
  "acquire.health_interval_minutes": "Download file check interval (minutes)",
  "acquire.removed_recheck_hours": "Look again for removed files every (hours)",
  "acquire.missing_brake_percent": "Missing-file brake (percent of a root)",
  "acquire.broken_grace_hours": "Grace for a download the backend calls broken (hours)",
  "acquire.remove_replaced": "Delete a replaced download at the backend",

  "arr.sync_interval_hours": "Sonarr profile sync interval (hours)",
  "sonarr_compat.mode": "Monitor mode of a request from Seerr",
  "sonarr_compat.show_id_mode": "Show ID of a new show a request asked for",

  "datasets.update_interval_hours": "Dataset update interval (hours)",
  "retention.jobs_days": "Keep finished jobs (days)",
  "retention.events_days": "Keep events (days)",
  "network.allow_private": "Allow requests to private addresses",
  "metrics.public": "Serve metrics without signing in",
};

export interface SettingArea {
  id: string;
  title: string;
  description: string;
  prefixes: string[];
}

export const SETTING_AREAS: SettingArea[] = [
  { id: "library", title: "Library and identification", description: "How files are identified and when the library is scanned and published.", prefixes: ["identify.", "import.", "library.", "scan.", "publish."] },
  { id: "searching", title: "Searching", description: "When monitored anime are searched, and how hard indexers are asked.", prefixes: ["search.", "monitor.", "rss.", "index."] },
  { id: "downloads", title: "Downloads", description: "What is grabbed, how long a download may take, and what happens to replaced ones.", prefixes: ["acquire."] },
  { id: "sonarr", title: "Sonarr", description: "Profiles synced from Sonarr and requests from Seerr or Silo, for series and films.", prefixes: ["arr.", "sonarr_compat."] },
  { id: "datasets", title: "Datasets", description: "The mapping datasets Kura downloads.", prefixes: ["datasets."] },
  { id: "maintenance", title: "Maintenance", description: "How long history is kept.", prefixes: ["retention."] },
  { id: "network", title: "Network and access", description: "Outbound requests and the metrics endpoint.", prefixes: ["network.", "metrics."] },
];

export const OTHER_AREA: SettingArea = { id: "other", title: "Other", description: "Settings this screen has no group for yet.", prefixes: [] };

/**
 * The names grouped by area, each in the catalogue's order and then
 * alphabetically; empty areas are left out.
 */
export function groupSettings(names: readonly string[]): { area: SettingArea; names: string[] }[] {
  const order = Object.keys(SETTING_TITLES);
  const rank = (n: string) => {
    const i = order.indexOf(n);
    return i < 0 ? order.length : i;
  };
  const byArea = new Map<string, string[]>();
  for (const n of names) {
    const area = SETTING_AREAS.find((a) => a.prefixes.some((p) => n.startsWith(p))) ?? OTHER_AREA;
    byArea.set(area.id, [...(byArea.get(area.id) ?? []), n]);
  }
  return [...SETTING_AREAS, OTHER_AREA]
    .filter((a) => byArea.has(a.id))
    .map((area) => ({ area, names: (byArea.get(area.id) ?? []).sort((a, b) => rank(a) - rank(b) || a.localeCompare(b)) }));
}
