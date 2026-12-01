# 0011. argon2id password hashes; `golang.org/x/crypto` as a dependency

Date: 2026-11-30. Status: Accepted.

## Context

The HTTP server needs accounts. Passwords must be stored with a memory-hard hash ([security.md](../security.md)). The Go standard library has PBKDF2 and no memory-hard function. AGENTS.md requires a record for every new dependency, with its licence.

## Decision

- Passwords are hashed with **argon2id** and stored as PHC strings (`$argon2id$v=19$m=…,t=…,p=…$salt$hash`): a 16-byte random salt, a 32-byte key.
- Default cost: 46 MiB, 1 pass, 1 thread, the first argon2id configuration in the OWASP password storage guidance. The cost is read back from each stored string, within limits, so stored hashes keep working when the default changes.
- At most four hashes are computed at once, so a burst of logins cannot allocate memory without bound.
- The implementation is `golang.org/x/crypto/argon2`. Licence: BSD-3-Clause, compatible with AGPL-3.0-only. It brings no further dependency beyond `golang.org/x/sys`, which was already indirect.
- Session tokens and API keys are 256-bit random values, so they are stored as a plain SHA-256: a slow hash protects a low-entropy secret and adds nothing to a random one.

## Consequences

- One more direct dependency, maintained by the Go project.
- A login costs about 46 MiB of memory for a fraction of a second. On a very small host the cost can be lowered only by changing the default in code; there is no setting for it yet.
- There is no rehash-on-login yet. When the default cost changes, existing hashes stay at their old cost until the password is changed, and there is no API to change a password yet.
