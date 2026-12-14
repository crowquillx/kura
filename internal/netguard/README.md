# internal/netguard

The outbound HTTP rule every client in Kura shares: the media server, indexers, download backends, SeaDex and the external index.

- `CheckURL`: an absolute `http` or `https` URL with a host and without credentials, query or fragment.
- `AddressAllowed` and `NewHTTPClient`: the address rule, applied to the address actually dialled, after name resolution. Link-local addresses (which hold the cloud metadata endpoints) are always refused; with `network.allow_private` off, loopback, private, unique-local, carrier-grade NAT, unspecified and multicast addresses are refused too. No proxy, no redirects.
- `Client`: one polite client per remote service. A minimum spacing between requests, a capped response body (`ErrBodyTooLarge`), bounded retries on 429 and 5xx and on transport errors with exponential backoff, `Retry-After` honoured (seconds or an HTTP date, capped by `BackoffCap`). A refused address is never retried. Any other status, including 404, is returned to the caller as an answer.
- `Sanitize`: Go's HTTP client puts the full URL into its errors. An indexer URL holds an API key, so every error that leaves this package has the URL removed.

`internal/mediaserver` keeps its `CheckURL`, `AddressAllowed`, `NewHTTPClient` and `ErrBlockedAddress` names; they call this package.

It imports nothing from Kura.
