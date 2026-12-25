package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/crowquillx/kura/internal/fsmeta"
	"github.com/crowquillx/kura/internal/identify"
	"github.com/crowquillx/kura/internal/importer"
	"github.com/crowquillx/kura/internal/library"
	"github.com/crowquillx/kura/internal/mediaserver"
	"github.com/crowquillx/kura/internal/netguard"
)

// Settings keys owned by the server. The importer and the library planner
// own theirs.
const (
	SettingScanInterval     = "scan.interval_minutes"
	SettingDatasetsInterval = "datasets.update_interval_hours"
	SettingPublishAuto      = "publish.auto"
	SettingMetricsPublic    = "metrics.public"
	SettingAllowPrivate     = "network.allow_private"
	SettingRetentionJobs    = "retention.jobs_days"
	SettingRetentionEvents  = "retention.events_days"
)

// SettingDef describes one typed setting.
type SettingDef struct {
	Key         string  `json:"key"`
	Type        string  `json:"type"` // "bool", "int", "number", "url", "enum", "path_map", "lang_list", "word_list", "source_list"
	Default     any     `json:"default"`
	Description string  `json:"description"`
	Min, Max    float64 `json:"-"`
	// Options are the values of an "enum" setting.
	Options []string `json:"options,omitempty"`
}

// SettingDefs lists every setting the API exposes. Secrets are not settings
// of this kind: the media-server key is handled by MediaServer and
// SetMediaServer and is never part of this list.
var SettingDefs = []SettingDef{
	{Key: importer.SettingAutoThreshold, Type: "number", Default: 0.70, Min: 0.01, Max: 1,
		Description: "Lowest confidence applied without review."},
	{Key: importer.SettingMinBytesPerEpisode, Type: "int", Default: identify.DefaultMinBytesPerEpisode, Min: 0, Max: 1 << 40,
		Description: "Size floor in bytes per claimed regular episode. A file that claims more than three regular episodes and is smaller than this per episode goes to review (implausible_range). 0 turns the check off."},
	{Key: importer.SettingFolderMinFiles, Type: "int", Default: identify.DefaultFolderMinFiles, Min: 0, Max: 100000,
		Description: "Release-folder consensus: how many files of one release folder must be identified under one reading of their own numbers before a file of that folder whose single library link disagrees with its own name is identified by the name (confidence 0.85, reason folder_consensus, the link recorded as a wrong link). 0 turns the rule off."},
	{Key: importer.SettingFolderMinAgreement, Type: "number", Default: identify.DefaultFolderMinAgreement, Min: 0.5, Max: 1,
		Description: "Release-folder consensus: the share of the folder's files with library links whose links must agree with that reading."},
	{Key: importer.SettingEventCap, Type: "int", Default: importer.DefaultEventCap, Min: 0, Max: 10000000,
		Description: "The most events of one per-file kind (a file found, an identification Kura made) that one scan or re-identification writes to the event log. What goes beyond is counted in one scan.events_capped event. 0 writes every event. Decisions of a person and files sent to review are always logged."},
	{Key: importer.SettingPathMap, Type: "path_map", Default: []fsmeta.Mapping{},
		Description: "Translation of link targets from the namespace they were written in to Kura's."},
	{Key: library.SettingMissingGraceHours, Type: "number", Default: 72.0, Min: 0.01, Max: 87600,
		Description: "Hours a missing asset keeps its published link."},
	{Key: SettingScanInterval, Type: "int", Default: 15, Min: 0, Max: 10080,
		Description: "Minutes between scheduled scans of each library root. 0 disables scheduled scans."},
	{Key: SettingDatasetsInterval, Type: "int", Default: 24, Min: 0, Max: 8760,
		Description: "Hours between scheduled dataset updates. 0 disables them."},
	{Key: SettingPublishAuto, Type: "bool", Default: false,
		Description: "Publish automatically after a scan or re-identification that changed something."},
	{Key: SettingMetricsPublic, Type: "bool", Default: false,
		Description: "Serve /api/v1/metrics without authentication."},
	{Key: SettingAllowPrivate, Type: "bool", Default: true,
		Description: "Allow outbound requests to private and loopback addresses. Link-local addresses are always refused."},
	{Key: SettingRetentionJobs, Type: "int", Default: 30, Min: 0, Max: 36500,
		Description: "Days a finished job is kept. 0 keeps every job."},
	{Key: SettingRetentionEvents, Type: "int", Default: 90, Min: 0, Max: 36500,
		Description: "Days an event is kept. 0 keeps every event. Events younger than one hour, and events a connected stream has not been sent yet, are never deleted."},
}

func settingDef(key string) (SettingDef, bool) {
	for _, d := range SettingDefs {
		if d.Key == key {
			return d, true
		}
	}
	return SettingDef{}, false
}

// ErrUnknownSetting reports a key that is not in SettingDefs.
var ErrUnknownSetting = errors.New("unknown setting")

// normalise validates raw JSON against a definition and returns the typed
// value.
func (d SettingDef) normalise(raw json.RawMessage) (any, error) {
	switch d.Type {
	case "bool":
		var v bool
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, errors.New("must be true or false")
		}
		return v, nil
	case "int", "number":
		var v float64
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, errors.New("must be a number")
		}
		if d.Type == "int" && v != float64(int64(v)) {
			return nil, errors.New("must be a whole number")
		}
		if v < d.Min || v > d.Max {
			return nil, fmt.Errorf("must be between %v and %v", d.Min, d.Max)
		}
		if d.Type == "int" {
			return int64(v), nil
		}
		return v, nil
	case "enum":
		var v string
		if err := json.Unmarshal(raw, &v); err == nil {
			for _, o := range d.Options {
				if o == v {
					return v, nil
				}
			}
		}
		return nil, fmt.Errorf("must be one of %s, in quotes", strings.Join(d.Options, ", "))
	case "url":
		var v string
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, errors.New("must be a URL in quotes")
		}
		if err := netguard.CheckURL(v); err != nil {
			return nil, err
		}
		return strings.TrimRight(v, "/"), nil
	case "lang_list":
		// A list of language codes, or the same as one comma-separated
		// string.
		var v []string
		if err := json.Unmarshal(raw, &v); err != nil {
			var one string
			if err := json.Unmarshal(raw, &one); err != nil {
				return nil, errors.New("must be a list of language codes, such as [\"en\", \"x-jat\", \"ja\"]")
			}
			v = strings.Split(one, ",")
		}
		out := []string{}
		seen := map[string]bool{}
		for _, l := range v {
			l = strings.ToLower(strings.TrimSpace(l))
			if l == "" || seen[l] {
				continue
			}
			if len(l) > 16 || strings.Trim(l, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
				return nil, fmt.Errorf("%q is not a language code", l)
			}
			seen[l] = true
			out = append(out, l)
		}
		if len(out) == 0 || len(out) > 16 {
			return nil, errors.New("must name between 1 and 16 languages")
		}
		return out, nil
	case "word_list":
		// A list of upper-case identifiers, or the same as one
		// comma-separated string. An empty list is allowed.
		var v []string
		if err := json.Unmarshal(raw, &v); err != nil {
			var one string
			if err := json.Unmarshal(raw, &one); err != nil {
				return nil, errors.New("must be a list of names, such as [\"PREQUEL\", \"SEQUEL\"]")
			}
			v = strings.Split(one, ",")
		}
		out := []string{}
		seen := map[string]bool{}
		for _, w := range v {
			w = strings.ToUpper(strings.TrimSpace(w))
			if w == "" || seen[w] {
				continue
			}
			if len(w) > 32 || strings.Trim(w, "ABCDEFGHIJKLMNOPQRSTUVWXYZ_") != "" {
				return nil, fmt.Errorf("%q is not a relation type", w)
			}
			seen[w] = true
			out = append(out, w)
		}
		if len(out) > 32 {
			return nil, errors.New("must name at most 32 relation types")
		}
		return out, nil
	case "source_list":
		// An ordered list of metadata sources, or the same as one
		// comma-separated string. A source left out is read last.
		var v []string
		if err := json.Unmarshal(raw, &v); err != nil {
			var one string
			if err := json.Unmarshal(raw, &one); err != nil {
				return nil, errors.New("must be a list of sources, such as [\"anizip\", \"anilist\", \"anidb\"]")
			}
			v = strings.Split(one, ",")
		}
		var named []string
		seen := map[string]bool{}
		for _, w := range v {
			w = strings.ToLower(strings.TrimSpace(w))
			if w == "ani.zip" {
				w = MetaSourceAniZip
			}
			switch {
			case w == "":
				continue
			case w != MetaSourceAniZip && w != MetaSourceAniList && w != MetaSourceAniDB:
				return nil, fmt.Errorf("%q is not a metadata source; the sources are %s, %s and %s", w, MetaSourceAniZip, MetaSourceAniList, MetaSourceAniDB)
			case seen[w]:
				return nil, fmt.Errorf("%q is named twice", w)
			}
			seen[w] = true
			named = append(named, w)
		}
		if len(named) == 0 {
			return nil, errors.New("must name at least one source")
		}
		return completeSourceOrder(named), nil
	case "path_map":
		var v []fsmeta.Mapping
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, errors.New("must be a list of {\"From\": ..., \"To\": ...}")
		}
		if _, err := fsmeta.NewPathMap(v...); err != nil {
			return nil, err
		}
		if v == nil {
			v = []fsmeta.Mapping{}
		}
		return v, nil
	}
	return nil, fmt.Errorf("setting type %q is not handled", d.Type)
}

// Settings returns every setting with its stored or default value.
func (a *App) Settings(ctx context.Context) (map[string]any, error) {
	out := make(map[string]any, len(SettingDefs))
	for _, d := range SettingDefs {
		var raw json.RawMessage
		found, err := a.Store.Setting(ctx, d.Key, &raw)
		if err != nil {
			return nil, err
		}
		out[d.Key] = d.Default
		if found {
			if v, err := d.normalise(raw); err == nil {
				out[d.Key] = v
			}
		}
	}
	return out, nil
}

// SetSettings validates and stores a set of settings. Nothing is stored
// unless every value is valid; the returned map names each invalid key.
func (a *App) SetSettings(ctx context.Context, values map[string]json.RawMessage) (invalid map[string]string, err error) {
	typed := map[string]any{}
	invalid = map[string]string{}
	for k, raw := range values {
		d, ok := settingDef(k)
		if !ok {
			invalid[k] = ErrUnknownSetting.Error()
			continue
		}
		v, err := d.normalise(raw)
		if err != nil {
			invalid[k] = err.Error()
			continue
		}
		typed[k] = v
	}
	if len(invalid) > 0 {
		return invalid, nil
	}
	keys := make([]string, 0, len(typed))
	for k := range typed {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := a.Store.SetSetting(ctx, k, typed[k]); err != nil {
			return nil, err
		}
	}
	if len(keys) > 0 {
		// Names only: a value is never written to the event log.
		if err := a.Store.Emit(ctx, a.Store.Q(), "settings.changed", map[string]any{"keys": keys}); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (a *App) settingValue(ctx context.Context, key string) any {
	d, _ := settingDef(key)
	var raw json.RawMessage
	if found, err := a.Store.Setting(ctx, key, &raw); err == nil && found {
		if v, err := d.normalise(raw); err == nil {
			return v
		}
	}
	return d.Default
}

// SettingBool reads a boolean setting or its default.
func (a *App) SettingBool(ctx context.Context, key string) bool {
	v, _ := a.settingValue(ctx, key).(bool)
	return v
}

// SettingInt reads an integer setting or its default.
func (a *App) SettingInt(ctx context.Context, key string) int64 {
	switch v := a.settingValue(ctx, key).(type) {
	case int64:
		return v
	case int:
		return int64(v)
	}
	return 0
}

// MediaServer returns the stored media-server configuration, secret
// included. Callers must not log or return APIKey.
func (a *App) MediaServer(ctx context.Context) (mediaserver.Config, error) {
	return a.mediaServer(ctx, a.Store.Setting)
}

// readSetting is Store.Setting, or Store.SettingForUpdate for a caller that
// changes the value it reads and stores it again.
type readSetting func(ctx context.Context, key string, dst any) (found bool, err error)

func (a *App) mediaServer(ctx context.Context, read readSetting) (mediaserver.Config, error) {
	cfg := mediaserver.Config{Kind: "silo"}
	_, err := read(ctx, mediaserver.SettingKey, &cfg)
	cfg.APIKey = a.OpenSecret(UseMediaServerKey, cfg.APIKey)
	if cfg.PathMap == nil {
		cfg.PathMap = []mediaserver.PathMapping{}
	}
	return cfg, err
}

// SetMediaServer validates and stores the media-server configuration. An
// empty APIKey keeps the stored one, so a client can change other fields
// without knowing the secret.
func (a *App) SetMediaServer(ctx context.Context, cfg mediaserver.Config) error {
	if cfg.APIKey == "" {
		cur, err := a.mediaServer(ctx, a.Store.SettingForUpdate)
		if err != nil {
			return err
		}
		cfg.APIKey = cur.APIKey
	}
	if cfg.Kind == "" {
		cfg.Kind = "silo"
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	// Stored sealed; the caller's copy stays as it was.
	var err error
	if cfg.APIKey, err = a.SealSecret(UseMediaServerKey, cfg.APIKey); err != nil {
		return err
	}
	if err := a.Store.SetSetting(ctx, mediaserver.SettingKey, cfg); err != nil {
		return err
	}
	return a.Store.Emit(ctx, a.Store.Q(), "settings.changed", map[string]any{"keys": []string{mediaserver.SettingKey}})
}
