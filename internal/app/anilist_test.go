package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/anilist"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/quality"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/testfakes"
)

const (
	alClientSecret = "anilist-client-secret-value"
	alToken        = "anilist-access-token-value"
	alRedirect     = "https://kura.example/api/v1/anilist/oauth/callback"
	alViewer       = 4242
)

// accountRig is the metadata rig with an AniList account to connect and a
// quality profile for the rules.
type accountRig struct {
	*metaRig
	profile int64
}

func newAccountRig(t *testing.T) *accountRig {
	t.Helper()
	r := &accountRig{metaRig: newMetaRig(t, library.ModeAniDB)}
	r.al.ClientID, r.al.ClientSecret, r.al.RedirectURI = "4242", alClientSecret, alRedirect
	r.al.Accounts[alToken] = testfakes.AniListAccount{ID: alViewer, Name: "viewer"}
	r.a.opts.Metadata.AniListAuthorizeURL, r.a.opts.Metadata.AniListTokenURL = "https://anilist.example/api/v2/oauth/authorize", r.al.URL+"/oauth/token"
	doc, _ := json.Marshal(quality.Default())
	var err error
	r.profile, err = r.a.Store.Q().InsertQualityProfile(r.ctx, db.InsertQualityProfileParams{Name: "default", SchemaVersion: quality.SchemaVersion, Document: string(doc),
		CreatedAt: r.a.Store.Now(), UpdatedAt: r.a.Store.Now()})
	r.must(err)
	return r
}

// connect runs the whole authorization as a browser would carry it.
func (r *accountRig) connect() {
	r.t.Helper()
	_, err := r.a.SetAniListSettings(r.ctx, AniListInput{ClientID: ptr("4242"), ClientSecret: alClientSecret})
	r.must(err)
	link, _, err := r.a.StartAniListConnect(r.ctx, alRedirect)
	r.must(err)
	u, _ := url.Parse(link)
	r.al.Codes["code-1"] = alToken
	_, err = r.a.CompleteAniListConnect(r.ctx, u.Query().Get("state"), "code-1")
	r.must(err)
}

func (r *accountRig) lists(lists ...map[string]any) { r.al.Lists[alViewer] = lists }

func (r *accountRig) monitorOf(aid int) (db.Monitor, bool) {
	r.t.Helper()
	m, err := r.a.Store.Q().GetMonitorByAID(r.ctx, int64(aid))
	if errors.Is(err, sql.ErrNoRows) {
		return m, false
	}
	r.must(err)
	return m, true
}

func (r *accountRig) sync() AniListSyncReport {
	r.t.Helper()
	rep, err := r.a.SyncAniList(r.ctx, false)
	r.must(err)
	return rep
}

func (r *accountRig) media(id int) map[string]any { return r.al.Media[id] }

func TestAniListConnect(t *testing.T) {
	r := newAccountRig(t)
	if _, _, err := r.a.StartAniListConnect(r.ctx, alRedirect); !errors.Is(err, ErrAniListNotConfigured) {
		t.Fatalf("connect without a client: %v", err)
	}
	if _, err := r.a.SyncAniList(r.ctx, true); !errors.Is(err, ErrAniListNotConnected) {
		t.Errorf("sync without an account: %v", err)
	}
	if _, err := r.a.SetAniListSettings(r.ctx, AniListInput{OutboundEnabled: ptr(true)}); !errors.Is(err, ErrAniListOutbound) {
		t.Errorf("switching outbound on: %v", err)
	}
	var bad *ErrInvalidAniList
	for field, rules := range map[string]map[string]AniListRule{
		"rules.WATCHING":   {"WATCHING": {Action: AniListIgnore}},
		"rules.CURRENT":    {"CURRENT": {Action: AniListMonitor, Mode: monitor.ModeAll}},
		"rules.PLANNING":   {"PLANNING": {Action: AniListMonitor, ProfileID: r.profile, Mode: monitor.ModeNone}},
		"rules.COMPLETED":  {"COMPLETED": {Action: "delete"}},
		"rules.custom:Fav": {"custom:Fav": {Action: AniListUnmonitored, ProfileID: 999}},
	} {
		if _, err := r.a.SetAniListSettings(r.ctx, AniListInput{Rules: &rules}); !errors.As(err, &bad) || bad.Fields[field] == "" {
			t.Errorf("invalid rule %s: %v", field, err)
		}
	}
	_, err := r.a.SetAniListSettings(r.ctx, AniListInput{ClientID: ptr("4242"), ClientSecret: alClientSecret})
	r.must(err)

	link, expires, err := r.a.StartAniListConnect(r.ctx, alRedirect)
	r.must(err)
	u, _ := url.Parse(link)
	state := u.Query().Get("state")
	if u.Host != "anilist.example" || len(state) != 64 || u.Query().Get("redirect_uri") != alRedirect || u.Query().Get("client_id") != "4242" ||
		strings.Contains(link, alClientSecret) || expires.Sub(r.clock.Now()) != 10*time.Minute {
		t.Fatalf("authorize link: %s", link)
	}
	// The state is stored as a hash only.
	var raw string
	r.must(r.a.Store.ReadDB().QueryRowContext(r.ctx, `SELECT value FROM settings WHERE key = 'anilist'`).Scan(&raw))
	if strings.Contains(raw, state) || strings.Contains(raw, alClientSecret) {
		t.Fatal("the stored configuration holds the state or the client secret in clear")
	}
	// A forged state, a missing code, and a state that waited too long.
	r.al.Codes["code-1"] = alToken
	for name, try := range map[string][2]string{"forged state": {strings.Repeat("0", 64), "code-1"}, "no state": {"", "code-1"}, "no code": {state, ""}} {
		if _, err := r.a.CompleteAniListConnect(r.ctx, try[0], try[1]); !errors.Is(err, ErrAniListState) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if r.al.TokenRequests != 0 {
		t.Fatal("a refused callback reached the token endpoint")
	}
	link, _, err = r.a.StartAniListConnect(r.ctx, alRedirect)
	r.must(err)
	u, _ = url.Parse(link)
	r.clock.Advance(11 * time.Minute)
	if _, err := r.a.CompleteAniListConnect(r.ctx, u.Query().Get("state"), "code-1"); !errors.Is(err, ErrAniListState) || r.al.TokenRequests != 0 {
		t.Fatalf("an expired state: %v", err)
	}
	// A code AniList refuses.
	link, _, _ = r.a.StartAniListConnect(r.ctx, alRedirect)
	u, _ = url.Parse(link)
	if _, err := r.a.CompleteAniListConnect(r.ctx, u.Query().Get("state"), "wrong-code"); !errors.Is(err, anilist.ErrOAuth) || strings.Contains(err.Error(), "wrong-code") {
		t.Fatalf("a refused code: %v", err)
	}
	if st, _ := r.a.AniListStatus(r.ctx); st.Connected || !st.ClientSecretSet || !st.Available {
		t.Fatalf("status before connecting: %+v", st)
	}

	// The real thing.
	link, _, _ = r.a.StartAniListConnect(r.ctx, alRedirect)
	u, _ = url.Parse(link)
	cfg, err := r.a.CompleteAniListConnect(r.ctx, u.Query().Get("state"), "code-1")
	r.must(err)
	// A state is good once.
	r.al.Codes["code-2"] = alToken
	if _, err := r.a.CompleteAniListConnect(r.ctx, u.Query().Get("state"), "code-2"); !errors.Is(err, ErrAniListState) || r.al.TokenRequests != 2 {
		t.Fatalf("a state used twice: %v after %d token requests", err, r.al.TokenRequests)
	}
	if !cfg.Connected() || cfg.UserName != "viewer" || cfg.UserID != alViewer || !cfg.InboundEnabled || cfg.OutboundEnabled {
		t.Fatalf("connected account: %+v", cfg)
	}
	st, err := r.a.AniListStatus(r.ctx)
	r.must(err)
	if !st.Connected || st.User != "viewer" || !st.InboundEnabled || st.Outbound.Enabled || st.Outbound.Available || st.Outbound.Reason == "" || st.TokenExpiresAt == "" ||
		st.Rules["CURRENT"].Action != AniListUnmonitored || st.Rules["PLANNING"].Action != AniListUnmonitored || len(st.Lists) != len(anilist.Statuses) {
		t.Errorf("status: %+v", st)
	}
	// Sealed at rest, and in no event.
	r.must(r.a.Store.ReadDB().QueryRowContext(r.ctx, `SELECT value FROM settings WHERE key = 'anilist'`).Scan(&raw))
	dump, err := r.a.Store.Dump(r.ctx, "events")
	r.must(err)
	for _, secret := range []string{alToken, alClientSecret, "code-1"} {
		if strings.Contains(raw, secret) || strings.Contains(dump, secret) {
			t.Errorf("%q is stored in clear or in the event log", secret)
		}
	}
	if !strings.Contains(dump, "anilist.connected") {
		t.Error("no anilist.connected event")
	}

	// Disconnecting removes the token and nothing else.
	r.must(r.a.DisconnectAniList(r.ctx))
	if st, _ := r.a.AniListStatus(r.ctx); st.Connected || st.User != "" || !st.ClientSecretSet || st.Rules["CURRENT"].Action != AniListUnmonitored {
		t.Errorf("status after disconnecting: %+v", st)
	}
	if err := r.a.DisconnectAniList(r.ctx); !errors.Is(err, ErrAniListNotConnected) {
		t.Errorf("disconnecting twice: %v", err)
	}
}

// TestAniListSync: the rules create monitors; a dry run says exactly what
// the sync then does; an entry that leaves AniList deletes nothing and
// stops only a monitor the rule made and nothing was grabbed for.
func TestAniListSync(t *testing.T) {
	r := newAccountRig(t)
	r.connect()
	shiro, zoku, nagai := r.media(alShiro), r.media(alZoku), r.media(alNagai)
	// An entry AniList knows under an ID the datasets lack, found through
	// its MyAnimeList ID; and one nothing maps.
	unknown := testfakes.AniListMedia(990009, "Nowhere", "Doko ni mo", [3]int{2024, 1, 1}, "FINISHED")
	r.lists(
		testfakes.AniListList("Watching", "CURRENT", false, testfakes.AniListEntry(shiro, "CURRENT", 2), testfakes.AniListEntry(nagai, "CURRENT", 0)),
		testfakes.AniListList("Planning", "PLANNING", false, testfakes.AniListEntry(zoku, "PLANNING", 0), testfakes.AniListEntry(unknown, "PLANNING", 0)),
		testfakes.AniListList("Completed", "COMPLETED", false, testfakes.AniListEntry(unknown, "COMPLETED", 12)),
		testfakes.AniListList("Favourites", "", true, testfakes.AniListEntry(shiro, "CURRENT", 2)),
	)
	// A monitor a person made, for an anime that is on no list.
	now := r.a.Store.Now()
	manual, err := r.a.Store.Q().InsertMonitor(r.ctx, db.InsertMonitorParams{AnidbAid: 999001, Mode: monitor.ModeAll, ProfileID: r.profile, Episodes: "[]", Baseline: "{}",
		Enabled: 1, CreatedAt: now, UpdatedAt: now})
	r.must(err)
	rules := map[string]AniListRule{"CURRENT": {Action: AniListMonitor, ProfileID: r.profile, Mode: monitor.ModeFuture}, "PLANNING": {Action: AniListUnmonitored},
		"custom:Favourites": {Action: AniListIgnore}}
	_, err = r.a.SetAniListSettings(r.ctx, AniListInput{Rules: &rules})
	r.must(err)

	// The dry run: what would change, and nothing changed.
	events := func() string {
		d, err := r.a.Store.Dump(r.ctx, "events", "monitors", "anilist_entries", "anilist_rule_monitors")
		r.must(err)
		return d
	}
	before := events()
	dry, err := r.a.SyncAniList(r.ctx, true)
	r.must(err)
	if events() != before {
		t.Fatal("a dry run wrote something")
	}
	if st, _ := r.a.AniListStatus(r.ctx); st.LastSync != nil {
		t.Error("a dry run is recorded as the last sync")
	}
	if !dry.DryRun || dry.User != "viewer" || dry.Entries != 6 || len(dry.Lists) != 4 || dry.Lists[3].Key != "custom:Favourites" || !dry.Lists[3].Custom || dry.Lists[0].Rule.Action != AniListMonitor ||
		len(dry.ToCreate) != 2 || len(dry.Stop)+len(dry.Resume)+len(dry.Kept)+len(dry.Skipped) != 0 || dry.Outbound.Enabled || dry.Outbound.Sent != 0 {
		t.Fatalf("dry run: %+v", dry)
	}
	if c := dry.ToCreate[0]; c.AID != testfakes.AIDShiro || c.Action != AniListMonitor || c.Mode != monitor.ModeFuture || c.ProfileID != r.profile || c.List != "CURRENT" || c.MonitorID != 0 || c.Title != "Castle of the Storehouse" {
		t.Errorf("the monitor for the watched anime: %+v", c)
	}
	if c := dry.ToCreate[1]; c.AID != testfakes.AIDShiroZoku || c.Action != AniListUnmonitored || c.Mode != monitor.ModeNone || c.ProfileID != r.profile || c.List != "PLANNING" {
		t.Errorf("the unmonitored add: %+v", c)
	}
	// Unmapped entries of lists with a rule are reported once each; the
	// COMPLETED list has no rule, so its entry is nobody's concern.
	if len(dry.Unmapped) != 2 || dry.Unmapped[0].MediaID != alNagai || dry.Unmapped[0].List != "CURRENT" || dry.Unmapped[1].MediaID != 990009 || dry.Unmapped[1].Title != "Nowhere" {
		t.Errorf("unmapped: %+v", dry.Unmapped)
	}

	// The sync does what the dry run said.
	rep := r.sync()
	if len(rep.ToCreate) != 2 || rep.ToCreate[0].AID != dry.ToCreate[0].AID || rep.ToCreate[1].AID != dry.ToCreate[1].AID || rep.ToCreate[0].MonitorID == 0 || len(rep.Unmapped) != 2 {
		t.Fatalf("sync: %+v", rep)
	}
	mShiro, ok := r.monitorOf(testfakes.AIDShiro)
	if !ok || mShiro.Mode != monitor.ModeFuture || mShiro.Enabled != 1 || mShiro.ProfileID != r.profile || mShiro.Baseline == "{}" {
		t.Fatalf("the rule's monitor: %+v", mShiro)
	}
	mZoku, ok := r.monitorOf(testfakes.AIDShiroZoku)
	if !ok || mZoku.Mode != monitor.ModeNone || mZoku.Enabled != 1 {
		t.Fatalf("the unmonitored add: %+v", mZoku)
	}
	st, _ := r.a.AniListStatus(r.ctx)
	if st.LastSync == nil || !st.LastSync.OK || st.LastSync.Created != 2 || st.LastSync.Unmapped != 2 || st.RuleMonitors != 2 || st.Lists[0].Key != "CURRENT" || st.Lists[0].Entries != 2 {
		t.Errorf("status after the sync: %+v %+v", st.LastSync, st.Lists)
	}
	no := false
	unmapped, err := r.a.AniListEntries(r.ctx, &no, "")
	r.must(err)
	all, _ := r.a.AniListEntries(r.ctx, nil, "")
	current, _ := r.a.AniListEntries(r.ctx, nil, "CURRENT")
	if len(unmapped) != 3 || len(all) != 6 || len(current) != 2 || current[0].Title != "Castle of the Storehouse" || current[0].MappedBy != "anilist" || current[0].AIDs[0] != testfakes.AIDShiro || current[0].Progress != 2 {
		t.Errorf("entries: %d unmapped, %d in all, CURRENT %+v", len(unmapped), len(all), current)
	}
	// A second sync changes nothing.
	if again := r.sync(); len(again.ToCreate)+len(again.Stop)+len(again.Resume) != 0 || len(again.Skipped) != 2 || again.Skipped[0].Reason != "already_monitored" {
		t.Fatalf("second sync: %+v", again)
	}

	// The MyAnimeList ID maps an entry the AniList link does not.
	viaMal := testfakes.AniListMedia(990010, "By MAL", "MAL de", [3]int{2021, 4, 4}, "RELEASING")
	viaMal["idMal"] = 770002
	e := testfakes.AniListEntry(viaMal, "PLANNING", 0)
	r.lists(testfakes.AniListList("Watching", "CURRENT", false, testfakes.AniListEntry(shiro, "CURRENT", 2)), testfakes.AniListList("Planning", "PLANNING", false, e))
	if rep := r.sync(); len(rep.Stop) != 0 || len(rep.Unmapped) != 0 || len(rep.Skipped) != 2 {
		t.Fatalf("an entry mapped through MyAnimeList: %+v", rep)
	}
	if got, _ := r.a.AniListEntries(r.ctx, nil, "PLANNING"); len(got) != 1 || got[0].MappedBy != "mal" || got[0].AIDs[0] != testfakes.AIDShiroZoku {
		t.Errorf("mapped through MyAnimeList: %+v", got)
	}

	// The sequel leaves the lists: its monitor was made by the rule and
	// nothing was grabbed, so it is switched off. Nothing is deleted.
	r.lists(testfakes.AniListList("Watching", "CURRENT", false, testfakes.AniListEntry(shiro, "CURRENT", 3)))
	dry, err = r.a.SyncAniList(r.ctx, true)
	r.must(err)
	if len(dry.Stop) != 1 || dry.Stop[0].AID != testfakes.AIDShiroZoku || dry.Stop[0].Reason != "left_the_lists" {
		t.Fatalf("dry run of a removal: %+v", dry)
	}
	if m, _ := r.monitorOf(testfakes.AIDShiroZoku); m.Enabled != 1 {
		t.Fatal("the dry run stopped the monitor")
	}
	rep = r.sync()
	if len(rep.Stop) != 1 || rep.Stop[0].MonitorID != mZoku.ID {
		t.Fatalf("removal: %+v", rep)
	}
	if m, ok := r.monitorOf(testfakes.AIDShiroZoku); !ok || m.Enabled != 0 || m.ID != mZoku.ID || m.Mode != monitor.ModeNone {
		t.Fatalf("the stopped monitor: %+v (exists %v)", m, ok)
	}
	if rep := r.sync(); len(rep.Stop) != 0 {
		t.Errorf("a stopped monitor is stopped again: %+v", rep)
	}
	// It comes back: the monitor the sync stopped is switched on again.
	r.lists(testfakes.AniListList("Watching", "CURRENT", false, testfakes.AniListEntry(shiro, "CURRENT", 3)), testfakes.AniListList("Planning", "PLANNING", false, testfakes.AniListEntry(zoku, "PLANNING", 0)))
	if rep := r.sync(); len(rep.Resume) != 1 || rep.Resume[0].AID != testfakes.AIDShiroZoku || len(rep.ToCreate) != 0 {
		t.Fatalf("return: %+v", rep)
	}
	if m, _ := r.monitorOf(testfakes.AIDShiroZoku); m.Enabled != 1 || m.ID != mZoku.ID {
		t.Fatalf("the resumed monitor: %+v", m)
	}

	// Something was grabbed for the watched anime, then it leaves the
	// lists: the monitor stays as it is.
	r.clock.Advance(time.Minute)
	_, err = r.a.Store.Q().InsertAcquisition(r.ctx, db.InsertAcquisitionParams{AnidbAid: testfakes.AIDShiro, MonitorID: sql.NullInt64{Int64: mShiro.ID, Valid: true},
		Ownership: "managed", State: "available", Protocol: "torrent", InfoHash: strings.Repeat("b", 40), Title: "Kura no Shiro - 01", Candidates: "[]", Action: "grab",
		CreatedAt: r.a.Store.Now(), UpdatedAt: r.a.Store.Now()})
	r.must(err)
	r.lists(testfakes.AniListList("Planning", "PLANNING", false, testfakes.AniListEntry(zoku, "PLANNING", 0)), testfakes.AniListList("Favourites", "", true, testfakes.AniListEntry(shiro, "CURRENT", 3)))
	rep = r.sync()
	if len(rep.Stop) != 0 || len(rep.Kept) != 1 || rep.Kept[0].AID != testfakes.AIDShiro || rep.Kept[0].Reason != "grabbed_since" {
		t.Fatalf("removal after a grab: %+v", rep)
	}
	if m, _ := r.monitorOf(testfakes.AIDShiro); m.Enabled != 1 {
		t.Fatal("a monitor something was grabbed for was stopped")
	}

	// An empty answer is not "everything was removed".
	r.lists()
	rep = r.sync()
	if !rep.StopsWithheld || len(rep.Stop) != 0 {
		t.Fatalf("an empty answer: %+v", rep)
	}
	if m, _ := r.monitorOf(testfakes.AIDShiroZoku); m.Enabled != 1 {
		t.Fatal("an empty answer stopped a monitor")
	}
	// Through all of it the monitor a person made was never touched, no
	// monitor was deleted, and nothing was sent to AniList.
	rows, err := r.a.Store.Q().ListMonitors(r.ctx)
	r.must(err)
	if len(rows) != 3 || rows[0].ID != manual || rows[0].Enabled != 1 || rows[0].UpdatedAt != now {
		t.Errorf("monitors at the end: %+v", rows)
	}
	if len(r.al.Saved) != 0 {
		t.Errorf("progress was sent to AniList: %v", r.al.Saved)
	}

	// The inbound switch: off, the sync does not run and nothing stops.
	_, err = r.a.SetAniListSettings(r.ctx, AniListInput{InboundEnabled: ptr(false)})
	r.must(err)
	if _, err := r.a.SyncAniList(r.ctx, false); !errors.Is(err, ErrAniListInboundOff) {
		t.Errorf("sync with inbound off: %v", err)
	}
	// A refused token is recorded, and the schedule stops asking.
	_, _ = r.a.SetAniListSettings(r.ctx, AniListInput{InboundEnabled: ptr(true)})
	delete(r.al.Accounts, alToken)
	if _, err := r.a.SyncAniList(r.ctx, false); !errors.Is(err, anilist.ErrUnauthorized) {
		t.Fatalf("sync with a revoked token: %v", err)
	}
	if st, _ := r.a.AniListStatus(r.ctx); !st.TokenRefused || st.LastSync.OK || st.LastSync.Error == "" || strings.Contains(st.LastSync.Error, alToken) {
		t.Errorf("status after a refused token: %+v", st.LastSync)
	}
}

// TestAniListOwnedElsewhere: an anime a reference library holds is listed
// as owned elsewhere and gets no monitor from a rule.
func TestAniListOwnedElsewhere(t *testing.T) {
	r := newAccountRig(t)
	r.connect()
	const ref = "/second"
	r.must(r.mem.AddDir(ref + "/Kura no Shiro Zoku [AniDB Anime=800002]/Season 1"))
	r.must(r.mem.AddSymlink(ref+"/Kura no Shiro Zoku [AniDB Anime=800002]/Season 1/Kura no Shiro Zoku - 01.mkv", "/elsewhere/z01.mkv"))
	r.must(r.a.UpsertRoot(r.ctx, "second", importer.RootReference, ref, "", "", false))
	_, err := r.a.ScanReference(r.ctx, "second")
	r.must(err)
	rules := map[string]AniListRule{"CURRENT": {Action: AniListMonitor, ProfileID: r.profile, Mode: monitor.ModeAll}}
	_, err = r.a.SetAniListSettings(r.ctx, AniListInput{Rules: &rules})
	r.must(err)
	r.lists(testfakes.AniListList("Watching", "CURRENT", false, testfakes.AniListEntry(r.media(alShiro), "CURRENT", 1), testfakes.AniListEntry(r.media(alZoku), "CURRENT", 1)))
	rep := r.sync()
	if len(rep.ToCreate) != 1 || rep.ToCreate[0].AID != testfakes.AIDShiro || len(rep.Skipped) != 1 {
		t.Fatalf("sync: %+v", rep)
	}
	s := rep.Skipped[0]
	if s.AID != testfakes.AIDShiroZoku || s.Reason != "owned_elsewhere" || s.Owned == nil || s.Owned.Root != "second" || s.Owned.Relation != library.OwnedSame {
		t.Errorf("owned elsewhere: %+v", s)
	}
	if _, ok := r.monitorOf(testfakes.AIDShiroZoku); ok {
		t.Error("a rule monitors an anime a reference library holds")
	}
}

// TestAniListSuggestions: sequels and prequels of monitored anime that
// Kura neither holds nor monitors, with their air status; never monitored
// by themselves unless the setting says so.
func TestAniListSuggestions(t *testing.T) {
	r := newAccountRig(t)
	now := r.a.Store.Now()
	_, err := r.a.Store.Q().InsertMonitor(r.ctx, db.InsertMonitorParams{AnidbAid: testfakes.AIDShiro, Mode: monitor.ModeAll, ProfileID: r.profile, Episodes: "[]", Baseline: "{}",
		Enabled: 1, CreatedAt: now, UpdatedAt: now})
	r.must(err)
	// Nothing is stored yet, and listing sends nothing.
	list, err := r.a.AniListSuggestions(r.ctx)
	r.must(err)
	if len(list) != 0 || r.al.Requests() != 0 {
		t.Fatalf("suggestions before any record is stored: %+v, %d requests", list, r.al.Requests())
	}
	res, err := r.a.RefreshAniListRelated(r.ctx)
	r.must(err)
	if res.Monitors != 1 || res.Suggestions != 2 || len(res.Created) != 0 || res.Error != "" {
		t.Fatalf("related step: %+v", res)
	}
	sent := r.al.Requests()
	list, err = r.a.AniListSuggestions(r.ctx)
	r.must(err)
	if len(list) != 2 || r.al.Requests() != sent {
		t.Fatalf("suggestions: %+v", list)
	}
	film, zoku := list[0], list[1]
	// The film is a direct sequel no dataset knows: listed, not
	// monitorable. The second season is reached through it.
	if film.MediaID != alMovie || film.Relation != "SEQUEL" || !film.Direct || film.Status != "FINISHED" || film.StartDate != "2020-08-01" || len(film.AIDs) != 0 || film.Monitorable ||
		film.FromAID != testfakes.AIDShiro || film.FromTitle != "Castle of the Storehouse" || film.Title != "Castle of the Storehouse: The Film" {
		t.Errorf("the film: %+v", film)
	}
	if zoku.MediaID != alZoku || zoku.Relation != "SEQUEL" || zoku.Direct || zoku.Status != "RELEASING" || len(zoku.AIDs) != 1 || zoku.AIDs[0] != testfakes.AIDShiroZoku || !zoku.Monitorable || zoku.Owned != nil {
		t.Errorf("the second season: %+v", zoku)
	}
	// The default: nothing was monitored by itself.
	if _, ok := r.monitorOf(testfakes.AIDShiroZoku); ok {
		t.Fatal("a sequel was monitored without the setting")
	}
	// With the setting, and only for a direct sequel: the second season
	// is reached through the film, so it still is not.
	if bad, err := r.a.SetSettings(r.ctx, map[string]json.RawMessage{SettingAniListAutoSequels: json.RawMessage("true")}); err != nil || len(bad) != 0 {
		t.Fatal(bad, err)
	}
	if res, err := r.a.RefreshAniListRelated(r.ctx); err != nil || len(res.Created) != 0 {
		t.Fatalf("auto-monitor of an indirect sequel: %+v %v", res, err)
	}
	// Once it is monitored, by whomever, it is no suggestion any more.
	_, err = r.a.Store.Q().InsertMonitor(r.ctx, db.InsertMonitorParams{AnidbAid: testfakes.AIDShiroZoku, Mode: monitor.ModeNone, ProfileID: r.profile, Episodes: "[]", Baseline: "{}",
		Enabled: 1, CreatedAt: now, UpdatedAt: now})
	r.must(err)
	list, _ = r.a.AniListSuggestions(r.ctx)
	if len(list) != 1 || list[0].MediaID != alMovie {
		t.Errorf("suggestions once the sequel is monitored: %+v", list)
	}
}

// TestAniListAutoSequel: with anilist.auto_monitor_sequels a direct sequel
// gets a monitor like its predecessor's; a reference library's anime never
// does.
func TestAniListAutoSequel(t *testing.T) {
	r := newAccountRig(t)
	rel := func(typ string, id int) testfakes.AniListRel { return testfakes.AniListRel{Type: typ, ID: id} }
	r.al.Media[alShiro] = testfakes.AniListMedia(alShiro, "Castle of the Storehouse", "Kura no Shiro", [3]int{2020, 1, 5}, "FINISHED", rel("SEQUEL", alZoku))
	r.al.Media[alZoku] = testfakes.AniListMedia(alZoku, "Castle of the Storehouse: Part 2", "Kura no Shiro Zoku", [3]int{2021, 4, 4}, "NOT_YET_RELEASED", rel("PREQUEL", alShiro))
	now := r.a.Store.Now()
	_, err := r.a.Store.Q().InsertMonitor(r.ctx, db.InsertMonitorParams{AnidbAid: testfakes.AIDShiro, Mode: monitor.ModeFuture, ProfileID: r.profile, Episodes: "[]", Baseline: "{}",
		Enabled: 1, CreatedAt: now, UpdatedAt: now})
	r.must(err)
	if res, err := r.a.RefreshAniListRelated(r.ctx); err != nil || res.Suggestions != 1 || len(res.Created) != 0 {
		t.Fatalf("without the setting: %+v %v", res, err)
	}
	if bad, err := r.a.SetSettings(r.ctx, map[string]json.RawMessage{SettingAniListAutoSequels: json.RawMessage("true")}); err != nil || len(bad) != 0 {
		t.Fatal(bad, err)
	}
	res, err := r.a.RefreshAniListRelated(r.ctx)
	r.must(err)
	if len(res.Created) != 1 || res.Created[0].AID != testfakes.AIDShiroZoku || res.Created[0].Mode != monitor.ModeFuture {
		t.Fatalf("with the setting: %+v", res)
	}
	m, ok := r.monitorOf(testfakes.AIDShiroZoku)
	if !ok || m.Mode != monitor.ModeFuture || m.ProfileID != r.profile {
		t.Fatalf("the sequel's monitor: %+v", m)
	}
	// It is not a list rule's monitor: a list sync never stops it.
	r.connect()
	r.lists(testfakes.AniListList("Watching", "CURRENT", false, testfakes.AniListEntry(r.media(alShiro), "CURRENT", 1)))
	if rep := r.sync(); len(rep.Stop) != 0 {
		t.Errorf("a list sync stopped an auto-monitored sequel: %+v", rep)
	}
	// The job runs both halves and reports them.
	_, _, err = r.a.EnqueueAniListSync(r.ctx)
	r.must(err)
	var out AniListJobResult
	r.must(json.Unmarshal(r.run(KindAniListSync), &out))
	if out.Lists == nil || out.Lists.User != "viewer" || out.Related.Monitors != 2 || out.Skipped != "" {
		t.Errorf("job result: %+v", out)
	}
	// Scheduled while connected; not when the interval is 0.
	if s := r.a.aniListSchedules(r.ctx); len(s) != 1 || s[0].Every != 6*time.Hour {
		t.Errorf("schedule: %+v", s)
	}
	if bad, err := r.a.SetSettings(r.ctx, map[string]json.RawMessage{SettingAniListSyncHours: json.RawMessage("0")}); err != nil || len(bad) != 0 {
		t.Fatal(bad, err)
	}
	if s := r.a.aniListSchedules(r.ctx); len(s) != 0 {
		t.Errorf("schedule with the interval at 0: %+v", s)
	}
}
