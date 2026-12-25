# 0025. Security defaults for a home network

Date: 2026-12-03. Status: Accepted. Changes defaults set in the server session of 2026-11-30 ([security.md](../security.md)); ADR 0011 (argon2id) stands.

## Context

Kura is meant to run on a home network beside the media server, reached from a phone or a laptop as `http://kura`, an address, or a Tailscale name. It is never meant to be reachable from the internet. The owner's experience of the first deployment:

- A phone opening `http://kura` got refusals. The Host allow-list answered `421` to any name not given with `--allowed-host`. The CSRF check compared the whole `Origin` (with its port) with `Host`, so a reverse proxy that changed the port or the host made the browser's own page "cross-origin". It also refused a session request with neither `Sec-Fetch-Site` nor `Origin`. Browsers send `Sec-Fetch-Site` only to secure origins, so plain-HTTP pages never carry it.
- The password rules (at least 10 characters, nothing built from the username) were more than the owner wants for a server on their own network.
- Sessions ended after 24 hours idle, so the phone had to sign in again almost every day.
- Setup from a container's published port always needed the one-time token, because requests arrive from the Docker bridge address.

Each control was built as if the server were exposed. On a home network they cost more in usability than they protect.

## Decision

- **Host check off by default.** Without `--allowed-host`, the server answers to every `Host`. Giving `--allowed-host` turns the old allow-list back on, with exactly the old rules. The protection given up is against DNS rebinding. A rebinding page has no session cookie for Kura, because cookies follow the name and the attacker's name has none, so it could reach only the public routes.
- **CSRF refuses only a positive cross-site signal.** A cookie-authenticated request that changes state is refused when `Sec-Fetch-Site` is `cross-site`. Without `Sec-Fetch-Site`, it is refused when `Origin` names a host that is not one of these:
  - the request's `Host` or `X-Forwarded-Host`;
  - the host of `--base-url`, or an `--allowed-host`;
  - a local name or address: loopback, RFC 1918, RFC 4193, link-local and `100.64.0.0/10` addresses, a name without a dot, and names under `.local`, `.lan`, `.home`, `.home.arpa`, `.internal`, `.localhost`, `.localdomain`, `.intranet`, `.private` and `.ts.net`.

  Scheme and port are ignored. A request with neither header passes, and so does `Origin: null` without `Sec-Fetch-Site` (amended the same day, below). The session cookie stays `SameSite=Lax`, which already keeps it off a cross-site `POST` in current browsers. API keys stay exempt.
- **Any non-empty password.** At most 1024 bytes, as before. The username is no longer checked against it.
- **Long sessions.** 90 days idle and 365 days absolute, up from 24 hours and 30 days. Logout, a password change and session deletion still end sessions at once.
- **Setup without a token from the local network.** The one-time setup token is needed only when the request comes from outside the local network (loopback, private, link-local and carrier-grade NAT addresses). A request passed on by a proxy that is not trusted is local only when every address in its `X-Forwarded-For` is (amended 2026-12-25; it was the first address, which the client can choose).

Unchanged: argon2id hashing, the login rate limit, API keys and scopes, secrets stored encrypted, everything about outbound requests, and the zero-content-read and mount rules.

## Consequences

- `http://kura`, an address, a MagicDNS name and a reverse proxy on the LAN all work with no flags.
- A Kura instance that is exposed to the internet is now weakly protected: short passwords, no Host check, and a setup that anyone behind the same proxy might complete. [security.md](../security.md) and [deployment.md](../deployment.md) say so. Anyone who exposes it should set `--allowed-host` and `--base-url`, choose a long password, and put an authenticating reverse proxy in front.
- The local-name rule is a list of suffixes, not a DNS lookup. A public domain used only inside a home network is not "local" by its name; it passes when it is the request's own `Host`, the forwarded host, `--base-url` or an `--allowed-host`.
- Tests: `internal/api` `TestRelaxedCSRF`, `TestPasswordRules`, `TestSetupToken` (local-network cases), `TestSessionExpiryAndLogout`, `TestEndToEnd`; `cmd/kura` `TestServe` keeps the strict allow-list path through `--allowed-host`.

## Amendment, 2026-12-03: `Origin: null`

The phone still got "cross-origin request refused … an unknown origin" on `http://kura` after this change. Every response carried `Referrer-Policy: no-referrer`, and under that policy the Fetch standard serialises the origin of a non-GET request as `null`, even for the page's own request; over plain HTTP no `Sec-Fetch-Site` came with it. The check read `null` as a foreign origin. Now `Origin: null` counts as no signal (the SameSite=Lax cookie keeps the other senders of `null`, a sandboxed frame or a `data:` page on another site, unauthenticated), and responses carry `Referrer-Policy: same-origin`, so a browser names the real origin again. The tests had set headers by hand and never as a browser does; `TestRelaxedCSRF` now has the `null` cases. Still not tried from a real phone.
