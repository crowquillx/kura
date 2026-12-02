import { Link } from "@tanstack/react-router";
import { Fragment, useMemo, useState } from "react";
import type { CandidateFlag, OwnedElsewhere, OwnedPolicy, SearchCandidate } from "../../api/types";
import { age, bytes, cx, dateTime, episodeText, num, percent } from "../../lib/format";
import { Dialog } from "../../ui/Dialog";
import { IconChevronDown, IconChevronUp, IconDownload } from "../../ui/icons";
import { Badge, Button, Checkbox, StateBadge, type Tone } from "../../ui/primitives";
import { ownedPath, ownedSentence, policyText } from "../ownership";
import { attrText, DecisionView } from "../quality/decision";

const FLAG: Partial<Record<CandidateFlag, { text: string; tone: Tone; title: string }>> = {
  seadex_best: { text: "SeaDex best", tone: "ok", title: "SeaDex's best pick for this anime" },
  seadex_alt: { text: "SeaDex alt", tone: "info", title: "A SeaDex alternative pick" },
  blocklisted: { text: "blocklisted", tone: "danger", title: "This release is on the blocklist" },
  in_library: { text: "in library", tone: "neutral", title: "The library has this release, or it is on its way" },
  low_confidence: { text: "low confidence", tone: "warn", title: "Which episodes it holds is a guess below the confidence Kura grabs at by itself" },
  likely_other_work: {
    text: "other work?",
    tone: "warn",
    title: "Probably another work of the same name, or a web batch nothing vouches for. Kura does not grab it by itself",
  },
  no_payload: { text: "no download", tone: "warn", title: "The indexer gave no magnet, hash or download address" },
  owned_elsewhere: { text: "owned elsewhere", tone: "info", title: "A reference library already holds this anime, itself or through its franchise" },
  chosen: { text: "plan's choice", tone: "accent", title: "The release an automatic search would take" },
};

/** The flags shown as badges beside the title. `off_target` and `coverage_assumed` are shown with the coverage. */
export function FlagBadges({ flags }: { flags: readonly CandidateFlag[] }) {
  return (
    <>
      {flags.map((f) => {
        const d = FLAG[f];
        return d ? (
          <span key={f} data-flag={f} className="inline-flex">
            <Badge tone={d.tone} title={d.title}>
              {d.text}
            </Badge>
          </span>
        ) : null;
      })}
    </>
  );
}

export function isOffTarget(c: SearchCandidate): boolean {
  return c.resolution.off_target || (c.flags ?? []).includes("off_target");
}

/** Why a release cannot be grabbed at all, or null. The server refuses these whatever a person says. */
export function grabBlocker(c: SearchCandidate): string | null {
  const flags = c.flags ?? [];
  if (flags.includes("in_library")) return "The library has this release, or it is on its way.";
  if (flags.includes("no_payload")) return "The indexer gave nothing to download it with.";
  if ((c.coverage ?? []).length === 0) return "It resolves to no episode.";
  return null;
}

/** A reference library already holds the anime this release is for, itself or through its franchise. */
export function isOwnedElsewhere(c: SearchCandidate): boolean {
  return c.owned_elsewhere === true || (c.flags ?? []).includes("owned_elsewhere");
}

/**
 * Whether grabbing needs the explicit ownership override. The server refuses
 * the grab without it while the policy is `refuse`; under `warn` the same
 * question is asked, because the grab is recorded as a conflict. An unknown
 * policy is treated as `refuse`.
 */
export function needsOwnedOverride(c: SearchCandidate, policy: OwnedPolicy | undefined): boolean {
  return isOwnedElsewhere(c) && policy !== "allow";
}

/** A grab needs a second look when the profile rejected the release, it is for another anime, or the anime is owned elsewhere. */
export function needsConfirmation(c: SearchCandidate, policy?: OwnedPolicy): boolean {
  return !c.decision.accepted || isOffTarget(c) || needsOwnedOverride(c, policy);
}

export interface GrabOptions {
  /** The person confirmed the grab of an anime a reference library holds: sent as `override_owned_elsewhere`. */
  overrideOwnedElsewhere: boolean;
}

/** The indexer's date, or null: Go writes year 1 when it has none. */
export function publishedAt(c: SearchCandidate): string | null {
  if (!c.published_at) return null;
  const t = new Date(c.published_at).getTime();
  return Number.isNaN(t) || t < 86_400_000 ? null : c.published_at;
}

const SORTS = {
  title: (c: SearchCandidate) => c.title.toLowerCase(),
  group: (c: SearchCandidate) => (attrText(c.attrs.group) ?? "").toLowerCase(),
  size: (c: SearchCandidate) => c.size,
  seeders: (c: SearchCandidate) => c.seeders ?? -1,
  age: (c: SearchCandidate) => {
    const p = publishedAt(c);
    return p ? -new Date(p).getTime() : Number.MAX_SAFE_INTEGER;
  },
  indexer: (c: SearchCandidate) => c.indexer.toLowerCase(),
  score: (c: SearchCandidate) => c.decision.score,
} as const;
export type SortKey = keyof typeof SORTS;
type Sort = { key: SortKey; dir: "asc" | "desc" } | null;

/** Numbers start with the largest first; text starts with A. */
const FIRST_DIR: Record<SortKey, "asc" | "desc"> = { title: "asc", group: "asc", size: "desc", seeders: "desc", age: "asc", indexer: "asc", score: "desc" };

export function sortCandidates(list: readonly SearchCandidate[], sort: Sort): SearchCandidate[] {
  if (!sort) return [...list];
  const get = SORTS[sort.key];
  const sign = sort.dir === "asc" ? 1 : -1;
  return [...list].sort((a, b) => {
    const x = get(a);
    const y = get(b);
    return (x < y ? -1 : x > y ? 1 : 0) * sign;
  });
}

function SortButton({ k, label, sort, onSort }: { k: SortKey; label: string; sort: Sort; onSort: (k: SortKey) => void }) {
  const active = sort?.key === k;
  return (
    <button type="button" onClick={() => onSort(k)} className={cx("inline-flex items-center gap-1 rounded-sm hover:text-fg", active && "text-fg")} title={`Sort by ${label.toLowerCase()}`}>
      {label}
      {active ? sort.dir === "asc" ? <IconChevronUp size={12} /> : <IconChevronDown size={12} /> : null}
    </button>
  );
}

function ariaSort(sort: Sort, ...keys: SortKey[]): "ascending" | "descending" | "none" {
  return sort && keys.includes(sort.key) ? (sort.dir === "asc" ? "ascending" : "descending") : "none";
}

function SortHeader({ k, label, sort, onSort, className }: { k: SortKey; label: string; sort: Sort; onSort: (k: SortKey) => void; className?: string }) {
  return (
    <th aria-sort={ariaSort(sort, k)} className={className}>
      <SortButton k={k} label={label} sort={sort} onSort={onSort} />
    </th>
  );
}

export interface SearchTableProps {
  candidates: SearchCandidate[];
  /** Called once a person asked for the release, after the confirmation where one is needed. */
  onGrab: (c: SearchCandidate, options: GrabOptions) => void;
  /** The setting `acquire.owned_elsewhere`, as the search answered it. */
  ownedPolicy?: OwnedPolicy | undefined;
  /** Where the searched anime already lives, for the confirmation's text. */
  owned?: OwnedElsewhere | null | undefined;
  /** The key of the grab under way. */
  grabbing?: string | undefined;
  /** Candidate key → the acquisition a grab created. */
  grabbed?: Record<string, number>;
}

/** The candidates of an interactive search: sortable, each with its flags, coverage, verdict and score. */
export function SearchTable({ candidates, onGrab, grabbing, grabbed = {}, ownedPolicy, owned }: SearchTableProps) {
  const [sort, setSort] = useState<Sort>(null);
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set());
  const [confirming, setConfirming] = useState<SearchCandidate | null>(null);
  const [override, setOverride] = useState(false);
  const rows = useMemo(() => sortCandidates(candidates, sort), [candidates, sort]);

  function onSort(key: SortKey) {
    setSort((s) => (s?.key !== key ? { key, dir: FIRST_DIR[key] } : s.dir === FIRST_DIR[key] ? { key, dir: s.dir === "asc" ? "desc" : "asc" } : null));
  }
  function toggle(key: string) {
    setOpen((s) => {
      const next = new Set(s);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  }
  function ask(c: SearchCandidate) {
    if (needsConfirmation(c, ownedPolicy)) {
      setOverride(false);
      setConfirming(c);
    } else onGrab(c, { overrideOwnedElsewhere: false });
  }
  const ownedAsk = confirming !== null && needsOwnedOverride(confirming, ownedPolicy);

  return (
    <>
      <table className="rtable" data-testid="search-table">
        <thead>
          <tr>
            <SortHeader k="title" label="Release" sort={sort} onSort={onSort} />
            <SortHeader k="group" label="Group" sort={sort} onSort={onSort} />
            <SortHeader k="size" label="Size" sort={sort} onSort={onSort} className="num" />
            <th className="num" aria-sort={ariaSort(sort, "seeders", "age")}>
              <SortButton k="seeders" label="Seeders" sort={sort} onSort={onSort} /> / <SortButton k="age" label="Age" sort={sort} onSort={onSort} />
            </th>
            <SortHeader k="indexer" label="Indexer" sort={sort} onSort={onSort} />
            <th>Coverage</th>
            <th>Verdict</th>
            <SortHeader k="score" label="Score" sort={sort} onSort={onSort} className="num" />
            <th>
              <span className="sr-only">Actions</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {rows.map((c) => {
            const flags = c.flags ?? [];
            const rejections = c.decision.rejections ?? [];
            const off = isOffTarget(c);
            const coverage = c.coverage ?? [];
            const blocker = grabBlocker(c);
            const isOpen = open.has(c.key);
            const when = publishedAt(c);
            const acquisition = grabbed[c.key];
            const group = attrText(c.attrs.group);
            return (
              <Fragment key={c.key}>
                <tr data-testid="candidate-row" data-key={c.key} data-off-target={off || undefined} data-accepted={c.decision.accepted}>
                  <td data-label="Release">
                    <div className="min-w-0">
                    <span className="block font-mono text-xs wrap-anywhere">{c.display_title || c.title}</span>{c.display_title ? <span className="block font-mono text-[11px] text-muted wrap-anywhere">indexer title: {c.title}</span> : null}
                    {flags.length > 0 || rejections.length > 0 ? (
                      <span className="mt-1 flex flex-wrap gap-1" data-testid="candidate-flags">
                        <FlagBadges flags={flags} />
                        {rejections.map((r, i) => (
                          <Badge key={`${r.code}:${i}`} tone="danger" title={r.detail}>
                            <code>{r.code}</code>
                          </Badge>
                        ))}
                      </span>
                    ) : null}
                    </div>
                  </td>
                  <td data-label="Group">{group ?? <span className="text-faint">–</span>}</td>
                  <td data-label="Size" className="num">
                    <div>
                      {c.size > 0 ? bytes(c.size) : "–"}
                      {(c.files ?? 0) > 1 ? <span className="block text-xs text-faint">{num(c.files)} files</span> : null}
                    </div>
                  </td>
                  <td data-label="Seeders / age" className="num">
                    <div>
                      {c.protocol === "usenet" ? <span className="text-faint">usenet</span> : c.seeders === undefined ? "–" : num(c.seeders)}
                      <span className="block text-xs text-faint" title={when ? dateTime(when) : undefined}>
                        {when ? age(when) : "age unknown"}
                      </span>
                    </div>
                  </td>
                  <td data-label="Indexer">{c.indexer || "–"}</td>
                  <td data-label="Coverage">
                    <span className="flex flex-wrap items-center gap-1.5" data-testid="candidate-coverage">
                      <span className={cx("tnum", off && "text-danger line-through decoration-danger/60")}>{coverage.length > 0 ? episodeText(coverage) : <span className="text-faint">no episode</span>}</span>
                      {off ? (
                        <Badge tone="danger" title={c.resolution.summary || "It resolves to another anime than the one searched"}>
                          off target · AniDB {c.resolution.aid}
                        </Badge>
                      ) : null}
                      {c.resolution.coverage_assumed ? (
                        <Badge tone="warn" title="The title names no episode: every regular episode is assumed">
                          assumed
                        </Badge>
                      ) : null}
                      {c.confidence > 0 && c.confidence < 1 ? <span className="text-xs text-faint tnum">{percent(c.confidence)}</span> : null}
                    </span>
                  </td>
                  <td data-label="Verdict">
                    <div className="flex flex-wrap gap-1">
                      <StateBadge value={c.verdict.action} />
                      {!c.decision.accepted ? <Badge tone="danger">rejected</Badge> : null}
                    </div>
                  </td>
                  <td data-label="Score" className="num">
                    <div>
                    <button type="button" aria-expanded={isOpen} onClick={() => toggle(c.key)} className="inline-flex items-center gap-1 rounded-sm font-medium tnum hover:text-accent" aria-label={`Score ${num(c.decision.score)}: ${isOpen ? "hide" : "show"} the breakdown of ${c.title}`}>
                      {num(c.decision.score)}
                      {isOpen ? <IconChevronUp size={12} /> : <IconChevronDown size={12} />}
                    </button>
                    </div>
                  </td>
                  <td data-label="">
                    <div className="flex justify-end">
                      {acquisition !== undefined ? (
                        <Link to="/acquisitions/$id" params={{ id: String(acquisition) }} className="text-sm text-accent underline underline-offset-2">
                          Grabbed · open
                        </Link>
                      ) : (
                        <Button size="sm" variant={c.verdict.action === "skip" ? "secondary" : "primary"} icon={<IconDownload size={14} />} disabled={blocker !== null} title={blocker ?? undefined} busy={grabbing === c.key} onClick={() => ask(c)} aria-label={`Grab ${c.title}`}>
                          Grab
                        </Button>
                      )}
                    </div>
                  </td>
                </tr>
                {isOpen ? (
                  <tr data-testid="candidate-detail">
                    <td colSpan={9} data-label="">
                      <div className="flex flex-col gap-3 py-1">
                        <p className="text-sm">
                          <span className="text-faint">Verdict: </span>
                          {c.verdict.reason || c.verdict.action}
                          {c.resolution.summary ? <span className="text-muted"> · {c.resolution.summary}</span> : null}
                        </p>
                        <DecisionView decision={c.decision} />
                        {(c.queries ?? []).length > 0 ? <p className="text-xs text-faint wrap-anywhere">Found by: {(c.queries ?? []).join(" · ")}</p> : null}
                      </div>
                    </td>
                  </tr>
                ) : null}
              </Fragment>
            );
          })}
        </tbody>
      </table>
      <Dialog
        open={confirming !== null}
        onClose={() => setConfirming(null)}
        title={confirming && isOffTarget(confirming) ? "Grab a release for another anime?" : confirming && !confirming.decision.accepted ? "Grab a rejected release?" : "Grab an anime a reference library already holds?"}
        description={ownedAsk && confirming?.decision.accepted && !isOffTarget(confirming) ? "Kura holds this back by itself. It grabs the release only if you confirm the override." : "The profile is advisory for a person. Kura grabs this release if you say so."}
        footer={
          <>
            <Button variant="ghost" onClick={() => setConfirming(null)}>
              Cancel
            </Button>
            <Button
              variant="danger"
              disabled={ownedAsk && !override}
              onClick={() => {
                if (confirming) onGrab(confirming, { overrideOwnedElsewhere: ownedAsk && override });
                setConfirming(null);
              }}
            >
              Grab anyway
            </Button>
          </>
        }
      >
        {confirming ? (
          <div className="flex flex-col gap-3" data-testid="grab-confirmation">
            <p className="font-mono text-xs wrap-anywhere">{confirming.title}</p>
            {isOffTarget(confirming) ? (
              <p role="alert" className="rounded-md border border-danger/30 bg-danger-soft p-3 text-sm">
                <strong className="text-danger">Off target.</strong> This release resolves to AniDB {confirming.resolution.aid}, not to the anime you searched. Its files will be identified as that anime.
              </p>
            ) : null}
            {ownedAsk ? (
              <div className="flex flex-col gap-2 rounded-md border border-info/30 bg-info-soft p-3 text-sm" data-testid="owned-override">
                <p>
                  <strong>Owned elsewhere.</strong> {owned ? ownedSentence(owned) : "A reference library already holds this anime, itself or through its franchise."}
                </p>
                {owned ? <p className="font-mono text-xs text-muted wrap-anywhere">{ownedPath(owned)}</p> : null}
                <p className="text-xs text-muted">
                  Policy: <strong className="text-fg">{ownedPolicy ?? "refuse"}</strong>. {policyText(ownedPolicy ?? "refuse")}
                </p>
                <Checkbox label="Grab it anyway: I want this anime in Kura's library as well" hint="This one grab only. The policy and the conflict list stay as they are." checked={override} onChange={(e) => setOverride(e.target.checked)} />
              </div>
            ) : null}
            {(confirming.decision.rejections ?? []).length > 0 ? (
              <div>
                <p className="mb-1.5 text-sm font-medium">The profile rejected it:</p>
                <ul className="flex flex-col gap-1.5">
                  {(confirming.decision.rejections ?? []).map((r, i) => (
                    <li key={`${r.code}:${i}`} className="flex flex-wrap items-center gap-2 text-sm">
                      <Badge tone="danger">
                        <code>{r.code}</code>
                      </Badge>
                      <span className="min-w-0 wrap-anywhere">{r.detail}</span>
                    </li>
                  ))}
                </ul>
              </div>
            ) : null}
          </div>
        ) : null}
      </Dialog>
    </>
  );
}
