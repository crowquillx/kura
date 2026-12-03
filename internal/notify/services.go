package notify

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// The push services. Each renders a message as plain text (Plain) and
// sends it in the service's own request format. What a message says is
// the same for every service: the named fields of its data, nothing more.
//
// The request formats are written from each service's public
// documentation as recalled on 2026-12-03 and tested against fakes only;
// see README.md, "Not validated".
const (
	FormatNtfy     = "ntfy"
	FormatGotify   = "gotify"
	FormatPushover = "pushover"
	FormatTelegram = "telegram"
	FormatApprise  = "apprise"
)

// Requirement says whether a field of a format must, may or must not be
// given.
type Requirement string

const (
	Required Requirement = "required"
	Optional Requirement = "optional"
	// Generated is a secret Kura makes when none is given (generic).
	Generated Requirement = "generated"
	// Defaulted is a URL Kura fills in with the service's public address.
	Defaulted Requirement = "defaulted"
	Unused    Requirement = "unused"
)

// PriorityRange is the range of a format's priority option.
type PriorityRange struct {
	Min     int `json:"min"`
	Max     int `json:"max"`
	Default int `json:"default"`
}

// FormatSpec describes one format for the settings screen and for
// validation. Labels are what the interface shows next to a field.
type FormatSpec struct {
	Format         string         `json:"format"`
	Title          string         `json:"title"`
	URL            Requirement    `json:"url"`
	URLLabel       string         `json:"url_label"`
	DefaultURL     string         `json:"default_url,omitempty"`
	Secret         Requirement    `json:"secret"`
	SecretLabel    string         `json:"secret_label,omitempty"`
	Recipient      Requirement    `json:"recipient"`
	RecipientLabel string         `json:"recipient_label,omitempty"`
	Priority       *PriorityRange `json:"priority,omitempty"`
	Description    string         `json:"description"`
}

var specs = []FormatSpec{
	{Format: FormatGeneric, Title: "Generic webhook", URL: Required, URLLabel: "Receiver URL", Secret: Generated, SecretLabel: "Signing secret", Recipient: Unused,
		Description: "A signed JSON message (v1 envelope) to any HTTP receiver."},
	{Format: FormatDiscord, Title: "Discord", URL: Required, URLLabel: "Discord webhook URL", Secret: Unused, Recipient: Unused,
		Description: "One embed per message. The URL is the credential."},
	{Format: FormatNtfy, Title: "ntfy", URL: Required, URLLabel: "Topic URL (https://ntfy.example/topic)", Secret: Optional, SecretLabel: "Access token",
		Recipient: Unused, Priority: &PriorityRange{Min: 1, Max: 5, Default: 3},
		Description: "Published as JSON to the server the topic URL names. The topic name is a credential on a public server."},
	{Format: FormatGotify, Title: "Gotify", URL: Required, URLLabel: "Server URL", Secret: Required, SecretLabel: "Application token", Recipient: Unused,
		Priority: &PriorityRange{Min: 0, Max: 10, Default: 5}, Description: "POST /message with the application token in X-Gotify-Key."},
	{Format: FormatPushover, Title: "Pushover", URL: Defaulted, URLLabel: "API URL", DefaultURL: "https://api.pushover.net", Secret: Required,
		SecretLabel: "Application token", Recipient: Required, RecipientLabel: "User or group key", Priority: &PriorityRange{Min: -2, Max: 1, Default: 0},
		Description: "POST /1/messages.json. Emergency priority (2) is not offered: it needs acknowledgement settings Kura does not keep."},
	{Format: FormatTelegram, Title: "Telegram", URL: Defaulted, URLLabel: "Bot API URL", DefaultURL: "https://api.telegram.org", Secret: Required,
		SecretLabel: "Bot token", Recipient: Required, RecipientLabel: "Chat ID", Description: "sendMessage as plain text, link previews off."},
	{Format: FormatApprise, Title: "Apprise API", URL: Required, URLLabel: "Notify URL (http://apprise:8000/notify/<key>)", Secret: Optional,
		SecretLabel: "Apprise URLs (stateless)", Recipient: Unused,
		Description: "POST to an Apprise API server: to /notify/<key> for a stored configuration, or to /notify with the Apprise URLs as the secret."},
}

// Specs lists every format.
func Specs() []FormatSpec { return append([]FormatSpec(nil), specs...) }

// Formats lists the names of every format.
func Formats() []string {
	out := make([]string, 0, len(specs))
	for _, s := range specs {
		out = append(out, s.Format)
	}
	return out
}

// SpecOf returns the description of a format.
func SpecOf(format string) (FormatSpec, bool) {
	for _, s := range specs {
		if s.Format == format {
			return s, true
		}
	}
	return FormatSpec{}, false
}

var (
	ntfyTopic     = regexp.MustCompile(`^[-_A-Za-z0-9]{1,64}$`)
	pushoverKey   = regexp.MustCompile(`^[A-Za-z0-9]{20,40}$`)
	telegramToken = regexp.MustCompile(`^[0-9]{1,20}:[-_A-Za-z0-9]{20,80}$`)
	telegramChat  = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z][A-Za-z0-9_]{3,63})$`)
)

// CheckTarget validates a target against its format and returns the
// fields that are wrong. No message quotes the value it refers to.
func CheckTarget(t Target) map[string]string {
	bad := map[string]string{}
	spec, ok := SpecOf(t.Format)
	if !ok {
		bad["format"] = "one of " + strings.Join(Formats(), ", ")
		return bad
	}
	if _, err := CheckURL(t.URL); err != nil {
		bad["url"] = err.Error()
	} else if t.Format == FormatNtfy {
		if _, topic, err := ntfySplit(t.URL); err != nil || !ntfyTopic.MatchString(topic) {
			bad["url"] = "the URL must end in the topic: letters, digits, - and _, at most 64"
		}
	}
	switch {
	case spec.Secret == Required && t.Secret == "":
		bad["secret"] = strings.ToLower(spec.SecretLabel) + " is required"
	case len(t.Secret) > 2000:
		bad["secret"] = "too long"
	case t.Format == FormatPushover && !pushoverKey.MatchString(t.Secret):
		bad["secret"] = "a Pushover application token is 20 to 40 letters and digits"
	case t.Format == FormatTelegram && !telegramToken.MatchString(t.Secret):
		bad["secret"] = "a Telegram bot token looks like <digits>:<letters, digits, - and _>"
	case t.Format == FormatGotify && strings.ContainsAny(t.Secret, "\r\n"):
		bad["secret"] = "must be one line"
	}
	switch {
	case spec.Recipient == Required && t.Recipient == "":
		bad["recipient"] = strings.ToLower(spec.RecipientLabel) + " is required"
	case t.Format == FormatPushover && !pushoverKey.MatchString(t.Recipient):
		bad["recipient"] = "a Pushover user or group key is 20 to 40 letters and digits"
	case t.Format == FormatTelegram && !telegramChat.MatchString(t.Recipient):
		bad["recipient"] = "a chat ID is a number (negative for a group) or @channelname"
	}
	if t.Priority != nil {
		switch {
		case spec.Priority == nil:
			bad["priority"] = "this format has no priority"
		case *t.Priority < spec.Priority.Min || *t.Priority > spec.Priority.Max:
			bad["priority"] = fmt.Sprintf("from %d to %d", spec.Priority.Min, spec.Priority.Max)
		}
	}
	return bad
}

// ntfySplit cuts a topic URL into the server's root, which takes JSON
// publishing, and the topic.
func ntfySplit(raw string) (root, topic string, err error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", "", err
	}
	p := strings.TrimRight(u.Path, "/")
	i := strings.LastIndex(p, "/")
	if i < 0 {
		return "", "", fmt.Errorf("no topic")
	}
	topic = p[i+1:]
	u.Path = p[:i] + "/"
	u.RawQuery = ""
	return u.String(), topic, nil
}

// Plain renders a message as a title and a plain-text body for a push
// service: the anime's title, at most eight labelled fields, at most five
// library-relative paths and a footer. It carries nothing a generic
// message does not.
func Plain(m Message) (title, body string) {
	title = titleOf(m.Kind)
	if m.Count > 1 {
		title = fmt.Sprintf("%s (%d)", title, m.Count)
	}
	var lines []string
	if t, _ := m.Data["title"].(string); t != "" {
		lines = append(lines, clip(t, 200))
	}
	if t, _ := m.Data["message"].(string); t != "" && m.Kind == KindTest {
		lines = append(lines, clip(t, 200))
	}
	n := 0
	for _, f := range fieldLabels {
		v, ok := m.Data[f.key]
		if !ok || n >= 8 {
			continue
		}
		if x, isNum := v.(float64); isNum && x == 0 {
			continue
		}
		if s := show(v); s != "" {
			lines = append(lines, f.label+": "+clip(s, 200))
			n++
		}
	}
	if ps := toStrings(m.Data["paths"]); len(ps) > 0 {
		sort.Strings(ps)
		for _, p := range ps {
			lines = append(lines, clip(p, 300))
		}
	}
	lines = append(lines, fmt.Sprintf("Kura · %s · event %d", Version, m.ID))
	return clip(title, 250), strings.Join(lines, "\n")
}

// appriseType is the Apprise notification type of a kind.
func appriseType(kind string) string {
	switch kind {
	case KindMediaUnavailable, KindAcquisitionFailed:
		return "failure"
	case KindReviewNeeded, KindOwnershipConflict, KindEntryRemoved:
		return "warning"
	case KindAnimeAdded, KindEpisodeAvailable, KindEpisodeUpgraded, KindImportCompleted:
		return "success"
	}
	return "info"
}

func priorityOr(p *int, spec FormatSpec) int {
	if p != nil {
		return *p
	}
	if spec.Priority != nil {
		return spec.Priority.Default
	}
	return 0
}

// serviceRequest builds the request of a push service: where it goes, its
// body and its headers.
func serviceRequest(t Target, m Message) (target string, body []byte, headers http.Header, err error) {
	spec, _ := SpecOf(t.Format)
	title, text := Plain(m)
	headers = http.Header{"Content-Type": {"application/json"}}
	var v any
	switch t.Format {
	case FormatNtfy:
		root, topic, serr := ntfySplit(t.URL)
		if serr != nil {
			return "", nil, nil, fmt.Errorf("the topic URL is not valid")
		}
		target = root
		v = map[string]any{"topic": topic, "title": title, "message": text, "priority": priorityOr(t.Priority, spec), "tags": []string{"kura"}}
		if t.Secret != "" {
			headers.Set("Authorization", "Bearer "+t.Secret)
		}
	case FormatGotify:
		target = joinPath(t.URL, "message")
		headers.Set("X-Gotify-Key", t.Secret)
		v = map[string]any{"title": title, "message": text, "priority": priorityOr(t.Priority, spec),
			"extras": map[string]any{"client::display": map[string]any{"contentType": "text/plain"}}}
	case FormatPushover:
		target = joinPath(t.URL, "1/messages.json")
		v = map[string]any{"token": t.Secret, "user": t.Recipient, "title": title, "message": text, "priority": priorityOr(t.Priority, spec)}
	case FormatTelegram:
		// The token is part of the path: the request URL is a secret, and
		// no error text quotes it (netguard.Sanitize).
		target = joinPath(t.URL, "bot"+t.Secret+"/sendMessage")
		v = map[string]any{"chat_id": t.Recipient, "text": clip(title+"\n"+text, 4000), "disable_web_page_preview": true}
	case FormatApprise:
		target = t.URL
		in := map[string]any{"title": title, "body": text, "type": appriseType(m.Kind), "format": "text"}
		if t.Secret != "" {
			in["urls"] = t.Secret
		}
		v = in
	default:
		return "", nil, nil, fmt.Errorf("unknown webhook format %q", t.Format)
	}
	body, err = json.Marshal(v)
	return target, body, headers, err
}

func joinPath(base, p string) string {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return base
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/" + p
	return u.String()
}
