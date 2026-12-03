import type { ArrDecision, Attr, Contribution, Decision, Provenance, Rejection, ReleaseAttrs } from "../../api/types";
import { cx, humanize, num } from "../../lib/format";
import { GLOSSARY } from "../../lib/glossary";
import { reasonInfo } from "../../lib/reasons";
import { Badge, type Tone } from "../../ui/primitives";

const PROVENANCE_TONE: Record<string, Tone> = { confirmed: "ok", declared: "info", parsed: "accent", inferred: "warn" };
const PROVENANCE_HELP: Record<string, string> = {
  confirmed: "Measured from the content or matched by content hash. Kura reads no content, so this is never set today.",
  declared: "Stated by a structured indexer field or a catalogue for this release.",
  parsed: "Read from the release name.",
  inferred: "Derived by a rule. An inferred value never satisfies a requirement.",
  unknown: "Nothing states this. An unknown value never satisfies a requirement.",
};

/** Where an attribute value came from. An empty provenance is shown as "unknown". */
export function ProvenanceBadge({ value }: { value: Provenance | undefined }) {
  const name = value || "unknown";
  return (
    <Badge tone={PROVENANCE_TONE[name] ?? "neutral"} help={PROVENANCE_HELP[name]} className={name === "unknown" ? "border-dashed" : undefined}>
      {name}
    </Badge>
  );
}

/** A value is known only when it has a provenance: Go writes the zero value for the rest. */
export function attrText(a: Attr | undefined): string | null {
  if (!a || !a.provenance) return null;
  const v = a.value;
  if (Array.isArray(v)) return v.length > 0 ? v.join(", ") : "none";
  if (typeof v === "boolean") return v ? "yes" : "no";
  if (v === null || v === "") return null;
  return String(v);
}

const ATTR_ORDER = [
  "group",
  "source",
  "processing",
  "remux",
  "resolution",
  "video_codec",
  "bit_depth",
  "hdr",
  "audio_codec",
  "audio_channels",
  "audio_languages",
  "dual_audio",
  "dub_only",
  "subtitle_languages",
  "subtitle_format",
  "signs_only",
  "version",
  "batch",
  "complete",
  "uncensored",
];

const ATTR_NAMES: Record<string, string> = { hdr: "HDR" };

/** Every typed attribute of a release with its provenance, known values first in a fixed order. */
export function AttrTable({ attrs }: { attrs: ReleaseAttrs }) {
  const names = [...ATTR_ORDER.filter((n) => n in attrs), ...Object.keys(attrs).filter((n) => !ATTR_ORDER.includes(n)).sort()];
  return (
    <table className="rtable" data-testid="attr-table">
      <thead>
        <tr>
          <th>Attribute</th>
          <th>Value</th>
          <th>Provenance</th>
          <th>From</th>
        </tr>
      </thead>
      <tbody>
        {names.map((name) => {
          const a = attrs[name];
          const text = attrText(a);
          return (
            <tr key={name} data-attr={name} data-provenance={a?.provenance || "unknown"}>
              <td data-label="Attribute" className="font-medium">
                {ATTR_NAMES[name] ?? humanize(name)}
              </td>
              <td data-label="Value" className={cx("wrap-anywhere", text === null && "text-faint")}>
                {text ?? "unknown"}
              </td>
              <td data-label="Provenance">
                <div>
                  <ProvenanceBadge value={a?.provenance} />
                </div>
              </td>
              <td data-label="From" className="text-xs text-muted">
                {a?.source || "–"}
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

export function RejectionList({ rejections }: { rejections: Rejection[] }) {
  return (
    <ul className="flex flex-col gap-1.5" aria-label="Rejections" data-testid="rejections">
      {rejections.map((r, i) => (
        <li key={`${r.code}:${i}`} data-code={r.code} className="flex flex-wrap items-center gap-x-2 gap-y-1 text-sm">
          <Badge tone="danger" help={<>{reasonInfo(r.code, "rejection").text}<span className="mt-1 block font-mono text-2xs text-faint">{r.code}</span></>}>
            {reasonInfo(r.code, "rejection").label}
          </Badge>
          <span className="min-w-0 wrap-anywhere">{r.detail}</span>
          {r.attr ? (
            <span className="flex items-center gap-1 text-xs text-faint">
              {humanize(r.attr)} <ProvenanceBadge value={r.provenance} />
            </span>
          ) : null}
        </li>
      ))}
    </ul>
  );
}

/** "group_tier:bd:1" → "Group tier · bd · 1". */
export function ruleText(rule: string): string {
  const [name, ...rest] = rule.split(":");
  return [humanize(name ?? rule), ...rest].join(" · ");
}

function signed(n: number): string {
  return n > 0 ? `+${num(n)}` : num(n);
}

/** The score, one row per rule that added or removed points, and the sum. */
export function ScoreBreakdown({ contributions, score }: { contributions: Contribution[]; score: number }) {
  if (contributions.length === 0) return <p className="text-sm text-muted">No rule gave this release any points. Score {num(score)}.</p>;
  return (
    <table className="rtable" data-testid="score-breakdown">
      <thead>
        <tr>
          <th>Rule</th>
          <th>Band</th>
          <th>Attribute</th>
          <th className="num">Points</th>
        </tr>
      </thead>
      <tbody>
        {contributions.map((c, i) => (
          <tr key={`${c.rule}:${i}`} data-rule={c.rule}>
            <td data-label="Rule" className="font-medium">
              <div className="min-w-0">
                {ruleText(c.rule)}
                {c.note ? <span className="block text-xs font-normal text-muted wrap-anywhere">{c.note}</span> : null}
              </div>
            </td>
            <td data-label="Band" className="text-muted">
              {c.band}
            </td>
            <td data-label="Attribute">
              {c.attr ? (
                <span className="flex flex-wrap items-center gap-1.5">
                  {humanize(c.attr)} <ProvenanceBadge value={c.provenance} />
                </span>
              ) : (
                <span className="text-faint">–</span>
              )}
            </td>
            <td data-label="Points" className={cx("num font-medium", c.points < 0 && "text-danger")}>
              {signed(c.points)}
            </td>
          </tr>
        ))}
        <tr>
          <td data-label="" colSpan={3} className="font-semibold max-[719px]:hidden">
            Score
          </td>
          <td data-label="Score" className="num font-semibold" data-testid="score-total">
            {num(score)}
          </td>
        </tr>
      </tbody>
    </table>
  );
}

/** The Sonarr side of a decision: the quality the release maps to, and the custom formats that match with their scores. */
export function ArrFormats({ arr }: { arr: ArrDecision }) {
  const formats = arr.formats ?? [];
  return (
    <div className="flex flex-col gap-1.5 text-sm" data-testid="arr-decision">
      <p className="flex flex-wrap items-center gap-2">
        <Badge tone={arr.quality_allowed ? "info" : "danger"}>{arr.quality || "Unknown"}</Badge>
        {arr.quality_item && arr.quality_item !== arr.quality ? <span className="text-xs text-muted">in {arr.quality_item}</span> : null}
        <span data-testid="arr-format-score">
          Format score <strong className="tnum">{num(arr.format_score)}</strong>
        </span>
        <span className="text-xs text-muted">
          minimum {num(arr.min_format_score)} · cutoff {num(arr.cutoff_format_score)}
        </span>
      </p>
      {formats.length === 0 ? (
        <p className="text-xs text-muted">No custom format matches.</p>
      ) : (
        <ul className="flex flex-wrap gap-1.5" aria-label="Matching custom formats">
          {formats.map((f) => (
            <li key={f.name}>
              <Badge tone={f.score < 0 ? "danger" : "neutral"} title={f.via === "seadex_mark" ? "Added for Kura's SeaDex mark, which comes from the info hash." : undefined}>
                {f.name} {signed(f.score)}
              </Badge>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

/** Accepted or rejected, the rejections with their codes, and the score by contribution. */
export function DecisionView({ decision }: { decision: Decision }) {
  const rejections = decision.rejections ?? [];
  return (
    <div className="flex flex-col gap-3" data-testid="decision">
      <p className="flex flex-wrap items-center gap-2 text-sm">
        <Badge tone={decision.accepted ? "ok" : "danger"}>{decision.accepted ? "accepted" : "rejected"}</Badge>
        <Badge tone={decision.meets_cutoff ? "ok" : "neutral"} help={GLOSSARY.cutoff}>
          {decision.meets_cutoff ? "meets the cutoff" : "below the cutoff"}
        </Badge>
        {!decision.accepted ? <span className="text-xs text-muted">The score is computed for a rejected release too.</span> : null}
      </p>
      {rejections.length > 0 ? <RejectionList rejections={rejections} /> : null}
      {decision.arr ? <ArrFormats arr={decision.arr} /> : null}
      <ScoreBreakdown contributions={decision.contributions ?? []} score={decision.score} />
    </div>
  );
}
