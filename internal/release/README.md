# internal/release

The normalised model of something an indexer offers.

A `Release` holds the original title, the protocol (`torrent` or `usenet`), the info hash (lower-case hex; a base32 hash from a magnet is decoded), the magnet, the download URL, size, file count, seeders, publish date, the indexer, source IDs (`nyaa` is the number in a `nyaa.*/view/<id>` URL) and categories. `Magnet` and `DownloadURL` are tagged `json:"-"`: a download URL can carry an indexer key, so it is never serialised by accident, never logged and never part of an error.

`Attrs` are the typed attributes: source medium, processing, remux, resolution, video codec, bit depth, HDR, audio codec and channels, audio languages, dual audio, dub-only, subtitle languages, subtitle format, signs-only, release group, version, batch, complete, uncensored. Each is a value with a **provenance**:

| Provenance | Meaning | Who sets it today |
|---|---|---|
| `confirmed` | Measured from the content or matched by content hash | Nothing. Kura reads no content. |
| `declared` | Stated by a structured indexer field or a catalogue for this exact release | `Normalize` (a file count above 1 declares a batch), `Declare` (Newznab `language` and `subs` attributes) |
| `parsed` | Read from the release name by `internal/parse` | `FromParse` |
| `inferred` | Derived by a rule | `FromParse`, in three places, each named in the attribute's `Source` |
| empty | Unknown: no evidence | |

The inferences: Japanese audio when the name states no audio language; Japanese plus English when it says dual audio and names no languages; Japanese plus the named languages under `MULTi`; the language of the name's script (`NameScript`: Cyrillic is Russian, and so on) when the name is written in one and states no audio; English subtitles under a "Multi-Subs" tag that lists fewer than two languages. Languages the parser found with their role (`parse.Result.AudioLanguages`, `SubtitleLanguages`) are `parsed`: an original-audio tag such as `VOSTFR` is Japanese audio, and dual audio with exactly one other named language is Japanese and that language. `Provenance.Known()` is true for confirmed, declared and parsed; the quality model lets only a known value satisfy a requirement.

Keys:

- `Key()` is the deduplication key: `btih:<hash>` when there is a hash, otherwise the normalised title with the size and the indexer.
- `BlockKeys()` is the identity a blocklist entry is stored under: the hash, else the indexer GUID, else the key.

Limits:

- WEB-DL and WEBRip are told apart by the word "rip" in the source token. A name that says only "WEB" is taken as WEB-DL.
- A stored asset's name parse has no tokens, so a library file that says "WEBRip" is read as WEB-DL when it is scored. An acquired asset keeps its attributes and is not affected.
- Nothing produces `confirmed`. It exists so that a later probe or AniDB match has a place.
