package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/crowquillx/kura/internal/anilist"
	"github.com/crowquillx/kura/internal/datasets"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/monitor"
	"github.com/crowquillx/kura/internal/store"
	"github.com/crowquillx/kura/internal/store/db"
	"github.com/crowquillx/kura/internal/worker"
)

// The AniList account integration: an operator connects one account by
// OAuth, and a scheduled sync reads its lists and applies a rule per list.
// docs/anilist.md has the table of which side owns which field.

const (
	// KindAniListSync is the job that reads the account's lists, applies
	// the rules, and looks for sequels and prequels of monitored anime.
	KindAniListSync = "anilist_sync"

	// SettingKeyAniList holds the account configuration as one object. It
	// is not a typed setting: the client secret and the token are sealed
	// and never returned.
	SettingKeyAniList = "anilist"

	UseAniListSecret = "anilist.client_secret"
	UseAniListToken  = "anilist.token"

	// SettingAniListSyncHours is the interval of the scheduled sync.
	SettingAniListSyncHours = "anilist.sync_interval_hours"
	// SettingAniListAutoSequels lets the sync create a monitor for a
	// direct sequel of a monitored anime. Off by default: a suggestion is
	// otherwise only listed.
	SettingAniListAutoSequels = "anilist.auto_monitor_sequels"

	// The actions of a list rule.
	AniListMonitor     = "monitor"
	AniListUnmonitored = "add_unmonitored"
	AniListIgnore      = "ignore"

	// aniListAutoList is the "list" of a monitor auto_monitor_sequels made.
	aniListAutoList = "auto:sequel"
	// aniListStateTTL is how long a started authorization may take.
	aniListStateTTL = 10 * time.Minute
	// aniListMaxSuggestions bounds the walk from one monitored anime.
	aniListMaxFranchise = 60
	// AniListOutboundReason is why outbound sync cannot be switched on.
	AniListOutboundReason = "Kura has no watch data yet, so there is no progress it could send to AniList."
)

func init() {
	SettingDefs = append(SettingDefs,
		SettingDef{Key: SettingAniListSyncHours, Type: "int", Default: 6, Min: 0, Max: 720,
			Description: "Hours between scheduled syncs of the connected AniList account's lists. 0 disables the schedule; a sync can still be started by hand."},
		SettingDef{Key: SettingAniListAutoSequels, Type: "bool", Default: false,
			Description: "Let the AniList sync create a monitor for a direct sequel of a monitored anime, with the profile and the mode of that anime's monitor. Off, a sequel is only listed as a suggestion."},
	)
	JobKinds = append(JobKinds, KindAniListSync)
	sort.Strings(JobKinds)
}

// AniListRule is what the sync does with the anime of one list.
type AniListRule struct {
	// Action is "monitor", "add_unmonitored" or "ignore".
	Action string `json:"action"`
	// ProfileID and Mode are the quality profile and the monitor mode of
	// the monitors a "monitor" rule creates. "add_unmonitored" creates a
	// monitor in mode "none" with ProfileID, or with the first profile.
	ProfileID int64  `json:"profile_id,omitempty"`
	Mode      string `json:"mode,omitempty"`
}

type aniListState struct {
	Hash        string `json:"hash"`
	ExpiresAt   string `json:"expires_at"`
	RedirectURI string `json:"redirect_uri"`
}

// AniListAccount is the stored configuration.
type AniListAccount struct {
	ClientID       string `json:"client_id"`
	ClientSecret   string `json:"client_secret"`
	Token          string `json:"token"`
	TokenExpiresAt string `json:"token_expires_at"`
	UserID         int    `json:"user_id"`
	UserName       string `json:"user_name"`
	ConnectedAt    string `json:"connected_at"`
	// InboundEnabled switches the list sync; it is on once an account is
	// connected. OutboundEnabled is always false: see
	// AniListOutboundReason.
	InboundEnabled  bool `json:"inbound_enabled"`
	OutboundEnabled bool `json:"outbound_enabled"`
	// Rules maps a list key to its rule. A status list's key is the
	// status ("CURRENT"); a custom list's is "custom:<name>". A list
	// without a rule is ignored.
	Rules    map[string]AniListRule `json:"rules"`
	State    *aniListState          `json:"oauth_state,omitempty"`
	LastSync *AniListSyncSummary    `json:"last_sync,omitempty"`
	// TokenRefused is set when AniList refused the token: the account has
	// to be connected again.
	TokenRefused bool `json:"token_refused,omitempty"`
}

// DefaultAniListRules is what a newly connected account starts with: the
// two lists of things to watch are added without monitoring anything, and
// nothing is acquired until the operator picks a profile.
func DefaultAniListRules() map[string]AniListRule {
	return map[string]AniListRule{"CURRENT": {Action: AniListUnmonitored}, "PLANNING": {Action: AniListUnmonitored}}
}

// Connected reports whether a token is stored.
func (c AniListAccount) Connected() bool { return c.Token != "" && c.UserID > 0 }

// AniListSettings reads the configuration with its secrets opened.
func (a *App) AniListSettings(ctx context.Context) (AniListAccount, error) {
	return a.aniListSettings(ctx, a.Store.Setting)
}

// aniListSettingsForUpdate is AniListSettings for a caller that stores the
// configuration again, the one-use state of an authorization included.
func (a *App) aniListSettingsForUpdate(ctx context.Context) (AniListAccount, error) {
	return a.aniListSettings(ctx, a.Store.SettingForUpdate)
}

func (a *App) aniListSettings(ctx context.Context, read readSetting) (AniListAccount, error) {
	var cfg AniListAccount
	_, err := read(ctx, SettingKeyAniList, &cfg)
	cfg.ClientSecret = a.OpenSecret(UseAniListSecret, cfg.ClientSecret)
	cfg.Token = a.OpenSecret(UseAniListToken, cfg.Token)
	if cfg.Rules == nil {
		cfg.Rules = DefaultAniListRules()
	}
	cfg.OutboundEnabled = false
	return cfg, err
}

func (a *App) storeAniList(ctx context.Context, cfg AniListAccount) error {
	var err error
	if cfg.ClientSecret, err = a.SealSecret(UseAniListSecret, cfg.ClientSecret); err != nil {
		return err
	}
	if cfg.Token, err = a.SealSecret(UseAniListToken, cfg.Token); err != nil {
		return err
	}
	return a.Store.SetSetting(ctx, SettingKeyAniList, cfg)
}

// AniListInput is a change of the configuration. A nil field keeps what is
// stored; an empty client secret keeps the stored one.
type AniListInput struct {
	ClientID          *string                 `json:"client_id"`
	ClientSecret      string                  `json:"client_secret"`
	ClearClientSecret bool                    `json:"clear_client_secret"`
	InboundEnabled    *bool                   `json:"inbound_enabled"`
	OutboundEnabled   *bool                   `json:"outbound_enabled"`
	Rules             *map[string]AniListRule `json:"rules"`
}

// ErrInvalidAniList carries the invalid fields of a configuration.
type ErrInvalidAniList struct{ Fields map[string]string }

func (e *ErrInvalidAniList) Error() string { return "the AniList settings are not valid" }

// ErrAniListOutbound refuses to switch outbound sync on.
var ErrAniListOutbound = errors.New(AniListOutboundReason)

// ValidAniListListKey reports whether key names a list: a status, or
// "custom:" and a name.
func ValidAniListListKey(key string) bool {
	if name, ok := strings.CutPrefix(key, "custom:"); ok {
		return name != "" && len(name) <= 200
	}
	for _, s := range anilist.Statuses {
		if s == key {
			return true
		}
	}
	return false
}

// SetAniListSettings validates and stores a change.
func (a *App) SetAniListSettings(ctx context.Context, in AniListInput) (AniListAccount, error) {
	cfg, err := a.aniListSettingsForUpdate(ctx)
	if err != nil {
		return cfg, err
	}
	bad := map[string]string{}
	if in.OutboundEnabled != nil && *in.OutboundEnabled {
		return cfg, ErrAniListOutbound
	}
	if in.ClientID != nil {
		cfg.ClientID = strings.TrimSpace(*in.ClientID)
		if len(cfg.ClientID) > 64 || strings.ContainsAny(cfg.ClientID, " \t\n/?#&") {
			bad["client_id"] = "the client ID AniList shows for the API client, at most 64 characters"
		}
	}
	switch {
	case in.ClearClientSecret && in.ClientSecret != "":
		bad["clear_client_secret"] = "cannot be combined with a new secret"
	case in.ClearClientSecret:
		cfg.ClientSecret = ""
	case in.ClientSecret != "":
		if len(in.ClientSecret) > 256 {
			bad["client_secret"] = "at most 256 characters"
		}
		cfg.ClientSecret = in.ClientSecret
	}
	if in.InboundEnabled != nil {
		cfg.InboundEnabled = *in.InboundEnabled
	}
	if in.Rules != nil {
		rules := map[string]AniListRule{}
		for key, r := range *in.Rules {
			field := "rules." + key
			if !ValidAniListListKey(key) {
				bad[field] = "a list is a status (" + strings.Join(anilist.Statuses, ", ") + ") or custom:<name>"
				continue
			}
			switch r.Action {
			case AniListIgnore:
				r = AniListRule{Action: AniListIgnore}
			case AniListUnmonitored:
				r.Mode = ""
			case AniListMonitor:
				if !monitor.ValidMode(r.Mode) || r.Mode == monitor.ModeSelected || r.Mode == monitor.ModeNone {
					bad[field] = "a monitor rule needs a mode: one of all, future, missing, existing_upgrades, specials"
				}
				if r.ProfileID <= 0 {
					bad[field] = "a monitor rule needs a quality profile"
				}
			default:
				bad[field] = "action is monitor, add_unmonitored or ignore"
			}
			if r.ProfileID != 0 {
				if _, err := a.Store.Q().GetQualityProfile(ctx, r.ProfileID); errors.Is(err, sql.ErrNoRows) {
					bad[field] = "no such quality profile"
				} else if err != nil {
					return cfg, err
				}
			}
			rules[key] = r
		}
		cfg.Rules = rules
	}
	if len(bad) > 0 {
		return cfg, &ErrInvalidAniList{Fields: bad}
	}
	if err := a.storeAniList(ctx, cfg); err != nil {
		return cfg, err
	}
	return cfg, a.Store.Emit(ctx, a.Store.Q(), "settings.changed", map[string]any{"keys": []string{SettingKeyAniList}})
}

// Errors of the OAuth flow.
var (
	ErrAniListNotConfigured = errors.New("the AniList client ID and client secret are not set")
	ErrAniListUnavailable   = errors.New("this build was given no AniList address")
	ErrAniListState         = errors.New("the authorization was not started here, was used already, or took longer than ten minutes")
	ErrAniListNotConnected  = errors.New("no AniList account is connected")
)

func (a *App) aniListOAuth(cfg AniListAccount, redirect string) (anilist.OAuth, error) {
	svc := a.opts.Metadata
	if svc.AniListEndpoint == "" || svc.AniListAuthorizeURL == "" || svc.AniListTokenURL == "" {
		return anilist.OAuth{}, ErrAniListUnavailable
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return anilist.OAuth{}, ErrAniListNotConfigured
	}
	return anilist.OAuth{AuthorizeURL: svc.AniListAuthorizeURL, TokenURL: svc.AniListTokenURL, ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret, RedirectURI: redirect}, nil
}

func oauthStateHash(state string) string {
	sum := sha256.Sum256([]byte(state))
	return hex.EncodeToString(sum[:])
}

// StartAniListConnect begins an authorization: it stores the hash of a
// fresh random state, valid for ten minutes and for one use, and returns
// the address at AniList the operator's browser goes to. redirectURI is
// the callback under Kura's public origin, exactly as it was registered at
// AniList.
func (a *App) StartAniListConnect(ctx context.Context, redirectURI string) (link string, expires time.Time, err error) {
	cfg, err := a.aniListSettingsForUpdate(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	o, err := a.aniListOAuth(cfg, redirectURI)
	if err != nil {
		return "", time.Time{}, err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	state := hex.EncodeToString(raw)
	expires = a.Store.Clock().Add(aniListStateTTL)
	cfg.State = &aniListState{Hash: oauthStateHash(state), ExpiresAt: store.FormatTime(expires), RedirectURI: redirectURI}
	if err := a.storeAniList(ctx, cfg); err != nil {
		return "", time.Time{}, err
	}
	link, err = o.AuthorizeLink(state)
	return link, expires, err
}

// CompleteAniListConnect finishes an authorization: the state must be the
// one StartAniListConnect issued, unused and not expired; the code is
// traded for a token, the token's account is read, and the token is stored
// sealed. The state is spent before anything is sent, whatever follows.
func (a *App) CompleteAniListConnect(ctx context.Context, state, code string) (AniListAccount, error) {
	cfg, err := a.aniListSettingsForUpdate(ctx)
	if err != nil {
		return cfg, err
	}
	st := cfg.State
	if st == nil || state == "" || code == "" || len(code) > 4096 || subtle.ConstantTimeCompare([]byte(oauthStateHash(state)), []byte(st.Hash)) != 1 {
		return cfg, ErrAniListState
	}
	cfg.State = nil
	if err := a.storeAniList(ctx, cfg); err != nil {
		return cfg, err
	}
	if exp, err := store.ParseTime(st.ExpiresAt); err != nil || a.Store.Clock().After(exp) {
		return cfg, ErrAniListState
	}
	o, err := a.aniListOAuth(cfg, st.RedirectURI)
	if err != nil {
		return cfg, err
	}
	client := a.metaClients(ctx).anilist
	tok, err := client.Exchange(ctx, o, code)
	if err != nil {
		return cfg, err
	}
	viewer, err := client.Viewer(ctx, tok.AccessToken)
	if err != nil {
		return cfg, err
	}
	first := !cfg.Connected()
	cfg.Token, cfg.TokenExpiresAt, cfg.UserID, cfg.UserName = tok.AccessToken, store.FormatTime(tok.ExpiresAt), viewer.ID, viewer.Name
	cfg.ConnectedAt, cfg.TokenRefused = a.Store.Now(), false
	if first {
		// Inbound is on once connected; outbound stays off.
		cfg.InboundEnabled = true
	}
	if err := a.storeAniList(ctx, cfg); err != nil {
		return cfg, err
	}
	return cfg, a.Store.Emit(ctx, a.Store.Q(), "anilist.connected", map[string]any{"user_id": viewer.ID, "user": viewer.Name})
}

// DisconnectAniList removes the token and the account. The rules, the
// last-read lists and every monitor stay: nothing in Kura is deleted or
// stopped because an account was disconnected.
func (a *App) DisconnectAniList(ctx context.Context) error {
	cfg, err := a.aniListSettingsForUpdate(ctx)
	if err != nil {
		return err
	}
	if cfg.Token == "" && cfg.UserID == 0 {
		return ErrAniListNotConnected
	}
	user := cfg.UserName
	cfg.Token, cfg.TokenExpiresAt, cfg.UserID, cfg.UserName, cfg.ConnectedAt, cfg.State, cfg.TokenRefused = "", "", 0, "", "", nil, false
	if err := a.storeAniList(ctx, cfg); err != nil {
		return err
	}
	return a.Store.Emit(ctx, a.Store.Q(), "anilist.disconnected", map[string]any{"user": user})
}

// AniListChange is one thing a sync does, or would do, to a monitor.
type AniListChange struct {
	AID       int    `json:"aid"`
	MediaID   int    `json:"anilist_id"`
	Title     string `json:"title"`
	List      string `json:"list"`
	Action    string `json:"action"`
	MonitorID int64  `json:"monitor_id,omitempty"`
	ProfileID int64  `json:"profile_id,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// AniListSkip is an entry a rule applies to and the sync leaves alone.
type AniListSkip struct {
	AID     int    `json:"aid"`
	MediaID int    `json:"anilist_id"`
	Title   string `json:"title"`
	List    string `json:"list"`
	// Reason is "owned_elsewhere", "already_monitored" or
	// "no_quality_profile".
	Reason string             `json:"reason"`
	Owned  *library.Ownership `json:"owned_elsewhere,omitempty"`
}

// AniListUnmapped is an entry the mapping datasets have no AniDB ID for.
type AniListUnmapped struct {
	MediaID int    `json:"anilist_id"`
	Title   string `json:"title"`
	Format  string `json:"format"`
	List    string `json:"list"`
}

// AniListListInfo is one list of the account with its rule.
type AniListListInfo struct {
	Key     string      `json:"key"`
	Name    string      `json:"name"`
	Custom  bool        `json:"custom"`
	Entries int         `json:"entries"`
	Rule    AniListRule `json:"rule"`
}

// AniListSyncSummary is the short form of a report kept as "last sync".
type AniListSyncSummary struct {
	At       string `json:"at"`
	OK       bool   `json:"ok"`
	Error    string `json:"error,omitempty"`
	Entries  int    `json:"entries"`
	Unmapped int    `json:"unmapped"`
	Created  int    `json:"created"`
	Stopped  int    `json:"stopped"`
	Resumed  int    `json:"resumed"`
}

// AniListSyncReport is exactly what a sync changes: a dry run and a real
// run compute it the same way, and the real run then applies it.
type AniListSyncReport struct {
	DryRun  bool              `json:"dry_run"`
	At      string            `json:"at"`
	User    string            `json:"user"`
	Lists   []AniListListInfo `json:"lists"`
	Entries int               `json:"entries"`
	// Create are monitors to create; Stop are rule-made monitors to
	// switch off because their entry left the lists and nothing was
	// grabbed since; Resume are monitors a sync switched off whose entry
	// is back; Kept are rule-made monitors whose entry left and which stay
	// because something was grabbed.
	ToCreate []AniListChange   `json:"create"`
	Stop     []AniListChange   `json:"stop"`
	Resume   []AniListChange   `json:"resume"`
	Kept     []AniListChange   `json:"kept"`
	Skipped  []AniListSkip     `json:"skipped"`
	Unmapped []AniListUnmapped `json:"unmapped"`
	// StopsWithheld is true when AniList returned no entry at all while
	// rule-made monitors exist: an empty answer is not taken as "every
	// entry was removed".
	StopsWithheld bool `json:"stops_withheld"`
	// Outbound says what was sent to AniList: nothing.
	Outbound AniListOutbound `json:"outbound"`
}

// AniListOutbound is the state of the outbound half.
type AniListOutbound struct {
	Enabled   bool   `json:"enabled"`
	Available bool   `json:"available"`
	Sent      int    `json:"sent"`
	Reason    string `json:"reason"`
}

func listKey(l anilist.List) string {
	if l.Custom {
		return "custom:" + l.Name
	}
	if l.Status != "" {
		return strings.ToUpper(l.Status)
	}
	return strings.ToUpper(l.Name)
}

var aniListRank = map[string]int{AniListMonitor: 2, AniListUnmonitored: 1, AniListIgnore: 0, "": 0}

// aniListMapper maps AniList IDs to AniDB IDs: by the datasets' AniList
// link, then by their MyAnimeList link, then by what ani.zip answered for
// an anime Kura already asked about.
type aniListMapper struct {
	data    *datasets.Loaded
	reverse map[int][]int
}

func (a *App) aniListMapper(ctx context.Context) (*aniListMapper, *externalMeta, error) {
	ext, err := a.loadExternal(ctx)
	if err != nil {
		return nil, nil, err
	}
	m := &aniListMapper{reverse: map[int][]int{}}
	if d, _, err := a.Data(ctx); err == nil {
		m.data = d
	}
	for aid, ids := range ext.links {
		for _, id := range ids {
			m.reverse[id] = append(m.reverse[id], aid)
		}
	}
	return m, ext, nil
}

func (m *aniListMapper) aids(mediaID, malID int) ([]int, string) {
	if m.data != nil {
		if got := m.data.Index.AnimeByExternal("anilist", strconv.Itoa(mediaID)); len(got) > 0 {
			return sortedInts(got), "anilist"
		}
		if malID > 0 {
			if got := m.data.Index.AnimeByExternal("mal", strconv.Itoa(malID)); len(got) > 0 {
				return sortedInts(got), "mal"
			}
		}
	}
	if got := m.reverse[mediaID]; len(got) > 0 {
		return sortedInts(got), "metadata"
	}
	return []int{}, ""
}

func sortedInts(in []int) []int {
	out := append([]int(nil), in...)
	sort.Ints(out)
	return out
}

func mediaTitle(e anilist.ListEntry) string {
	if e.Media.Title.English != "" {
		return e.Media.Title.English
	}
	if e.Media.Title.Romaji != "" {
		return e.Media.Title.Romaji
	}
	return fmt.Sprintf("AniList %d", e.MediaID)
}

type aniListPlan struct {
	report  AniListSyncReport
	entries []db.InsertAniListEntryParams
	// clear are rule monitors whose stopped mark is stale: a person
	// switched the monitor on again.
	clear []int64
}

// planAniListSync works out what a sync does with the lists as read. It
// writes nothing.
func (a *App) planAniListSync(ctx context.Context, cfg AniListAccount, lists []anilist.List) (*aniListPlan, error) {
	q := a.Store.Q()
	now := a.Store.Now()
	p := &aniListPlan{report: AniListSyncReport{At: now, User: cfg.UserName, Lists: []AniListListInfo{}, ToCreate: []AniListChange{}, Stop: []AniListChange{},
		Resume: []AniListChange{}, Kept: []AniListChange{}, Skipped: []AniListSkip{}, Unmapped: []AniListUnmapped{},
		Outbound: AniListOutbound{Reason: AniListOutboundReason}}}
	mapper, _, err := a.aniListMapper(ctx)
	if err != nil {
		return nil, err
	}
	owned, err := a.OwnershipIndex(ctx)
	if err != nil {
		return nil, err
	}
	monitors, err := q.ListMonitors(ctx)
	if err != nil {
		return nil, err
	}
	monitored := map[int]db.Monitor{}
	for _, m := range monitors {
		monitored[int(m.AnidbAid)] = m
	}
	profiles, err := q.ListQualityProfileIDs(ctx)
	if err != nil {
		return nil, err
	}
	// Status lists in AniList's own order, then the custom lists by name.
	rank := map[string]int{}
	for i, s := range anilist.Statuses {
		rank[s] = i + 1
	}
	pos := func(l anilist.List) int {
		if n := rank[listKey(l)]; n > 0 && !l.Custom {
			return n
		}
		return len(rank) + 1
	}
	sort.SliceStable(lists, func(i, j int) bool {
		if lists[i].Custom != lists[j].Custom {
			return !lists[i].Custom
		}
		if pos(lists[i]) != pos(lists[j]) {
			return pos(lists[i]) < pos(lists[j])
		}
		return listKey(lists[i]) < listKey(lists[j])
	})
	// The strongest rule per AniDB anime, over every list it is on.
	type want struct {
		rule  AniListRule
		list  string
		media int
		title string
	}
	wanted := map[int]want{}
	var order []int
	seenUnmapped := map[int]bool{}
	for _, l := range lists {
		key := listKey(l)
		rule := cfg.Rules[key]
		if rule.Action == "" {
			rule.Action = AniListIgnore
		}
		p.report.Lists = append(p.report.Lists, AniListListInfo{Key: key, Name: l.Name, Custom: l.Custom, Entries: len(l.Entries), Rule: rule})
		for _, e := range l.Entries {
			if e.MediaID <= 0 {
				continue
			}
			p.report.Entries++
			aids, by := mapper.aids(e.MediaID, e.Media.IDMal)
			title := mediaTitle(e)
			b, _ := json.Marshal(aids)
			p.entries = append(p.entries, db.InsertAniListEntryParams{MediaID: int64(e.MediaID), List: key, Status: e.Status, Progress: int64(e.Progress), Title: title,
				Format: e.Media.Format, MediaStatus: e.Media.Status, Episodes: int64(e.Media.Episodes), StartDate: e.Media.StartDate.String(), Aids: string(b), MappedBy: by, SyncedAt: now})
			if len(aids) == 0 {
				if rule.Action != AniListIgnore && !seenUnmapped[e.MediaID] {
					seenUnmapped[e.MediaID] = true
					p.report.Unmapped = append(p.report.Unmapped, AniListUnmapped{MediaID: e.MediaID, Title: title, Format: e.Media.Format, List: key})
				}
				continue
			}
			for _, aid := range aids {
				cur, ok := wanted[aid]
				if !ok {
					order = append(order, aid)
				}
				if !ok || aniListRank[rule.Action] > aniListRank[cur.rule.Action] {
					wanted[aid] = want{rule: rule, list: key, media: e.MediaID, title: title}
				}
			}
		}
	}
	for _, aid := range order {
		w := wanted[aid]
		if w.rule.Action == AniListIgnore {
			continue
		}
		skip := func(reason string, o *library.Ownership) {
			p.report.Skipped = append(p.report.Skipped, AniListSkip{AID: aid, MediaID: w.media, Title: w.title, List: w.list, Reason: reason, Owned: o})
		}
		if _, ok := monitored[aid]; ok {
			skip("already_monitored", nil)
			continue
		}
		// An anime a reference library holds is listed and never
		// monitored by a rule.
		if o := owned.Of(aid); o != nil {
			skip("owned_elsewhere", o)
			continue
		}
		c := AniListChange{AID: aid, MediaID: w.media, Title: w.title, List: w.list, Action: w.rule.Action, ProfileID: w.rule.ProfileID, Mode: w.rule.Mode}
		if w.rule.Action == AniListUnmonitored {
			c.Mode = monitor.ModeNone
			if c.ProfileID == 0 && len(profiles) > 0 {
				c.ProfileID = profiles[0]
			}
		}
		if c.ProfileID == 0 {
			skip("no_quality_profile", nil)
			continue
		}
		p.report.ToCreate = append(p.report.ToCreate, c)
	}
	// Monitors a rule made, whose entry is gone or back.
	made, err := q.ListAniListRuleMonitors(ctx)
	if err != nil {
		return nil, err
	}
	var live int
	for _, r := range made {
		if r.List == aniListAutoList {
			continue
		}
		live++
		aid := int(r.AnidbAid)
		w, on := wanted[aid]
		on = on && w.rule.Action != AniListIgnore
		c := AniListChange{AID: aid, MediaID: int(r.MediaID), List: r.List, MonitorID: r.MonitorID, Mode: r.Mode, ProfileID: r.ProfileID}
		switch {
		case on && r.StoppedAt.Valid && r.Enabled == 0:
			c.Action, c.Title = "resume", w.title
			p.report.Resume = append(p.report.Resume, c)
		case r.StoppedAt.Valid && r.Enabled != 0:
			p.clear = append(p.clear, r.MonitorID)
		case !on && !r.StoppedAt.Valid && r.Enabled != 0:
			grabbed, err := q.CountAcquisitionsOfAIDSince(ctx, db.CountAcquisitionsOfAIDSinceParams{AnidbAid: r.AnidbAid, CreatedAt: r.CreatedAt})
			if err != nil {
				return nil, err
			}
			if grabbed > 0 {
				c.Action, c.Reason = "keep", "grabbed_since"
				p.report.Kept = append(p.report.Kept, c)
			} else {
				c.Action, c.Reason = "stop", "left_the_lists"
				p.report.Stop = append(p.report.Stop, c)
			}
		}
	}
	if p.report.Entries == 0 && live > 0 && len(p.report.Stop) > 0 {
		p.report.Stop, p.report.StopsWithheld = []AniListChange{}, true
	}
	return p, nil
}

// createMonitor inserts a monitor the way POST /monitors does: the
// baseline of mode "future" is the datasets' last episode per kind.
func (a *App) createMonitor(ctx context.Context, q *db.Queries, data *datasets.Loaded, aid int, mode string, profileID int64) (int64, error) {
	return a.createMonitorBy(ctx, q, data, aid, mode, profileID, "anilist")
}

// createMonitorBy is createMonitor for another client, named in the event.
func (a *App) createMonitorBy(ctx context.Context, q *db.Queries, data *datasets.Loaded, aid int, mode string, profileID int64, by string) (int64, error) {
	baseline := []byte("{}")
	if data != nil {
		if rec, ok := data.Index.Anime(aid); ok && rec.Last != nil {
			baseline, _ = json.Marshal(rec.Last)
		}
	}
	now := a.Store.Now()
	id, err := q.InsertMonitor(ctx, db.InsertMonitorParams{AnidbAid: int64(aid), Mode: mode, ProfileID: profileID, Episodes: "[]", Baseline: string(baseline),
		Enabled: 1, CreatedAt: now, UpdatedAt: now})
	if err != nil {
		return 0, err
	}
	return id, a.Store.Emit(ctx, q, "monitor.changed", map[string]any{"monitor_id": id, "aid": aid, "change": "created", "mode": mode, "by": by})
}

func (a *App) applyAniListSync(ctx context.Context, p *aniListPlan) error {
	var data *datasets.Loaded
	if d, _, err := a.Data(ctx); err == nil {
		data = d
	}
	return a.Store.Tx(ctx, func(q *db.Queries) error {
		now := a.Store.Now()
		if err := q.DeleteAniListEntries(ctx); err != nil {
			return err
		}
		seen := map[[2]string]bool{}
		for _, e := range p.entries {
			k := [2]string{strconv.FormatInt(e.MediaID, 10), e.List}
			if seen[k] {
				continue
			}
			seen[k] = true
			if err := q.InsertAniListEntry(ctx, e); err != nil {
				return err
			}
		}
		for i := range p.report.ToCreate {
			c := &p.report.ToCreate[i]
			id, err := a.createMonitor(ctx, q, data, c.AID, c.Mode, c.ProfileID)
			if err != nil {
				return fmt.Errorf("create the monitor of anime %d: %w", c.AID, err)
			}
			c.MonitorID = id
			if err := q.InsertAniListRuleMonitor(ctx, db.InsertAniListRuleMonitorParams{MonitorID: id, AnidbAid: int64(c.AID), MediaID: int64(c.MediaID), List: c.List, CreatedAt: now}); err != nil {
				return err
			}
		}
		for _, c := range p.report.Stop {
			if err := q.SetMonitorEnabled(ctx, db.SetMonitorEnabledParams{Enabled: 0, UpdatedAt: now, ID: c.MonitorID}); err != nil {
				return err
			}
			if err := q.SetAniListRuleMonitorStopped(ctx, db.SetAniListRuleMonitorStoppedParams{StoppedAt: store.NullString(now), MonitorID: c.MonitorID}); err != nil {
				return err
			}
			if err := a.Store.Emit(ctx, q, "monitor.changed", map[string]any{"monitor_id": c.MonitorID, "aid": c.AID, "change": "stopped", "by": "anilist"}); err != nil {
				return err
			}
		}
		for _, c := range p.report.Resume {
			if err := q.SetMonitorEnabled(ctx, db.SetMonitorEnabledParams{Enabled: 1, UpdatedAt: now, ID: c.MonitorID}); err != nil {
				return err
			}
			if err := q.SetAniListRuleMonitorStopped(ctx, db.SetAniListRuleMonitorStoppedParams{MonitorID: c.MonitorID}); err != nil {
				return err
			}
			if err := a.Store.Emit(ctx, q, "monitor.changed", map[string]any{"monitor_id": c.MonitorID, "aid": c.AID, "change": "resumed", "by": "anilist"}); err != nil {
				return err
			}
		}
		for _, id := range p.clear {
			if err := q.SetAniListRuleMonitorStopped(ctx, db.SetAniListRuleMonitorStoppedParams{MonitorID: id}); err != nil {
				return err
			}
		}
		r := p.report
		return a.Store.Emit(ctx, q, "anilist.synced", map[string]any{"user": r.User, "entries": r.Entries, "unmapped": len(r.Unmapped), "created": len(r.ToCreate),
			"stopped": len(r.Stop), "resumed": len(r.Resume), "kept": len(r.Kept), "skipped": len(r.Skipped)})
	})
}

// SyncAniList reads the account's lists and applies the rules, or with
// dryRun only says what it would do. Removing an entry from AniList never
// deletes anything: at most it switches off a monitor that a rule created
// and that nothing was grabbed for since. The outcome is recorded as the
// last sync unless it was a dry run.
func (a *App) SyncAniList(ctx context.Context, dryRun bool) (AniListSyncReport, error) {
	cfg, err := a.AniListSettings(ctx)
	if err != nil {
		return AniListSyncReport{}, err
	}
	if !cfg.Connected() {
		return AniListSyncReport{}, ErrAniListNotConnected
	}
	if !cfg.InboundEnabled && !dryRun {
		return AniListSyncReport{}, ErrAniListInboundOff
	}
	rep, err := a.syncAniList(ctx, cfg, dryRun)
	if dryRun {
		return rep, err
	}
	// Read again: the sync may have taken a while, and settings may have
	// changed under it.
	cur, rerr := a.aniListSettingsForUpdate(ctx)
	if rerr != nil {
		return rep, errors.Join(err, rerr)
	}
	sum := &AniListSyncSummary{At: a.Store.Now(), OK: err == nil, Entries: rep.Entries, Unmapped: len(rep.Unmapped), Created: len(rep.ToCreate), Stopped: len(rep.Stop), Resumed: len(rep.Resume)}
	if err != nil {
		sum.Error = err.Error()
		cur.TokenRefused = cur.TokenRefused || errors.Is(err, anilist.ErrUnauthorized)
	}
	cur.LastSync = sum
	if serr := a.storeAniList(ctx, cur); serr != nil {
		return rep, errors.Join(err, serr)
	}
	return rep, err
}

// ErrAniListInboundOff reports that the list sync is switched off.
var ErrAniListInboundOff = errors.New("the AniList list sync is switched off")

func (a *App) syncAniList(ctx context.Context, cfg AniListAccount, dryRun bool) (AniListSyncReport, error) {
	lists, err := a.metaClients(ctx).anilist.Lists(ctx, cfg.Token, cfg.UserID)
	if err != nil {
		return AniListSyncReport{DryRun: dryRun}, err
	}
	p, err := a.planAniListSync(ctx, cfg, lists)
	if err != nil {
		return AniListSyncReport{DryRun: dryRun}, err
	}
	p.report.DryRun = dryRun
	p.report.Outbound = a.aniListOutbound(ctx, cfg, dryRun)
	if dryRun {
		return p.report, nil
	}
	return p.report, a.applyAniListSync(ctx, p)
}

// watchProgress is the progress Kura could report to AniList, by AniList
// ID. Kura keeps no watch data, so it is empty; the outbound half is wired
// through to here and sends nothing.
func (a *App) watchProgress(context.Context) map[int]int { return nil }

// aniListOutbound is the outbound half of a sync. It cannot be switched
// on, and with nothing to report it would send nothing if it were.
func (a *App) aniListOutbound(ctx context.Context, cfg AniListAccount, dryRun bool) AniListOutbound {
	out := AniListOutbound{Enabled: cfg.OutboundEnabled, Reason: AniListOutboundReason}
	if !cfg.OutboundEnabled || dryRun {
		return out
	}
	client := a.metaClients(ctx).anilist
	for media, progress := range a.watchProgress(ctx) {
		if err := client.SaveProgress(ctx, cfg.Token, media, progress); err != nil {
			a.Log.Warn("AniList progress not sent", "anilist_id", media, "error", err)
			continue
		}
		out.Sent++
	}
	return out
}

// AniListSuggestion is a sequel or prequel of a monitored anime that the
// library does not hold and nothing monitors.
type AniListSuggestion struct {
	MediaID int    `json:"anilist_id"`
	Title   string `json:"title"`
	Format  string `json:"format"`
	// Status is AniList's air status: FINISHED, RELEASING,
	// NOT_YET_RELEASED, CANCELLED, HIATUS; "" while Kura has not fetched
	// the record yet (Pending).
	Status    string `json:"air_status"`
	StartDate string `json:"start_date"`
	Episodes  int    `json:"episodes"`
	// Relation is SEQUEL or PREQUEL, as seen from the monitored anime;
	// Direct is false when it was reached through another anime.
	Relation  string `json:"relation"`
	Direct    bool   `json:"direct"`
	FromAID   int    `json:"from_aid"`
	FromTitle string `json:"from_title"`
	// AIDs are the AniDB IDs it maps to; a monitor can be added for each.
	// Empty when the mapping datasets do not know it.
	AIDs    []int              `json:"aids"`
	Pending bool               `json:"pending"`
	Owned   *library.Ownership `json:"owned_elsewhere"`
	// Monitorable is true when a monitor can be added: it maps to an
	// AniDB anime and no reference library holds it.
	Monitorable bool `json:"monitorable"`
	// FromProfileID and FromMode are the quality profile and the mode of
	// the monitor of the anime it was reached from: what a monitor added
	// with one click takes over.
	FromProfileID int64  `json:"from_profile_id"`
	FromMode      string `json:"from_mode"`
	fromMonitor   db.Monitor
}

var sequelRelations = map[string]bool{"SEQUEL": true, "PREQUEL": true}

// AniListSuggestions lists the sequels and prequels of monitored anime
// from what Kura has stored of AniList. It sends nothing: the sync job
// fetches the records it finds missing here.
func (a *App) AniListSuggestions(ctx context.Context) ([]AniListSuggestion, error) {
	mapper, ext, err := a.aniListMapper(ctx)
	if err != nil {
		return nil, err
	}
	monitors, err := a.Store.Q().ListMonitors(ctx)
	if err != nil {
		return nil, err
	}
	have := map[int]bool{}
	lib, err := a.libraryAIDs(ctx)
	if err != nil {
		return nil, err
	}
	for _, aid := range lib {
		have[aid] = true
	}
	for _, m := range monitors {
		have[int(m.AnidbAid)] = true
	}
	owned, err := a.OwnershipIndex(ctx)
	if err != nil {
		return nil, err
	}
	out := []AniListSuggestion{}
	seen := map[int]bool{}
	for _, m := range monitors {
		if m.Enabled == 0 {
			continue
		}
		aid := int(m.AnidbAid)
		start := ext.linksOf(mapper.data, aid)
		fromTitle := ""
		if p := ext.primary(start); p != nil {
			fromTitle = p.Title.English
			if fromTitle == "" {
				fromTitle = p.Title.Romaji
			}
		}
		type node struct {
			id       int
			relation string
			direct   bool
		}
		visited := map[int]bool{}
		var queue []node
		for _, id := range start {
			visited[id] = true
			queue = append(queue, node{id: id})
		}
		for n := 0; len(queue) > 0 && n < aniListMaxFranchise; n++ {
			cur := queue[0]
			queue = queue[1:]
			media := ext.media[cur.id]
			if cur.relation != "" && !seen[cur.id] {
				aids, _ := mapper.aids(cur.id, mediaMal(media))
				inKura := false
				for _, x := range aids {
					inKura = inKura || have[x]
				}
				if !inKura {
					seen[cur.id] = true
					s := AniListSuggestion{MediaID: cur.id, Relation: cur.relation, Direct: cur.direct, FromAID: aid, FromTitle: fromTitle, AIDs: aids, Pending: media == nil, fromMonitor: m,
						FromProfileID: m.ProfileID, FromMode: m.Mode}
					if media != nil {
						s.Title, s.Format, s.Status, s.StartDate, s.Episodes = media.Title.English, media.Format, media.Status, media.StartDate.String(), media.Episodes
						if s.Title == "" {
							s.Title = media.Title.Romaji
						}
					}
					for _, x := range aids {
						if o := owned.Of(x); o != nil {
							s.Owned = o
						}
					}
					s.Monitorable = len(aids) > 0 && s.Owned == nil
					out = append(out, s)
				}
			}
			if media == nil {
				continue
			}
			for _, e := range media.Relations.Edges {
				rel := strings.ToUpper(e.RelationType)
				if e.Node.Type != "ANIME" || e.Node.ID <= 0 || !sequelRelations[rel] || visited[e.Node.ID] {
					continue
				}
				visited[e.Node.ID] = true
				next := node{id: e.Node.ID, relation: rel, direct: cur.relation == ""}
				if cur.relation != "" {
					// Further along the chain: still a sequel, or still a
					// prequel, of the monitored anime.
					next.relation = cur.relation
				}
				queue = append(queue, next)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].FromAID != out[j].FromAID {
			return out[i].FromAID < out[j].FromAID
		}
		if out[i].StartDate != out[j].StartDate {
			return out[i].StartDate < out[j].StartDate
		}
		return out[i].MediaID < out[j].MediaID
	})
	return out, nil
}

func mediaMal(m *anilist.Media) int {
	if m == nil {
		return 0
	}
	return m.IDMal
}

// AniListRelatedResult is what the related-anime step of the job did.
type AniListRelatedResult struct {
	Monitors    int             `json:"monitors"`
	Fetched     int             `json:"records"`
	Suggestions int             `json:"suggestions"`
	Created     []AniListChange `json:"created"`
	Error       string          `json:"error,omitempty"`
}

// RefreshAniListRelated fetches the sequels and prequels of monitored
// anime that Kura has no record of (through the client's cache and rate
// limit), and with anilist.auto_monitor_sequels creates a monitor for each
// direct sequel that can be monitored. It needs no account.
func (a *App) RefreshAniListRelated(ctx context.Context) (AniListRelatedResult, error) {
	res := AniListRelatedResult{Created: []AniListChange{}}
	if al, _ := a.MetadataSources(ctx); !al {
		return res, nil
	}
	mapper, ext, err := a.aniListMapper(ctx)
	if err != nil {
		return res, err
	}
	monitors, err := a.Store.Q().ListMonitors(ctx)
	if err != nil {
		return res, err
	}
	var start []int
	for _, m := range monitors {
		if m.Enabled != 0 {
			res.Monitors++
			start = append(start, ext.linksOf(mapper.data, int(m.AnidbAid))...)
		}
	}
	if len(start) > 0 {
		found, _, err := a.metaClients(ctx).anilist.Walk(ctx, start, sequelRelations, 0, false)
		res.Fetched = len(found)
		if err != nil {
			// What the cache holds is still listed.
			res.Error = err.Error()
		}
	}
	list, err := a.AniListSuggestions(ctx)
	if err != nil {
		return res, err
	}
	res.Suggestions = len(list)
	if !a.SettingBool(ctx, SettingAniListAutoSequels) {
		return res, nil
	}
	err = a.Store.Tx(ctx, func(q *db.Queries) error {
		now := a.Store.Now()
		for _, s := range list {
			if s.Relation != "SEQUEL" || !s.Direct || !s.Monitorable || s.fromMonitor.Mode == monitor.ModeNone || s.fromMonitor.Mode == monitor.ModeSelected {
				continue
			}
			for _, aid := range s.AIDs {
				if _, err := q.GetMonitorByAID(ctx, int64(aid)); err == nil {
					continue
				}
				id, err := a.createMonitor(ctx, q, mapper.data, aid, s.fromMonitor.Mode, s.fromMonitor.ProfileID)
				if err != nil {
					return err
				}
				if err := q.InsertAniListRuleMonitor(ctx, db.InsertAniListRuleMonitorParams{MonitorID: id, AnidbAid: int64(aid), MediaID: int64(s.MediaID), List: aniListAutoList, CreatedAt: now}); err != nil {
					return err
				}
				res.Created = append(res.Created, AniListChange{AID: aid, MediaID: s.MediaID, Title: s.Title, List: aniListAutoList, Action: AniListMonitor, MonitorID: id,
					ProfileID: s.fromMonitor.ProfileID, Mode: s.fromMonitor.Mode})
			}
		}
		return nil
	})
	return res, err
}

// AniListJobResult is the stored result of an anilist_sync job.
type AniListJobResult struct {
	Lists   *AniListSyncReport   `json:"lists"`
	Related AniListRelatedResult `json:"related"`
	Skipped string               `json:"lists_skipped,omitempty"`
}

func (a *App) runAniListSync(ctx context.Context, _ worker.Job) (any, error) {
	var out AniListJobResult
	rep, err := a.SyncAniList(ctx, false)
	switch {
	case errors.Is(err, ErrAniListNotConnected), errors.Is(err, ErrAniListInboundOff):
		out.Skipped = err.Error()
	case err != nil:
		// The related step still runs: it needs no account.
		out.Skipped = err.Error()
		a.Log.Warn("AniList list sync failed", "error", err)
	default:
		out.Lists = &rep
	}
	rel, rerr := a.RefreshAniListRelated(ctx)
	out.Related = rel
	if rerr != nil {
		return out, rerr
	}
	if err != nil && !errors.Is(err, ErrAniListNotConnected) && !errors.Is(err, ErrAniListInboundOff) {
		return out, err
	}
	return out, nil
}

// EnqueueAniListSync queues a sync now.
func (a *App) EnqueueAniListSync(ctx context.Context) (int64, bool, error) {
	return a.enqueue(ctx, KindAniListSync, KindAniListSync, struct{}{}, store.EnqueueOptions{MaxAttempts: 1})
}

// aniListSchedules runs the job every anilist.sync_interval_hours while an
// account is connected with the list sync on, or while AniList may be
// asked and something is monitored (for the suggestions).
func (a *App) aniListSchedules(ctx context.Context) []worker.Schedule {
	hours := a.SettingInt(ctx, SettingAniListSyncHours)
	if hours <= 0 || !a.metaClients(ctx).anilist.Enabled() {
		return nil
	}
	cfg, err := a.AniListSettings(ctx)
	if err != nil {
		return nil
	}
	want := cfg.Connected() && cfg.InboundEnabled && !cfg.TokenRefused
	if !want {
		if al, _ := a.MetadataSources(ctx); al {
			if rows, err := a.Store.Q().ListMonitors(ctx); err == nil {
				want = len(rows) > 0
			}
		}
	}
	if !want {
		return nil
	}
	return []worker.Schedule{{Kind: KindAniListSync, DedupeKey: KindAniListSync, Payload: struct{}{}, Every: time.Duration(hours) * time.Hour, MaxAttempts: 1}}
}

// AniListEntry is one stored list entry.
type AniListEntry struct {
	MediaID     int    `json:"anilist_id"`
	List        string `json:"list"`
	Status      string `json:"status"`
	Progress    int    `json:"progress"`
	Title       string `json:"title"`
	Format      string `json:"format"`
	MediaStatus string `json:"air_status"`
	Episodes    int    `json:"episodes"`
	StartDate   string `json:"start_date"`
	AIDs        []int  `json:"aids"`
	MappedBy    string `json:"mapped_by"`
	SyncedAt    string `json:"synced_at"`
}

// AniListEntries lists the entries as last read. mapped filters by whether
// an entry has an AniDB ID (nil for all); list filters by list key.
func (a *App) AniListEntries(ctx context.Context, mapped *bool, list string) ([]AniListEntry, error) {
	rows, err := a.Store.R().ListAniListEntries(ctx)
	if err != nil {
		return nil, err
	}
	out := []AniListEntry{}
	for _, r := range rows {
		e := AniListEntry{MediaID: int(r.MediaID), List: r.List, Status: r.Status, Progress: int(r.Progress), Title: r.Title, Format: r.Format, MediaStatus: r.MediaStatus,
			Episodes: int(r.Episodes), StartDate: r.StartDate, AIDs: []int{}, MappedBy: r.MappedBy, SyncedAt: r.SyncedAt}
		_ = json.Unmarshal([]byte(r.Aids), &e.AIDs)
		if (mapped != nil && *mapped != (len(e.AIDs) > 0)) || (list != "" && list != r.List) {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

// AniListStatus is the configuration as the API shows it.
type AniListStatus struct {
	// Available is false in a build that was given no AniList address.
	Available         bool                   `json:"available"`
	ClientID          string                 `json:"client_id"`
	ClientSecretSet   bool                   `json:"client_secret_set"`
	Connected         bool                   `json:"connected"`
	User              string                 `json:"user"`
	UserID            int                    `json:"user_id"`
	ConnectedAt       string                 `json:"connected_at"`
	TokenExpiresAt    string                 `json:"token_expires_at"`
	TokenRefused      bool                   `json:"token_refused"`
	InboundEnabled    bool                   `json:"inbound_enabled"`
	Outbound          AniListOutbound        `json:"outbound"`
	Rules             map[string]AniListRule `json:"rules"`
	Lists             []AniListListInfo      `json:"lists"`
	Statuses          []string               `json:"statuses"`
	LastSync          *AniListSyncSummary    `json:"last_sync"`
	SyncIntervalHours int64                  `json:"sync_interval_hours"`
	AutoSequels       bool                   `json:"auto_monitor_sequels"`
	RuleMonitors      int                    `json:"rule_monitors"`
}

// AniListStatus reports the configuration without its secrets, and the
// lists as last read.
func (a *App) AniListStatus(ctx context.Context) (AniListStatus, error) {
	cfg, err := a.AniListSettings(ctx)
	if err != nil {
		return AniListStatus{}, err
	}
	svc := a.opts.Metadata
	out := AniListStatus{Available: svc.AniListEndpoint != "" && svc.AniListAuthorizeURL != "" && svc.AniListTokenURL != "", ClientID: cfg.ClientID,
		ClientSecretSet: cfg.ClientSecret != "", Connected: cfg.Connected(), User: cfg.UserName, UserID: cfg.UserID, ConnectedAt: cfg.ConnectedAt,
		TokenExpiresAt: cfg.TokenExpiresAt, TokenRefused: cfg.TokenRefused, InboundEnabled: cfg.InboundEnabled,
		Outbound: AniListOutbound{Reason: AniListOutboundReason}, Rules: cfg.Rules, Lists: []AniListListInfo{}, Statuses: anilist.Statuses, LastSync: cfg.LastSync,
		SyncIntervalHours: a.SettingInt(ctx, SettingAniListSyncHours), AutoSequels: a.SettingBool(ctx, SettingAniListAutoSequels)}
	entries, err := a.Store.R().ListAniListEntries(ctx)
	if err != nil {
		return out, err
	}
	counts := map[string]int{}
	for _, e := range entries {
		counts[e.List]++
	}
	keys := map[string]bool{}
	for _, s := range anilist.Statuses {
		keys[s] = true
	}
	for k := range counts {
		keys[k] = true
	}
	for k := range cfg.Rules {
		keys[k] = true
	}
	for k := range keys {
		rule := cfg.Rules[k]
		if rule.Action == "" {
			rule.Action = AniListIgnore
		}
		name, custom := strings.CutPrefix(k, "custom:")
		out.Lists = append(out.Lists, AniListListInfo{Key: k, Name: name, Custom: custom, Entries: counts[k], Rule: rule})
	}
	rank := map[string]int{}
	for i, s := range anilist.Statuses {
		rank[s] = i
	}
	sort.Slice(out.Lists, func(i, j int) bool {
		x, y := out.Lists[i], out.Lists[j]
		if x.Custom != y.Custom {
			return !x.Custom
		}
		if !x.Custom {
			return rank[x.Key] < rank[y.Key]
		}
		return x.Key < y.Key
	})
	made, err := a.Store.R().ListAniListRuleMonitors(ctx)
	out.RuleMonitors = len(made)
	return out, err
}
