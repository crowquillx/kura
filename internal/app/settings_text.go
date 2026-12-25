package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/crowquillx/kura/internal/mediaserver"
	"github.com/crowquillx/kura/internal/seadex"
)

// SettingEntry is one setting as the command line shows it. It covers the
// typed settings of SettingDefs and the fields of the three configuration
// objects the API has separate routes for (media server, AniDB, SeaDex),
// under the keys "media_server.<field>", "anidb.<field>" and
// "seadex.<field>".
type SettingEntry struct {
	Key         string `json:"key"`
	Type        string `json:"type"`
	Value       any    `json:"value"`
	Default     any    `json:"default,omitempty"`
	Description string `json:"description,omitempty"`
	// Secret marks a write-only value: Value is never the secret, IsSet
	// says whether one is stored.
	Secret   bool     `json:"secret,omitempty"`
	IsSet    bool     `json:"is_set,omitempty"`
	Options  []string `json:"options,omitempty"`
	Modified bool     `json:"modified"`
}

// settingGroups are the configuration objects with typed setters of their
// own. secret lists the write-only fields of each.
var settingGroups = map[string]struct {
	secret map[string]bool
	what   string
}{
	mediaserver.SettingKey: {secret: map[string]bool{"api_key": true}, what: "media server"},
	SettingKeyAniDB:        {secret: map[string]bool{"password": true}, what: "AniDB"},
	seadex.SettingKey:      {what: "SeaDex"},
	SettingKeyTMDB:         {secret: map[string]bool{"api_key": true}, what: "TMDB"},
}

// ErrInvalidSetting reports a value a setting does not accept.
type ErrInvalidSetting struct {
	Key    string
	Reason string
}

func (e *ErrInvalidSetting) Error() string { return fmt.Sprintf("%s: %s", e.Key, e.Reason) }

// groupFields returns the fields of a configuration object as JSON, with
// its secrets taken out and reported separately.
func (a *App) groupFields(ctx context.Context, group string, read readSetting) (fields map[string]json.RawMessage, secrets map[string]bool, err error) {
	var v any
	switch group {
	case mediaserver.SettingKey:
		v, err = a.mediaServer(ctx, read)
	case SettingKeyAniDB:
		v, err = a.anidbSettings(ctx, read)
	case seadex.SettingKey:
		v, err = a.seaDexConfig(ctx, read)
	case SettingKeyTMDB:
		v, err = a.tmdbSettings(ctx, read)
	default:
		return nil, nil, ErrUnknownSetting
	}
	if err != nil {
		return nil, nil, err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, nil, err
	}
	if err := json.Unmarshal(b, &fields); err != nil {
		return nil, nil, err
	}
	secrets = map[string]bool{}
	for name := range settingGroups[group].secret {
		raw, ok := fields[name]
		secrets[name] = ok && string(raw) != `""` && string(raw) != "null"
		delete(fields, name)
	}
	return fields, secrets, nil
}

// SettingEntries lists every setting with its current value. No secret is
// in the result.
func (a *App) SettingEntries(ctx context.Context) ([]SettingEntry, error) {
	values, err := a.Settings(ctx)
	if err != nil {
		return nil, err
	}
	var out []SettingEntry
	for _, d := range SettingDefs {
		var raw json.RawMessage
		found, err := a.Store.Setting(ctx, d.Key, &raw)
		if err != nil {
			return nil, err
		}
		out = append(out, SettingEntry{Key: d.Key, Type: d.Type, Value: values[d.Key], Default: d.Default, Description: d.Description, Options: d.Options, Modified: found})
	}
	groups := make([]string, 0, len(settingGroups))
	for g := range settingGroups {
		groups = append(groups, g)
	}
	sort.Strings(groups)
	for _, g := range groups {
		fields, secrets, err := a.groupFields(ctx, g, a.Store.Setting)
		if err != nil {
			return nil, err
		}
		var raw json.RawMessage
		stored, err := a.Store.Setting(ctx, g, &raw)
		if err != nil {
			return nil, err
		}
		for name, v := range fields {
			var val any
			_ = json.Unmarshal(v, &val)
			out = append(out, SettingEntry{Key: g + "." + name, Type: "field", Value: val, Modified: stored,
				Description: "Field of the " + settingGroups[g].what + " configuration."})
		}
		for name, set := range secrets {
			out = append(out, SettingEntry{Key: g + "." + name, Type: "secret", Secret: true, IsSet: set, Modified: set,
				Description: "Write-only secret of the " + settingGroups[g].what + " configuration."})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// SettingEntryOf returns one setting.
func (a *App) SettingEntryOf(ctx context.Context, key string) (SettingEntry, error) {
	all, err := a.SettingEntries(ctx)
	if err != nil {
		return SettingEntry{}, err
	}
	for _, e := range all {
		if e.Key == key {
			return e, nil
		}
	}
	return SettingEntry{}, fmt.Errorf("%w: %s", ErrUnknownSetting, key)
}

// textValue turns what a person typed into JSON: valid JSON is taken as it
// is, anything else is a string. asString forces a string, for fields that
// hold one (a password made of digits is not a number).
func textValue(text string, asString bool) json.RawMessage {
	trimmed := strings.TrimSpace(text)
	if !asString && trimmed != "" && json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	if asString && len(trimmed) >= 2 && trimmed[0] == '"' && json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	b, _ := json.Marshal(text)
	return b
}

// SetSettingText validates and stores one setting from text, through the
// same typed validation the API uses: SetSettings for a typed setting, and
// the configuration object's own setter for a field of one.
func (a *App) SetSettingText(ctx context.Context, key, text string) error {
	if d, ok := settingDef(key); ok {
		asString := d.Type == "enum" || d.Type == "url"
		raw := textValue(text, asString)
		if (d.Type == "lang_list" || d.Type == "word_list" || d.Type == "source_list") && !json.Valid([]byte(strings.TrimSpace(text))) {
			raw = textValue(text, true) // "en,ja" is the comma-separated form
		}
		invalid, err := a.SetSettings(ctx, map[string]json.RawMessage{key: raw})
		if err != nil {
			return err
		}
		if msg := invalid[key]; msg != "" {
			return &ErrInvalidSetting{Key: key, Reason: msg}
		}
		return nil
	}
	group, field, ok := strings.Cut(key, ".")
	if _, known := settingGroups[group]; !ok || !known || field == "" {
		return fmt.Errorf("%w: %s", ErrUnknownSetting, key)
	}
	return a.setGroupField(ctx, group, field, text, false)
}

// UnsetSetting returns a typed setting to its default, or clears a stored
// secret. A plain field of a configuration object has no "unset": set it.
func (a *App) UnsetSetting(ctx context.Context, key string) error {
	if _, ok := settingDef(key); ok {
		if err := a.Store.Q().DeleteSetting(ctx, key); err != nil {
			return err
		}
		return a.Store.Emit(ctx, a.Store.Q(), "settings.changed", map[string]any{"keys": []string{key}})
	}
	group, field, _ := strings.Cut(key, ".")
	g, known := settingGroups[group]
	if !known || !g.secret[field] {
		return &ErrInvalidSetting{Key: key, Reason: "only a typed setting or a secret can be unset"}
	}
	return a.setGroupField(ctx, group, field, "", true)
}

func (a *App) setGroupField(ctx context.Context, group, field, text string, clear bool) error {
	g := settingGroups[group]
	fields, _, err := a.groupFields(ctx, group, a.Store.SettingForUpdate)
	if err != nil {
		return err
	}
	cur, exists := fields[field]
	switch {
	case g.secret[field]:
		if !clear && text == "" {
			return &ErrInvalidSetting{Key: group + "." + field, Reason: "an empty secret would keep the stored one; use unset to clear it"}
		}
		fields[field] = textValue(text, true)
	case !exists:
		return fmt.Errorf("%w: %s.%s", ErrUnknownSetting, group, field)
	default:
		fields[field] = textValue(text, len(cur) > 0 && cur[0] == '"')
	}
	b, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	strict := func(dst any) error {
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(dst); err != nil {
			return &ErrInvalidSetting{Key: group + "." + field, Reason: "the value does not fit the field: " + err.Error()}
		}
		return nil
	}
	switch group {
	case mediaserver.SettingKey:
		var cfg mediaserver.Config
		if err := strict(&cfg); err != nil {
			return err
		}
		if clear {
			return a.ClearMediaServerKey(ctx)
		}
		if err := a.SetMediaServer(ctx, cfg); err != nil {
			return &ErrInvalidSetting{Key: group + "." + field, Reason: err.Error()}
		}
		return nil
	case SettingKeyAniDB:
		var cfg AniDBSettings
		if err := strict(&cfg); err != nil {
			return err
		}
		err := a.SetAniDBSettings(ctx, cfg, clear)
		var bad *ErrInvalidAniDBSettings
		if errors.As(err, &bad) {
			var parts []string
			for k, v := range bad.Fields {
				parts = append(parts, k+": "+v)
			}
			sort.Strings(parts)
			return &ErrInvalidSetting{Key: group + "." + field, Reason: strings.Join(parts, "; ")}
		}
		return err
	case SettingKeyTMDB:
		var cfg TMDBSettings
		if err := strict(&cfg); err != nil {
			return err
		}
		if clear {
			cfg.APIKey = ""
		}
		if err := a.SetTMDBSettings(ctx, cfg, clear); err != nil {
			return &ErrInvalidSetting{Key: group + "." + field, Reason: err.Error()}
		}
		return nil
	default:
		var cfg seadex.Config
		if err := strict(&cfg); err != nil {
			return err
		}
		if err := a.SetSeaDexConfig(ctx, cfg); err != nil {
			return &ErrInvalidSetting{Key: group + "." + field, Reason: err.Error()}
		}
		return nil
	}
}

// ClearMediaServerKey removes the stored media-server API key. The media
// server is disabled with it: an enabled one without a key cannot be
// reached and would not validate.
func (a *App) ClearMediaServerKey(ctx context.Context) error {
	cfg, err := a.mediaServer(ctx, a.Store.SettingForUpdate)
	if err != nil {
		return err
	}
	if cfg.APIKey == "" {
		return nil
	}
	cfg.APIKey, cfg.Enabled = "", false
	if err := a.Store.SetSetting(ctx, mediaserver.SettingKey, cfg); err != nil {
		return err
	}
	return a.Store.Emit(ctx, a.Store.Q(), "settings.changed", map[string]any{"keys": []string{mediaserver.SettingKey}, "cleared": []string{"api_key"}})
}
