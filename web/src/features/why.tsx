import { useQuery } from "@tanstack/react-query";
import { assetQuery } from "../api/queries";
import type { Candidate, Evidence, EpisodeRef, Identification, ParsedName } from "../api/types";
import { bytes, dateTime, epLabel, episodeText, humanize } from "../lib/format";
import { Dialog } from "../ui/Dialog";
import { Badge, Button, DefList, ErrorState, Loading, StateBadge } from "../ui/primitives";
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

/** Review and identification reasons that need a sentence, not only a name. */
export const REASON_TEXT: Record<string, string> = {
  folder_consensus: "Identified by its own name: the other files of its release folder were identified under the same reading of their numbers, and its one library link disagrees. That link is listed under link findings.",
  anidb_disagrees: "The names say one thing and AniDB's file record another. The candidates are the two readings.",
  reopened: "A person took back a decision on this file. The names would settle it by themselves, so it is held for a person instead of being applied again at once.",
};

/** What the kinds of evidence are, where the name alone does not say. */
export const EVIDENCE_NAMES: Record<string, string> = {
  folder_consensus: "Release-folder consensus",
  anidb_file: "AniDB file record",
};

export function evidenceName(kind: string): string {
  return EVIDENCE_NAMES[kind] ?? humanize(kind);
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
        <Badge tone="info" title="The ED2K hash came from an external index that downloaded the same torrent; Kura did not compute it">
          {typeof d.label === "string" ? d.label : "hash from index"}
        </Badge>
        <Badge title="Kura did not read the file">content not verified by Kura</Badge>
        {d.deprecated === true ? (
          <Badge tone="warn" title="AniDB marks this file record as deprecated: a newer record replaced it">
            deprecated record
          </Badge>
        ) : null}
        {typeof d.version === "number" ? <Badge>v{d.version}</Badge> : null}
        {typeof d.group === "string" && d.group ? <Badge>{d.group}</Badge> : null}
      </p>
      <p className="text-xs text-faint wrap-anywhere tnum">
        AniDB file {n(d.fid)}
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
                {origin ? <Badge className="mr-1.5">{origin}</Badge> : null}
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
                          via {r.via.replace(/\+/g, " + ").replace(/_/g, " ")}
                          {r.mapping_confidence ? ` · mapping ${r.mapping_confidence}` : ""}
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
          <span className="text-xs text-faint">{c.via.map((v) => v.replace(/_/g, " ")).join(" · ")}</span>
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
      <Badge tone="warn" title="No library link points at this file any more, and Kura did not acquire it. A referenced copy of the same episode is preferred when one exists.">
        unreferenced
      </Badge>
    </span>
  );
}

export function IdentificationHeader({ ident }: { ident: Identification }) {
  return (
    <div className="flex flex-col gap-2">
      <p className="flex flex-wrap items-center gap-2">
        <StateBadge value={ident.status} />
        <Badge tone={ident.tier === "verified" ? "ok" : "neutral"} title={ident.tier_label}>
          {ident.tier}
        </Badge>
        <span className="text-sm text-muted tnum">confidence {ident.confidence.toFixed(2)}</span>
        {ident.manual ? <Badge tone="accent">decided by a person</Badge> : null}
        {ident.reason ? <Badge tone={ident.status === "review" ? "warn" : "neutral"}>{ident.reason.replace(/_/g, " ")}</Badge> : null}
      </p>
      {ident.tier_label ? (
        <p className="text-sm font-medium" data-testid="tier-label">
          {ident.tier_label}
          {ident.tier === "verified" ? <span className="font-normal text-muted"> · Kura did not read the file: the hash came from an external index.</span> : null}
        </p>
      ) : null}
      {REASON_TEXT[ident.reason] ? (
        <p className="text-xs text-muted" data-testid="reason-text">
          {REASON_TEXT[ident.reason]}
        </p>
      ) : null}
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
              <h3 className="text-sm font-semibold">Link findings</h3>
              <ul className="flex flex-col gap-2">
                {(a.source_findings ?? []).map((f) => (
                  <li key={f.id} className="rounded-md border border-line p-2 text-sm">
                    <p className="flex flex-wrap items-center gap-2">
                      <Badge tone={f.resolved ? "neutral" : "warn"}>{f.kind.replace(/_/g, " ")}</Badge>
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
