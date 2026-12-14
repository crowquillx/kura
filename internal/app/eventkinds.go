package app

import "sort"

// EventKind describes one kind of row in the event log.
type EventKind struct {
	Kind        string `json:"kind"`
	Description string `json:"description"`
}

// eventKindText is every kind Kura writes to the event log. A test reads the
// source for the kinds passed to Emit and fails when one is missing here,
// so the Events filter and the webhook settings can offer the whole list.
var eventKindText = map[string]string{
	"acquisition.candidate_skipped":          "A candidate release was passed over while an acquisition was searching.",
	"acquisition.broken_step":                "Kura moved on what it does about an acquisition its backend keeps reporting broken: a recheck asked for, the same release added again, or a replacement wanted.",
	"acquisition.imported":                   "The files of an acquisition were imported into the library.",
	"acquisition.last_resort":                "An acquisition ran out of candidates and went back to a usenet release it had passed over as an obfuscated pack (search.obfuscated_packs avoid).",
	"acquisition.nzb_fetch_failed":           "Kura could not fetch or read the NZB of a usenet candidate; the backend was given the link instead, as before.",
	"acquisition.owned_elsewhere":            "A grab was refused or allowed with a warning because a reference library holds the franchise.",
	"acquisition.reconcile_braked":           "Too many acquisitions of one storage root missed files in one health check on a healthy mount; none of them moved toward removal in that pass.",
	"acquisition.transition":                 "An acquisition moved from one lifecycle state to another.",
	"anidb.file_found":                       "A file lookup was answered with an AniDB file record, by ani.zip's file API or by AniDB.",
	"anidb.metadata_stored":                  "AniDB metadata of an anime was stored.",
	"anilist.connected":                      "An AniList account was connected.",
	"anilist.disconnected":                   "The AniList account was disconnected and its token removed.",
	"anilist.synced":                         "An AniList list sync ran.",
	"anime.added":                            "An anime entered the library: its first file was identified.",
	"anime.promoted":                         "A provisional anime was bound to an AniDB ID.",
	"anime.provisional_created":              "A provisional anime was created for files the datasets do not know.",
	"asset.backend_broken":                   "A download backend reported the content of a file as broken.",
	"asset.changed":                          "A file changed state (available, missing, mount unavailable).",
	"asset.discovered":                       "A scan found a new file.",
	"auth.api_key_created":                   "An API key was created.",
	"auth.api_key_revoked":                   "An API key was revoked.",
	"auth.password_changed":                  "The administrator's password was changed.",
	"auth.setup":                             "First-run setup created the administrator.",
	"backend.changed":                        "A download backend was created, changed or deleted.",
	"backend.destructive_call":               "Kura asked a backend to remove content (audited).",
	"backup.created":                         "A backup archive was written.",
	"blocklist.added":                        "A release was added to the blocklist.",
	"blocklist.removed":                      "A release was taken off the blocklist.",
	"dataset.activated":                      "A mapping dataset import became the active one.",
	"dataset.rejected":                       "A mapping dataset download was rejected; the last good import stays.",
	"datasets.activated":                     "A dataset update finished and the index was swapped.",
	"datasets.rejected":                      "A dataset update was rejected as a whole.",
	"identification.decided":                 "A person confirmed, rejected or ignored an identification.",
	"identification.reopened":                "A decision was undone and the file went back to review.",
	"indexer.changed":                        "An indexer was created, changed or deleted.",
	"library.entry_changed":                  "A published library entry was created, retargeted or moved.",
	"library.entry_removed":                  "A published library entry was removed.",
	"mapping_override.created":               "A mapping override was created.",
	"mapping_override.deleted":               "A mapping override was deleted.",
	"mapping_override.updated":               "A mapping override was edited or switched.",
	"match_rule.deleted":                     "A remembered match rule was deleted.",
	"match_rule.saved":                       "A match rule was remembered from a confirmation.",
	"media_server.request":                   "A scan request was sent to the media server.",
	"monitor.changed":                        "A monitor was created, changed or deleted.",
	"monitor.searched":                       "A monitor's search ran.",
	"monitor.skipped":                        "A monitor's search was skipped.",
	"ownership.conflict":                     "A library anime belongs to a franchise a reference library holds.",
	"ownership.resolved":                     "An ownership conflict no longer holds.",
	"presentation.converted":                 "A presentation was converted to another mode.",
	"presentation.created":                   "A presentation was created.",
	"presentation.deleted":                   "A presentation was deleted.",
	"presentation.season_order_changed":      "The season order mode of a presentation, or the season order of one show, was set.",
	"presentation.season_placed":             "An anime was placed by hand in a show and season.",
	"presentation.seasons_reordered":         "A publish renumbered a show's seasons into the order of release.",
	"presentation.show_id_mode_changed":      "The show ID mode of a presentation or of one show was changed.",
	"presentation.show_tmdb_layout_mismatch": "A show in show ID mode tmdb gained a season that TMDB numbers otherwise: a media server that numbers the show by TMDB puts files on the wrong episodes.",
	"presentation.show_renamed":              "A stored show was renamed.",
	"presentation.show_renumbered":           "The seasons of a stored show were renumbered.",
	"presentation.updated":                   "A presentation was changed.",
	"publish.new_show_deferred":              "A publish held back new anime whose relations are not known yet, so that they do not start a show of their own; their metadata is fetched and a publish follows.",
	"publish.applied":                        "A publish changed the symlink library.",
	"publish.rebuilt":                        "The library was rebuilt from the database.",
	"publish.recovered":                      "An interrupted publish was recovered at start-up.",
	"publish.removals_refused":               "The mass-removal gate held back a publish's link removals; the rest of the plan was applied.",
	"arr_source.changed":                     "An Arr instance was registered, changed or removed.",
	"quality_profile.arr_sync_failed":        "A quality profile could not be synced from its Arr instance; the last good copy stays in use.",
	"quality_profile.arr_synced":             "A sync from an Arr instance changed a quality profile's formats, scores or qualities.",
	"quality_profile.changed":                "A quality profile was created, changed or deleted.",
	"reference.scanned":                      "A reference library was listed.",
	"rss.synced":                             "An RSS sync ran.",
	"scan.events_capped":                     "A scan or re-identification wrote its share of per-file events and counted the rest.",
	"scan.completed":                         "A scan of a library root finished.",
	"secrets.reset":                          "The stored secrets were reset.",
	"secrets.sealed":                         "Stored secrets were encrypted at start-up.",
	"settings.changed":                       "Settings were changed.",
	"source.changed":                         "A library link of a file changed.",
	"source.removed":                         "A library link of a file was removed.",
	"source_finding.detected":                "A wrong library link was detected.",
	"source_finding.resolved":                "A wrong library link no longer exists.",
	"storage_root.created":                   "A storage root was created.",
	"storage_root.deleted":                   "A storage root was deleted.",
	"storage_root.updated":                   "A storage root was changed.",
	"webhook.changed":                        "A webhook was created, changed or deleted.",
}

// EventKinds lists every kind of event Kura writes, sorted by kind.
func EventKinds() []EventKind {
	out := make([]EventKind, 0, len(eventKindText))
	for k, d := range eventKindText {
		out = append(out, EventKind{Kind: k, Description: d})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Kind < out[j].Kind })
	return out
}

// KnownEventKind reports whether kind is one Kura writes.
func KnownEventKind(kind string) bool { _, ok := eventKindText[kind]; return ok }
