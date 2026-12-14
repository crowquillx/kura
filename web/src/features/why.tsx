import { useQuery } from "@tanstack/react-query";
import { assetQuery } from "../api/queries";
import type { Candidate, Evidence, EpisodeRef, Identification, ParsedName } from "../api/types";
import { anidbFileUrl } from "../lib/anidb";
import { bytes, dateTime, epLabel, episodeText } from "../lib/format";
import { confidenceText, evidenceKindName, identificationSentence, originName, TIER_WORDS, viaText } from "../lib/identification";
import { reasonInfo } from "../lib/reasons";
import { Dialog } from "../ui/Dialog";
import { ExternalLink } from "../ui/ExternalLink";
import { Badge, Button, DefList, ErrorState, Loading, StateBadge } from "../ui/primitives";
import { ReasonBadge, ReasonLine } from "../ui/Reason";
import { Term } from "../ui/Term";
import { TokenLegend, TokenText } from "../ui/TokenText";

export function refText(r: EpisodeRef): string {
  return `aid ${r.aid} ep ${epLabel(r.kind, r.number)}`;
}

/** Many references as short text, grouped by anime: "aid 144 ep 1–26". */
export function refsText(refs: readonly EpisodeRef[]): string {
  const byAid = new Map<number, EpisodeRef[]>();
  for (const r of refs) byAid.set(r.aid, [...(byAid.get(r.aid) ?? []), r]);
  return [...byAid.entries()].map(([aid, list]) => `aid ${aid} ep ${episodeText(list)}`).join("; ");
}

export function sameRefs(a: readonly EpisodeRef[], b: readonly EpisodeRef[]): boolean {
  if (a.length !== b.length) return false;
  const key = (r: EpisodeRef) => `${r.aid}:${r.kind}:${r.number}`;
  const set = new Set(a.map(key));
  return b.every((r) => set.has(key(r)));
}

/** "link:anime/Show/Season 01/x.mkv" → ["link", "anime/Show/Season 01/x.mkv"]. */
export function splitProvenance(p: string): [origin: string, path: string] {
  const i = p.indexOf(":");
  if (i <= 0 || i > 12) return ["", p];
  return [p.slice(0, i), p.slice(i + 1)];
}

/** The sentence of an identification or review reason, or "" (lib/reasons). */
export function reasonSentence(code: string): string {
  return code ? reasonInfo(code, "identification").text : "";
}

/** What a kind of evidence is, in words (lib/identification). */
export function evidenceName(kind: string): string {
  return evidenceKindName(kind);
}

const n = (v: unknown): number => (typeof v === "number" ? v : Number(v) || 0);

/** The counts of a `folder_consensus` row as a sentence, with the two floors it had to clear. */
export function consensusText(d: Record<string, unknown>): string {
  const share = Number(d.agreement);
  const reading = d.reading && typeof d.reading === "object" ? (d.reading as Record<string, unknown>) : null;
  const parts = [
    `${n(d.identified)} of the folder's ${n(d.numbered_files)} numbered files were identified under this reading`,
    `the library links of ${n(d.links_agree)} of ${n(d.with_library_links)} linked files agree${Number.isFinite(share) ? ` (${(share * 100).toFixed(1)}%)` : ""}, ${n(d.links_disagree)} disagree`,
    `needed: at least ${n(d.min_files)} files and ${(n(d.min_agreement) * 100).toFixed(0)}% agreement`,
  ];
  if (reading) parts.push(`reading: aid ${n(reading.aid)}${reading.kind ? ` kind ${String(reading.kind)}` : ""}${n(reading.offset) !== 0 ? `, offset ${n(reading.offset)}` : ""}`);
  return parts.join(" · ");
}

/** An `anidb_file` row: what the record is, and that the file itself was not read. */
function AniDBFileDetail({ d }: { d: Record<string, unknown> }) {
  const coverage = Array.isArray(d.coverage) ? (d.coverage as { percent_start?: number; percent_end?: number; PercentStart?: number; PercentEnd?: number }[]) : [];
  return (
    <div className="mt-1 flex flex-col gap-1" data-testid="anidb-file-evidence">
      <p className="flex flex-wrap items-center gap-1.5">
        <Badge tone="info" help="The ED2K hash came from an external index that downloaded the same torrent; Kura did not compute it.">
          {typeof d.label === "string" ? d.label : "hash from index"}
        </Badge>
        <Badge help="Kura never reads a file's content: every fact here comes from names, sizes and records.">content not verified by Kura</Badge>
        {d.deprecated === true ? (
          <Badge tone="warn" help="AniDB marks this file record as deprecated: a newer record replaced it.">
            deprecated record
          </Badge>
        ) : null}
        {typeof d.version === "number" ? <Badge>v{d.version}</Badge> : null}
        {typeof d.group === "string" && d.group ? <Badge>{d.group}</Badge> : null}
      </p>
      <p className="text-xs text-faint wrap-anywhere tnum">
        {n(d.fid) > 0 ? <ExternalLink href={anidbFileUrl(n(d.fid))}>AniDB file {n(d.fid)}</ExternalLink> : "AniDB file"}
        {typeof d.size === "number" ? ` · ${bytes(d.size)} exactly` : ""}
        {typeof d.ed2k === "string" && d.ed2k ? ` · ed2k ${d.ed2k}` : ""}
        {coverage.length > 0 ? ` · covers ${coverage.map((c) => `${c.percent_start ?? c.PercentStart ?? 0}–${c.percent_end ?? c.PercentEnd ?? 100}%`).join(", ")} (AniDB's percentages)` : ""}
      </p>
    </div>
  );
}

function detailText(detail: Record<string, unknown> | null): string {
  if (!detail) return "";
  return Object.entries(detail)
    .map(([k, v]) => `${k.replace(/_/g, " ")}: ${Array.isArray(v) ? v.join(", ") : typeof v === "object" && v !== null ? JSON.stringify(v) : String(v)}`)
    .join(" · ");
}

/** Every evidence row of an identification: kind, provenance, verdict, readings. */
export function EvidenceTable({ evidence }: { evidence: Evidence[] }) {
  if (evidence.length === 0) return <p className="text-sm text-muted">No evidence was recorded.</p>;
  return (
    <table className="rtable" data-testid="evidence-table">
      <thead>
        <tr>
          <th>Kind</th>
          <th>Verdict</th>
          <th>Provenance</th>
          <th>Reads as</th>
          <th className="num">Weight</th>
        </tr>
      </thead>
      <tbody>
        {evidence.map((e) => {
          const [origin, path] = splitProvenance(e.provenance);
          return (
            <tr key={e.id}>
              <td data-label="Kind" className="font-medium" data-evidence-kind={e.kind}>
                {evidenceName(e.kind)}
              </td>
              <td data-label="Verdict">
                <StateBadge value={e.verdict} />
              </td>
              <td data-label="Provenance" className="max-w-[26rem]">
                {origin ? (
                  <span className="mr-1.5 inline-flex" data-origin={origin}>
                    <Badge help={`Recorded as “${origin}”.`}>{originName(origin)}</Badge>
                  </span>
                ) : null}
                <span className="font-mono text-xs text-muted wrap-anywhere">{path}</span>
                {e.detail === null ? null : e.kind === "anidb_file" ? (
                  <AniDBFileDetail d={e.detail} />
                ) : e.kind === "folder_consensus" ? (
                  <p className="mt-1 text-xs text-faint wrap-anywhere" data-testid="folder-consensus-evidence">
                    {consensusText(e.detail)}
                  </p>
                ) : (
                  <p className="mt-1 text-xs text-faint wrap-anywhere">{detailText(e.detail)}</p>
                )}
              </td>
              <td data-label="Reads as">
                {e.readings.length === 0 ? (
                  <span className="text-faint">no episode</span>
                ) : (
                  <ul className="flex flex-col gap-1">
                    {e.readings.map((r, i) => (
                      <li key={i} className="text-xs">
                        <span className="tnum">{refsText(r.refs)}</span>
                        <span className="block text-faint">
                          by {viaText(r.via)}
                          {r.mapping_confidence ? ` · mapping data ${r.mapping_confidence.replace(/_/g, " ")}` : ""}
                        </span>
                      </li>
                    ))}
                  </ul>
                )}
              </td>
              <td data-label="Weight" className="num">
                {e.weight}
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

export function CandidateList({ candidates }: { candidates: Candidate[] }) {
  if (candidates.length === 0) return <p className="text-sm text-muted">The evidence names no episode.</p>;
  return (
    <ul className="flex flex-col gap-1.5 text-sm">
      {candidates.map((c, i) => (
        <li key={i} className="flex flex-wrap items-baseline gap-x-2">
          <span className="font-medium tnum">{c.label}</span>
          <span className="text-xs text-faint">by {c.via.map(viaText).join(" · ")}</span>
        </li>
      ))}
    </ul>
  );
}

/** Facts the parser read from a name. They come from the name, never from the file. */
export function ParsedFacts({ parsed }: { parsed: ParsedName }) {
  const facts: [string, string][] = [];
  if (parsed.release_group) facts.push(["Group", parsed.release_group]);
  if (parsed.resolution_raw || parsed.resolution) facts.push(["Resolution", parsed.resolution_raw || `${parsed.resolution}p`]);
  if (parsed.source) facts.push(["Source", parsed.source + (parsed.remux ? " remux" : "")]);
  if (parsed.service) facts.push(["Service", parsed.service]);
  if (parsed.video_codec) facts.push(["Video", parsed.video_codec + (parsed.bit_depth ? ` ${parsed.bit_depth}-bit` : "")]);
  if (parsed.audio_codec) facts.push(["Audio", [parsed.audio_codec, parsed.audio_channels].filter(Boolean).join(" ")]);
  if (parsed.version) facts.push(["Version", `v${parsed.version}`]);
  if (parsed.crc32) facts.push(["CRC in name", parsed.crc32]);
  if (facts.length === 0) return null;
  return (
    <ul className="flex flex-wrap gap-1.5" aria-label="Read from the name">
      {facts.map(([k, v]) => (
        <li key={k}>
          <Badge>
            <span className="text-faint">{k}</span> {v}
          </Badge>
        </li>
      ))}
    </ul>
  );
}

/** No library link points at the file any more, and Kura did not acquire it. */
export function UnreferencedBadge() {
  return (
    <span data-testid="unreferenced" className="inline-flex">
      <Badge tone="warn" help="No library link points at this file any more, and Kura did not acquire it. A referenced copy of the same episode is preferred when one exists.">
        unreferenced
      </Badge>
    </span>
  );
}

/**
 * An identification in words first ("Inferred from names and mappings — 87 %
 * sure", the reason as a sentence), then the raw status, tier and confidence
 * as secondary detail.
 */
export function IdentificationHeader({ ident }: { ident: Identification }) {
  const tierHelp = TIER_WORDS[ident.tier]?.text ?? ident.tier_label;
  return (
    <div className="flex flex-col gap-2">
      <p className="text-sm font-medium" data-testid="identification-sentence">
        {identificationSentence(ident)}
        {ident.tier === "verified" ? <span className="font-normal text-muted"> · Kura did not read the file: the hash came from an external index.</span> : null}
      </p>
      {ident.reason ? (
        <p className="text-sm text-muted" data-testid="reason-text">
          <ReasonLine code={ident.reason} family="identification" />
        </p>
      ) : null}
      <p className="flex flex-wrap items-center gap-2 text-xs text-faint" data-testid="identification-raw">
        <StateBadge value={ident.status} />
        <span className="inline-flex items-center gap-1">
          <Term term="tier" />
          <Badge tone={ident.tier === "verified" ? "ok" : "neutral"} help={tierHelp || undefined}>
            {ident.tier}
          </Badge>
        </span>
        <span className="tnum">
          <Term term="confidence" /> {ident.confidence.toFixed(2)} <span className="sr-only">({confidenceText(ident.confidence)})</span>
        </span>
        {ident.reason ? <ReasonBadge code={ident.reason} family="identification" tone={ident.status === "review" ? "warn" : "neutral"} /> : null}
      </p>
      <p className="text-sm wrap-anywhere" data-testid="identification-summary">
        {ident.summary}
      </p>
    </div>
  );
}

/** The "why" drawer of an asset: identification summary and every evidence row. */
export function WhyDrawer({ assetId, onClose, onReidentify }: { assetId: number | null; onClose: () => void; /** Offers "Re-identify…" when set. */ onReidentify?: (assetId: number) => void }) {
  const q = useQuery({ ...assetQuery(assetId ?? 0), enabled: assetId !== null });
  const a = q.data;
  return (
    <Dialog open={assetId !== null} onClose={onClose} variant="drawer" size="lg" title="Why this file is this episode" description={a ? `Asset ${a.id}` : undefined}>
      {q.isPending ? (
        <Loading />
      ) : q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      ) : a ? (
        <div className="flex flex-col gap-6">
          <section aria-label="File" className="flex flex-col gap-2">
            <h3 className="text-sm font-semibold">Release name</h3>
            {a.release ? <TokenText raw={a.release.name} tokens={a.release.parsed?.tokens} /> : <p className="font-mono text-sm wrap-anywhere">{a.rel_path}</p>}
            {a.release?.parsed ? <ParsedFacts parsed={a.release.parsed} /> : null}
            <TokenLegend />
            <DefList
              items={[
                ["Size", <span key="s" className="tnum">{bytes(a.size)}</span>],
                [
                  "State",
                  <span key="st" className="flex flex-wrap items-center gap-1.5">
                    <StateBadge value={a.state} />
                    {a.unreferenced ? <UnreferencedBadge /> : null}
                  </span>,
                ],
                ["Storage root", a.storage_root],
                ["Modified", dateTime(a.mtime)],
                ["Content read", "never: every fact here comes from names and metadata"],
              ]}
            />
          </section>

          <section aria-label="Identification" className="flex flex-col gap-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h3 className="text-sm font-semibold">Identification</h3>
              {onReidentify && a.identification && a.storage_root_kind !== "reference" ? (
                <Button size="sm" onClick={() => onReidentify(a.id)}>
                  Re-identify…
                </Button>
              ) : null}
            </div>
            {a.identification ? (
              <>
                <IdentificationHeader ident={a.identification} />
                {a.identification.episodes.length > 0 ? (
                  <p className="text-sm">
                    <span className="text-faint">Is </span>
                    {a.identification.episodes.map((e, i) => (
                      <span key={i} className="tnum">
                        {i > 0 ? ", " : ""}
                        {e.title} {epLabel(e.kind, e.number)}
                        {e.percent_start !== 0 || e.percent_end !== 100 ? ` (${e.percent_start}–${e.percent_end}%)` : ""}
                      </span>
                    ))}
                  </p>
                ) : null}
              </>
            ) : (
              <p className="text-sm text-muted">This asset has no identification.</p>
            )}
          </section>

          {a.identification ? (
            <>
              <section aria-label="Evidence" className="flex flex-col gap-2">
                <h3 className="text-sm font-semibold">Evidence</h3>
                <div className="rounded-md border border-line">
                  <EvidenceTable evidence={a.identification.evidence} />
                </div>
              </section>
              <section aria-label="Candidates" className="flex flex-col gap-2">
                <h3 className="text-sm font-semibold">Candidate readings</h3>
                <CandidateList candidates={a.identification.candidates} />
              </section>
            </>
          ) : null}

          {(a.source_findings ?? []).length > 0 ? (
            <section aria-label="Link findings" className="flex flex-col gap-2">
              <h3 className="text-sm font-semibold">
                <Term term="link_findings">Link findings</Term>
              </h3>
              <ul className="flex flex-col gap-2">
                {(a.source_findings ?? []).map((f) => (
                  <li key={f.id} className="rounded-md border border-line p-2 text-sm">
                    <p className="flex flex-wrap items-center gap-2">
                      <Badge tone={f.resolved ? "neutral" : "warn"} help={f.kind === "wrong_link" ? "This library link names other episodes than the file it points at is." : undefined}>
                        {f.kind === "wrong_link" ? "wrong link" : String(f.kind).replace(/_/g, " ")}
                      </Badge>
                      {f.resolved ? <Badge>resolved</Badge> : null}
                      <span className="tnum">
                        link says {f.claims_label || "nothing readable"}; the file is {f.is_label}
                      </span>
                    </p>
                    <p className="mt-1 font-mono text-xs text-muted wrap-anywhere">{f.link_path}</p>
                  </li>
                ))}
              </ul>
            </section>
          ) : null}

          <section aria-label="Library links" className="flex flex-col gap-2">
            <h3 className="text-sm font-semibold">Library links to this file</h3>
            {a.sources.length === 0 ? (
              <p className="text-sm text-muted">No library link points at this file.</p>
            ) : (
              <ul className="flex flex-col gap-2">
                {a.sources.map((s) => (
                  <li key={s.id} className="rounded-md border border-line p-2">
                    <TokenText raw={s.link_path} tokens={s.parsed?.tokens} />
                    <p className="mt-1 text-xs text-faint">
                      {s.storage_root} · {s.present ? "present" : "gone"}
                    </p>
                  </li>
                ))}
              </ul>
            )}
          </section>
        </div>
      ) : null}
    </Dialog>
  );
}
