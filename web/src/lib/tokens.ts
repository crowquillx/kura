import type { ParserToken } from "../api/types";

/** A run of a name: highlighted when `token` is set, plain otherwise. */
export interface Span {
  text: string;
  token: ParserToken | null;
}

/**
 * Token classes of internal/parse, grouped into the few colour families the
 * highlighter uses. An unlisted class falls into "other".
 */
export const TOKEN_FAMILY: Record<string, string> = {
  release_group: "group",
  title: "title",
  title_alt: "title",
  title_native: "title",
  title_qualifier: "title",
  episode_title: "eptitle",
  year: "year",
  season: "season",
  part: "season",
  cour: "season",
  volume: "season",
  episode: "episode",
  episode_range: "episode",
  episode_alt: "episode",
  episode_kind: "episode",
  release_version: "version",
  checksum: "checksum",
  resolution: "video",
  source: "video",
  service: "video",
  video_codec: "video",
  bit_depth: "video",
  hdr: "video",
  audio_codec: "audio",
  audio_channels: "audio",
  audio_flags: "audio",
  subtitle_flags: "audio",
  language: "audio",
  release_flags: "other",
  container: "other",
  id: "id",
  info: "other",
  unknown: "unknown",
};

export function tokenFamily(cls: string): string {
  return TOKEN_FAMILY[cls] ?? "other";
}

function sane(tokens: readonly ParserToken[]): ParserToken[] {
  const sorted = tokens
    .filter((t) => Number.isInteger(t.start) && Number.isInteger(t.end) && t.start >= 0 && t.end > t.start)
    .sort((a, b) => a.start - b.start || b.end - a.end);
  const out: ParserToken[] = [];
  let cursor = 0;
  for (const t of sorted) {
    if (t.start < cursor) continue; // overlapping: keep the first, longest
    out.push(t);
    cursor = t.end;
  }
  return out;
}

function build(tokens: ParserToken[], length: number, slice: (a: number, b: number) => string): Span[] | null {
  const spans: Span[] = [];
  let cursor = 0;
  for (const t of tokens) {
    if (t.end > length) return null;
    const text = slice(t.start, t.end);
    if (text !== t.text) return null;
    if (t.start > cursor) spans.push({ text: slice(cursor, t.start), token: null });
    spans.push({ text, token: t });
    cursor = t.end;
  }
  if (cursor < length) spans.push({ text: slice(cursor, length), token: null });
  return spans;
}

/**
 * Splits a name into spans along the parser's tokens.
 *
 * The parser is written in Go and reports byte offsets into the UTF-8 name,
 * which differ from JavaScript string indices as soon as the name holds a
 * non-ASCII character. Offsets are applied to the encoded bytes first and
 * checked against each token's own text; UTF-16 indices are the second
 * attempt. If neither reproduces the token texts the name is returned as
 * one plain span: a wrong highlight is worse than none.
 */
export function tokenSpans(raw: string, tokens: readonly ParserToken[] | null | undefined): Span[] {
  if (raw === "") return [];
  if (!tokens || tokens.length === 0) return [{ text: raw, token: null }];
  const list = sane(tokens);
  const bytes = new TextEncoder().encode(raw);
  const decoder = new TextDecoder();
  const byBytes = build(list, bytes.length, (a, b) => decoder.decode(bytes.subarray(a, b)));
  if (byBytes) return byBytes;
  const byUnits = build(list, raw.length, (a, b) => raw.slice(a, b));
  if (byUnits) return byUnits;
  return [{ text: raw, token: null }];
}
