# internal/secretbox

Envelope encryption for the secrets Kura stores in SQLite. Standard library only (`crypto/aes`, `crypto/cipher`, `crypto/rand`).

- **Key file.** 32 random bytes as 64 hexadecimal digits, mode 0600, created when it does not exist (`LoadOrCreateKey`). It lives outside the database: `secret.key` in the data directory, or wherever `KURA_SECRET_KEY_FILE` points. A file that is not a key is an error, never replaced.
- **Data key.** One random 256-bit key per database, stored in the database wrapped with the key file's key (AES-256-GCM, `NewDataKey`, `Unwrap`). Changing the key file later means re-wrapping one value, not re-encrypting every secret; nothing does that yet.
- **Values.** `Box.Seal(use, plain)` gives `kura:v1:` plus base64 of a random 96-bit nonce and the AES-256-GCM ciphertext. `use` (`indexer.api_key`, `backend.secret`, …) is authenticated as additional data, so a ciphertext copied into another column does not open. The empty string stays empty; a sealed value is not sealed again. `Box.Unseal` returns a value without the prefix unchanged: that is plaintext from before encryption existed, which the application seals at the next start.
- **Wrong key file.** `Unwrap` fails with `ErrLocked`. The application then runs with its secrets locked (see `internal/app`, `secrets.go`).

`KeyID` is the first 8 hexadecimal digits of a SHA-256 over the key: a public name to tell two key files apart.

What it does not do: it does not protect against someone who has both the database and the key file (the default layout keeps them in one directory, so this is protection of backups and of copies of the database, not of a compromised host); it does not hide which rows have a secret or how long it is; it has no key rotation command.

Tests: `TestKeyFile`, `TestSealAndOpen`.
