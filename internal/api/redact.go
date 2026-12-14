package api

import (
	"log/slog"
	"strings"
)

// sensitiveKeys are attribute names whose values never reach a log. The
// request log does not record headers or bodies at all; this is the second
// line, for an attribute added by mistake.
var sensitiveKeys = []string{"authorization", "cookie", "password", "secret", "token", "api_key", "apikey", "api-key", "x-api-key", "session"}

// RedactAttr is a slog ReplaceAttr function that blanks the value of every
// attribute whose key names a credential.
func RedactAttr(_ []string, a slog.Attr) slog.Attr {
	key := strings.ToLower(a.Key)
	for _, s := range sensitiveKeys {
		if strings.Contains(key, s) {
			return slog.String(a.Key, "[redacted]")
		}
	}
	return a
}
