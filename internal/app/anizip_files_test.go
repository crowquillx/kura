package app

import (
	"context"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/anilist"
	"github.com/crowquillx/kura/internal/anizip"
	"github.com/crowquillx/kura/internal/artwork"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
)

// filesRig is the AniDB rig plus fakes of ani.zip's two services: the
// mapping API and the file-record API. Nothing in it contacts ani.zip.
type filesRig struct {
	*anidbRig
	az    *testfakes.AniZip
	files *testfakes.AniZipFiles
}

func newFilesRig(t *testing.T) *filesRig {
	t.Helper()
	f := &filesRig{az: testfakes.NewAniZip(), files: testfakes.NewAniZipFiles()}
	t.Cleanup(f.az.Close)
	t.Cleanup(f.files.Close)
	nowait := func(context.Context, time.Duration) error { return nil }
	f.anidbRig = newAniDBRigWith(t, func(o *Options) {
		o.Metadata = MetadataServices{AniZipURL: f.az.URL, AniZipFilesURL: f.files.URL,
			Tune: func(_ *anilist.Client, az *anizip.Client, _ *artwork.Cache) { az.HTTP.Sleep = nowait }}
		o.TuneAniZipFiles = func(c *anizip.Files) { c.HTTP.Sleep = nowait }
	})
	return f
}

// mapping gives the fake mapping API the episodes of Kura no Shiro with
// their AniDB episode IDs: 8100001 for episode 1, and so on.
func (f *filesRig) mapping(episodes ...int) {
	var eps []testfakes.AniZipEpisode
	for _, n := range episodes {
		eps = append(eps, testfakes.AniZipEpisode{Label: strconv.Itoa(n), Title: "Episode " + strconv.Itoa(n), AirDate: "2020-01-05", EID: 8100000 + n})
	}
	f.az.Replies[testfakes.AIDShiro] = testfakes.AniZipReply(testfakes.AIDShiro, 0, "Zip Shiro", nil, eps...)
}

func (f *filesRig) row(ed2k string, size int64) db.AnidbFileLookup {
	f.t.Helper()
	row, err := f.a.Store.Q().GetAniDBFileLookup(f.ctx, db.GetAniDBFileLookupParams{Ed2k: ed2k, Size: size})
	f.must(err)
	return row
}

// TestAniZipFileRecordVerifies: ani.zip's file API has the record of the
// hash an index supplied, with the file's exact size. The episode ID in it
// is known to nothing local, so the anime's mapping is fetched once and
// translates it. The file becomes "verified", labelled as a record that came
// from ani.zip, and AniDB's UDP API, although configured, is never asked.
func TestAniZipFileRecordVerifies(t *testing.T) {
	f := newFilesRig(t)
	f.configure(nil)
	f.mapping(1, 2, 3)
	asset := f.acquire(shiro3, shiroSize, ed2kOf(3))
	f.files.Add(ed2kOf(3), testfakes.AniZipFileReply(9900003, testfakes.AIDShiro, 8100003, shiroSize, ed2kOf(3)))
	// The UDP fake knows the file too: it must not be asked.
	f.file(9900003, shiroSize, ed2kOf(3), shiroRecord(8100003, "03"))

	sched := f.a.anidbSchedules(f.ctx)
	if n := 0; len(sched) == 0 {
		t.Fatal("no schedules")
	} else {
		for _, s := range sched {
			if s.Kind == KindAniDBFileLookups {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("file-lookup schedules: %d in %+v", n, sched)
		}
	}
	res := f.lookups()
	if res.AniZip.Asked != 1 || res.AniZip.Found != 1 || res.Asked != 0 || res.Found != 0 || len(res.Assets) != 1 {
		t.Fatalf("lookup job %+v", res)
	}
	if got := f.udp.Commands(); len(got) != 0 {
		t.Errorf("AniDB was asked although ani.zip had the record: %v", got)
	}
	if f.files.Hits[ed2kOf(3)] != 1 || f.az.Hits[testfakes.AIDShiro] != 1 {
		t.Errorf("requests: files %v, mappings %v", f.files.Hits, f.az.Hits)
	}
	if ua := f.files.LastUserAgent(); !strings.HasPrefix(ua, "Kura/") || strings.Contains(ua, "Shoko") {
		t.Errorf("User-Agent %q", ua)
	}
	i := f.ident(asset)
	if i.Status != "auto" || i.Tier != "verified" || i.ContentVerified != 0 || !strings.Contains(i.Summary, identify.LabelRecordFromAniZip) {
		t.Fatalf("identification %s/%s content_verified=%d: %s", i.Status, i.Tier, i.ContentVerified, i.Summary)
	}
	if got := f.episodes(asset); !reflect.DeepEqual(got, []coverRow{{"R", 3, 0, 100}}) {
		t.Errorf("episodes %v", got)
	}
	ev := f.evidence(i.ID, identify.KindAniDBFile)
	if ev["label"] != identify.LabelRecordFromAniZip || ev["_provenance"] != ProviderAniZipFiles || ev["fid"] != float64(9900003) || ev["content_verified"] != false ||
		ev["group"] != "FakeSubs" || !strings.Contains(ev["note"].(string), "did not ask AniDB") {
		t.Errorf("evidence %v", ev)
	}
	row := f.row(ed2kOf(3), shiroSize)
	if row.State != "found" || row.Source != ProviderAniZipFiles || row.Fid.Int64 != 9900003 || row.AnizipState != "found" || row.AnizipAttempts != 1 || row.Attempts != 0 {
		t.Errorf("stored lookup %+v", row)
	}
	// Found is final: nothing is asked again.
	f.clock.Advance(48 * time.Hour)
	if res := f.lookups(); res.AniZip.Asked != 0 || res.Asked != 0 || f.files.Total() != 1 {
		t.Errorf("asked again: %+v", res)
	}
	st, err := f.a.AniDBStatus(f.ctx)
	f.must(err)
	if !st.AniZipFiles.Enabled || st.AniZipFiles.State != "ok" || st.AniZipFiles.UsedToday != 0 || st.AniZipFiles.Lookups["found"] != 1 ||
		st.FoundBy[ProviderAniZipFiles] != 1 || st.FileLookups["due"] != 0 {
		t.Errorf("status %+v found by %v lookups %v", st.AniZipFiles, st.FoundBy, st.FileLookups)
	}
}

// TestAniZipFileRecordWithRelations: a record that covers further episodes
// gives one row per episode, with the part of each the record states.
func TestAniZipFileRecordWithRelations(t *testing.T) {
	f := newFilesRig(t)
	f.mapping(1, 2, 3)
	const name = "[Grp] A Title Nothing Knows - 01-03 [1080p].mkv"
	asset := f.acquire(name, 2_000_000_000, ed2kOf(13))
	f.files.Add(ed2kOf(13), testfakes.AniZipFileReply(9900013, testfakes.AIDShiro, 8100001, 2_000_000_000, ed2kOf(13),
		testfakes.AniZipFileRelation{AnimeID: testfakes.AIDShiro, EpisodeID: 8100002, Start: 0, End: 100},
		testfakes.AniZipFileRelation{AnimeID: testfakes.AIDShiro, EpisodeID: 8100003, Start: 0, End: 50}))
	// UDP is not configured at all: the ani.zip channel works alone.
	if res := f.lookups(); res.AniZip.Found != 1 || res.Stopped != "udp_not_configured" {
		t.Fatalf("lookup job %+v", res)
	}
	if i := f.ident(asset); i.Tier != "verified" {
		t.Fatalf("identification %s/%s: %s", i.Status, i.Tier, i.Summary)
	}
	if got := f.episodes(asset); !reflect.DeepEqual(got, []coverRow{{"R", 1, 0, 100}, {"R", 2, 0, 100}, {"R", 3, 0, 50}}) {
		t.Errorf("episodes %v", got)
	}
}

// TestAniZipSizeMismatchIsNotAMatch: a record for the hash whose size is
// not the file's is not this file. Why is recorded, ani.zip is not asked
// again, and the lookup falls to AniDB.
func TestAniZipSizeMismatchIsNotAMatch(t *testing.T) {
	f := newFilesRig(t)
	f.configure(nil)
	f.mapping(3)
	asset := f.acquire(shiro3, shiroSize, ed2kOf(3))
	f.files.Add(ed2kOf(3), testfakes.AniZipFileReply(9900999, testfakes.AIDShiro, 8100003, shiroSize+1, ed2kOf(3)))
	res := f.lookups()
	if res.AniZip.Asked != 1 || res.AniZip.Mismatch != 1 || res.AniZip.Found != 0 || res.Asked != 1 || res.NotFound != 1 {
		t.Fatalf("lookup job %+v", res)
	}
	row := f.row(ed2kOf(3), shiroSize)
	if row.AnizipState != "mismatch" || !strings.Contains(row.AnizipNote, "size") || row.State != "not_found" || row.Fid.Valid {
		t.Errorf("stored lookup %+v", row)
	}
	if tier := f.ident(asset).Tier; tier == "verified" {
		t.Error("a record of another size verified the file")
	}
	f.clock.Advance(30 * 24 * time.Hour)
	f.lookups()
	if f.files.Total() != 1 {
		t.Errorf("ani.zip was asked %d times about a mismatch", f.files.Total())
	}
}

// TestAniZip404FallsToAniDB: ani.zip does not know the hash, so AniDB's UDP
// API is asked in the same run, and its record is labelled as its own.
func TestAniZip404FallsToAniDB(t *testing.T) {
	f := newFilesRig(t)
	f.configure(nil)
	asset := f.acquire(shiro3, shiroSize, ed2kOf(3))
	f.file(9900003, shiroSize, ed2kOf(3), shiroRecord(8100003, "03"))
	res := f.lookups()
	if res.AniZip.Asked != 1 || res.AniZip.NotFound != 1 || res.Asked != 1 || res.Found != 1 {
		t.Fatalf("lookup job %+v", res)
	}
	if got := strings.Join(f.udp.Commands(), " "); got != "AUTH FILE" {
		t.Errorf("packets: %s", got)
	}
	i := f.ident(asset)
	ev := f.evidence(i.ID, identify.KindAniDBFile)
	if i.Tier != "verified" || ev["label"] != identify.LabelHashFromIndex || ev["_provenance"] != ProviderAniDBUDP {
		t.Errorf("identification %s, evidence %v", i.Tier, ev)
	}
	if row := f.row(ed2kOf(3), shiroSize); row.State != "found" || row.Source != ProviderAniDBUDP || row.AnizipState != "not_found" {
		t.Errorf("stored lookup %+v", row)
	}
	// AniDB answered: ani.zip's own retry schedule is over for this file.
	f.clock.Advance(48 * time.Hour)
	f.lookups()
	if f.files.Total() != 1 {
		t.Errorf("ani.zip was asked again about a file AniDB resolved (%d requests)", f.files.Total())
	}
}

// TestAniZip404BackoffEnds: a hash ani.zip does not know is asked about
// again after 1 hour, 6 hours, 1 day, 3 days and 1 week, the schedule the
// UDP side uses, and then never again.
func TestAniZip404BackoffEnds(t *testing.T) {
	f := newFilesRig(t)
	f.acquire(shiro3, shiroSize, ed2kOf(3))
	if res := f.lookups(); res.AniZip.Asked != 1 || res.AniZip.NotFound != 1 || f.files.Total() != 1 {
		t.Fatalf("first attempt: %+v", res)
	}
	for n, wait := range FileLookupSchedule {
		row := f.row(ed2kOf(3), shiroSize)
		next, err := time.Parse(time.RFC3339Nano, row.AnizipNextAttemptAt.String)
		f.must(err)
		if row.AnizipState != "not_found" || int(row.AnizipAttempts) != n+1 || next.Sub(f.clock.Now()) > wait || next.Sub(f.clock.Now()) < wait-time.Minute {
			t.Fatalf("after attempt %d: %+v", n+1, row)
		}
		f.clock.Advance(wait - 10*time.Minute)
		if res := f.lookups(); res.AniZip.Asked != 0 {
			t.Fatalf("attempt %d: asked early", n+2)
		}
		f.clock.Advance(11 * time.Minute)
		res := f.lookups()
		if res.AniZip.Asked != 1 || f.files.Total() != n+2 {
			t.Fatalf("attempt %d: %+v (%d requests)", n+2, res, f.files.Total())
		}
		if last := n == len(FileLookupSchedule)-1; last != (res.AniZip.NoRecord == 1) {
			t.Fatalf("attempt %d: %+v", n+2, res)
		}
	}
	if row := f.row(ed2kOf(3), shiroSize); row.AnizipState != "no_record" || row.AnizipNextAttemptAt.Valid {
		t.Fatalf("end of the schedule: %+v", row)
	}
	f.files.Add(ed2kOf(3), testfakes.AniZipFileReply(9900003, testfakes.AIDShiro, 8100003, shiroSize, ed2kOf(3)))
	f.clock.Advance(60 * 24 * time.Hour)
	if res := f.lookups(); res.AniZip.Asked != 0 || f.files.Total() != len(FileLookupSchedule)+1 {
		t.Errorf("asked after the end of the schedule: %+v", res)
	}
}

// TestAniZipUnknownEpisodeIsKeptAndResolvedLater: the record matches, but
// its episode ID translates to nothing: the mapping API does not know the
// anime yet. The record is kept, nothing is guessed, AniDB is not asked
// (ani.zip has a record), and the file API is not asked a second time. Once
// the mapping holds the episode, the kept record resolves.
func TestAniZipUnknownEpisodeIsKeptAndResolvedLater(t *testing.T) {
	f := newFilesRig(t)
	f.configure(nil)
	asset := f.acquire(shiro3, shiroSize, ed2kOf(3))
	f.files.Add(ed2kOf(3), testfakes.AniZipFileReply(9900003, testfakes.AIDShiro, 8100003, shiroSize, ed2kOf(3)))
	f.file(9900003, shiroSize, ed2kOf(3), shiroRecord(8100003, "03"))
	before := f.ident(asset).Tier
	res := f.lookups()
	if res.AniZip.Asked != 1 || res.AniZip.Unresolved != 1 || res.AniZip.Found != 0 || res.Asked != 0 {
		t.Fatalf("lookup job %+v", res)
	}
	row := f.row(ed2kOf(3), shiroSize)
	if row.AnizipState != "unresolved" || !strings.Contains(row.AnizipRecord, "9900003") || !strings.Contains(row.AnizipNote, "8100003") || row.State != "pending" {
		t.Fatalf("stored lookup %+v", row)
	}
	if tier := f.ident(asset).Tier; tier != before || tier == "verified" {
		t.Fatalf("tier %s after an unresolved record (was %s)", tier, before)
	}
	// Not before the retry is due, and never with a request to the file API.
	f.clock.Advance(30 * time.Minute)
	if res := f.lookups(); res.AniZip.Unresolved != 0 || res.AniZip.Asked != 0 {
		t.Fatalf("retried early: %+v", res)
	}
	// The mapping API learns the anime. Its "no such anime" is twelve hours
	// old before it is asked again.
	f.mapping(1, 2, 3)
	f.clock.Advance(13 * time.Hour)
	res = f.lookups()
	if res.AniZip.Found != 1 || res.AniZip.Asked != 0 || f.files.Total() != 1 || len(f.udp.Commands()) != 0 {
		t.Fatalf("after the mapping arrived: %+v, %d file requests, packets %v", res, f.files.Total(), f.udp.Commands())
	}
	if i := f.ident(asset); i.Tier != "verified" || !reflect.DeepEqual(f.episodes(asset), []coverRow{{"R", 3, 0, 100}}) {
		t.Errorf("identification %s/%s, episodes %v", i.Status, i.Tier, f.episodes(asset))
	}
}

// TestAniZipFilesBudget: the daily budget ends the batch; the rest waits for
// the next UTC day, and AniDB is not asked about hashes ani.zip has not
// answered for.
func TestAniZipFilesBudget(t *testing.T) {
	f := newFilesRig(t)
	f.configure(nil)
	f.must(f.a.SetSettingText(f.ctx, SettingAniZipFilesBudget, "1"))
	f.acquire(shiro3, shiroSize, ed2kOf(3))
	f.acquire("[SubsPlease] Kura no Shiro - 04 (1080p) [ABCD0004].mkv", shiroSize+4, ed2kOf(4))
	res := f.lookups()
	if res.AniZip.Asked != 1 || res.AniZip.Stopped != "daily_budget_used" || f.files.Total() != 1 {
		t.Fatalf("first run: %+v (%d requests)", res, f.files.Total())
	}
	// One hash was answered (404) and went on to AniDB; the other waits.
	if res.Asked != 1 || f.count("FILE") != 1 {
		t.Errorf("UDP side: %+v, %d FILE packets", res, f.count("FILE"))
	}
	if res := f.lookups(); res.AniZip.Asked != 0 || res.AniZip.Stopped != "daily_budget_used" || f.files.Total() != 1 {
		t.Fatalf("same day: %+v", res)
	}
	st, err := f.a.AniZipFilesStatus(f.ctx)
	f.must(err)
	if st.UsedToday != 1 || st.DailyBudget != 1 || st.Lookups["pending"] != 1 {
		t.Errorf("status %+v", st)
	}
	f.clock.Advance(24*time.Hour + time.Minute)
	if res := f.lookups(); res.AniZip.Asked != 1 || f.files.Total() != 2 {
		t.Fatalf("next day: %+v (%d requests)", res, f.files.Total())
	}
}

// TestAniZipFilesBackoff: a 429 stops the channel for as long as
// Retry-After says, a 503 without one for fifteen minutes, doubling. While
// it is stopped nothing is sent, and AniDB is not asked in ani.zip's place.
func TestAniZipFilesBackoff(t *testing.T) {
	f := newFilesRig(t)
	f.configure(nil)
	asset := f.acquire(shiro3, shiroSize, ed2kOf(3))
	f.mapping(3)
	f.files.Add(ed2kOf(3), testfakes.AniZipFileReply(9900003, testfakes.AIDShiro, 8100003, shiroSize, ed2kOf(3)))
	f.files.Set(429, "7200")
	res := f.lookups()
	if res.AniZip.Stopped != "backoff" || res.AniZip.Asked != 0 || res.Asked != 0 || f.files.Total() != 1 || len(f.udp.Commands()) != 0 {
		t.Fatalf("429: %+v (%d requests, packets %v)", res, f.files.Total(), f.udp.Commands())
	}
	st, err := f.a.AniZipFilesStatus(f.ctx)
	f.must(err)
	if st.State != "backoff" || st.BackoffUntil == nil || st.BackoffUntil.Sub(f.clock.Now()) != 2*time.Hour || st.BackoffReason != "HTTP 429" || st.UsedToday != 1 {
		t.Fatalf("status %+v", st)
	}
	if row := f.row(ed2kOf(3), shiroSize); row.AnizipState != "pending" || row.AnizipAttempts != 0 {
		t.Errorf("a failed request counted as an answer: %+v", row)
	}
	f.files.Set(0, "")
	f.clock.Advance(time.Hour)
	if res := f.lookups(); res.AniZip.Stopped != "backoff" || f.files.Total() != 1 {
		t.Fatalf("asked during the back-off: %+v", res)
	}
	// After it: a 503 without Retry-After, then again, doubling.
	f.files.Set(503, "")
	f.clock.Advance(time.Hour + time.Minute)
	f.lookups()
	st, _ = f.a.AniZipFilesStatus(f.ctx)
	if f.files.Total() != 2 || st.BackoffUntil == nil || st.BackoffUntil.Sub(f.clock.Now()) != 30*time.Minute {
		t.Fatalf("503 after a 429: %d requests, status %+v", f.files.Total(), st)
	}
	f.files.Set(0, "")
	f.clock.Advance(31 * time.Minute)
	if res := f.lookups(); res.AniZip.Found != 1 || f.files.Total() != 3 {
		t.Fatalf("after the back-off: %+v", res)
	}
	if f.ident(asset).Tier != "verified" || len(f.udp.Commands()) != 0 {
		t.Errorf("tier %s, packets %v", f.ident(asset).Tier, f.udp.Commands())
	}
	// A success clears the failure count: the next stop is fifteen minutes.
	f.acquire("[SubsPlease] Kura no Shiro - 04 (1080p) [ABCD0004].mkv", shiroSize+4, ed2kOf(4))
	f.files.Set(500, "")
	f.lookups()
	if st, _ = f.a.AniZipFilesStatus(f.ctx); st.BackoffUntil == nil || st.BackoffUntil.Sub(f.clock.Now()) != 15*time.Minute {
		t.Errorf("back-off after a success: %+v", st)
	}
}

// TestAniZipFilesSwitches: the channel is off without ani.zip, off with its
// own switch off, and then the job is AniDB's alone, as before.
func TestAniZipFilesSwitches(t *testing.T) {
	f := newFilesRig(t)
	f.acquire(shiro3, shiroSize, ed2kOf(3))
	f.files.Add(ed2kOf(3), testfakes.AniZipFileReply(9900003, testfakes.AIDShiro, 8100003, shiroSize, ed2kOf(3)))
	for _, key := range []string{SettingAniZipEnabled, SettingAniZipFileLookups} {
		f.must(f.a.SetSettingText(f.ctx, key, "false"))
		if f.a.aniZipFilesOn(f.ctx) || len(f.a.anidbSchedules(f.ctx)) != 0 {
			t.Errorf("%s off: the channel is still on", key)
		}
		if res := f.lookups(); res.Stopped != "not_configured" || f.files.Total() != 0 {
			t.Errorf("%s off: %+v (%d requests)", key, res, f.files.Total())
		}
		st, err := f.a.AniZipFilesStatus(f.ctx)
		f.must(err)
		if st.Enabled || st.State != "disabled" {
			t.Errorf("%s off: status %+v", key, st)
		}
		f.must(f.a.SetSettingText(f.ctx, key, "true"))
	}
	// With the switch off and AniDB configured, AniDB is asked at once.
	f.must(f.a.SetSettingText(f.ctx, SettingAniZipFileLookups, "false"))
	f.configure(nil)
	f.file(9900003, shiroSize, ed2kOf(3), shiroRecord(8100003, "03"))
	if res := f.lookups(); res.Found != 1 || f.files.Total() != 0 || f.count("FILE") != 1 {
		t.Errorf("AniDB alone: %+v", res)
	}
}
