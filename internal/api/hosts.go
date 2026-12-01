package api

import (
	"net"
	"net/netip"
	"net/url"
	"strings"
)

// hostPolicy decides which Host header values the server answers to. A page
// on another site can make a browser send requests to a name that the
// attacker later points at this server's address (DNS rebinding); the
// browser then treats the attacker's origin and this server as one. Such a
// request always carries the attacker's name in Host, so refusing unknown
// names closes the hole.
type hostPolicy struct {
	any   bool
	anyIP bool
	names map[string]bool
}

func newHostPolicy(cfg Config) hostPolicy {
	p := hostPolicy{anyIP: cfg.AllowIPHosts, names: map[string]bool{"localhost": true}}
	for _, h := range cfg.AllowedHosts {
		h = strings.TrimSpace(h)
		if h == "*" {
			p.any = true
			continue
		}
		if n := normaliseHost(h); n != "" {
			p.names[n] = true
		}
	}
	if cfg.BaseURL != "" {
		if u, err := url.Parse(cfg.BaseURL); err == nil {
			if n := normaliseHost(u.Host); n != "" {
				p.names[n] = true
			}
		}
	}
	return p
}

// normaliseHost reduces a Host header value, or a configured name, to a
// lower-case host without port, brackets or trailing dot. An IP address is
// returned in its canonical text form.
func normaliseHost(hostport string) string {
	h := strings.TrimSpace(hostport)
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
	if a, err := netip.ParseAddr(h); err == nil {
		return a.Unmap().WithZone("").String()
	}
	return strings.ToLower(strings.TrimSuffix(h, "."))
}

func (p hostPolicy) allowed(hostport string) bool {
	if p.any {
		return true
	}
	h := normaliseHost(hostport)
	if h == "" {
		return false
	}
	if p.names[h] || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if a, err := netip.ParseAddr(h); err == nil {
		return a.IsLoopback() || p.anyIP
	}
	return false
}
