import type { Candidate, CandidateAnimeInfo, CandidateRef, CandidateSearch, CandidateSuggestion, EpisodeRef, Evidence } from "../../api/types";
import { anidbAnimeUrl, anidbEpisodeUrl, anidbFileUrl } from "../../lib/anidb";
import { basename, cx, episodeText, num } from "../../lib/format";
import { originName, viaText } from "../../lib/identification";
import { Cover } from "../../ui/Cover";
import { ExternalLink } from "../../ui/ExternalLink";
import { Badge, Button, Skeleton, StateBadge } from "../../ui/primitives";
import { evidenceName, sameRefs, splitProvenance } from "../why";

/** How many episodes of one candidate are described; the rest are counted. */
const MAX_DESCRIBED = 3;

const SUGGESTED: Record<CandidateSuggestion["reason"], string> = {
  episode_title: "The file name holds this episode's title.",
  same_number: "The number in the file name, in this anime.",
  only_episode: "This anime has one episode.",
};

const refKey = (r: EpisodeRef) => `${r.aid}:${r.kind}:${r.number}`;

/** "TV · 2014 · 12 episodes" */
function animeFacts(a: CandidateAnimeInfo | undefined): string {
  if (!a) return "";
  const year = a.year || a.start_date?.slice(0, 4);
  const n = a.episode_count;
  return [a.type, year ? String(year) : "", n ? `${num(n)} episode${n === 1 ? "" : "s"}` : ""].filter(Boolean).join(" · ");
}

/** One episode: what it is called, when it aired, and its page at AniDB. */
function EpisodeLine({ info }: { info: CandidateRef | undefined }) {
  return (
    <li className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted" data-testid="candidate-episode">
      {info?.title ? <span className="font-medium text-fg wrap-anywhere">{info.title}</span> : <span className="text-faint">No title stored for {info ? `episode ${info.label}` : "this episode"}</span>}
      {info?.air_date ? <span className="tnum">aired {info.air_date}</span> : null}
      {info?.length_minutes ? <span className="tnum">{info.length_minutes} min</span> : null}
      {info?.anidb_eid ? <ExternalLink href={anidbEpisodeUrl(info.anidb_eid)}>Episode on AniDB</ExternalLink> : null}
      {info?.title_in_name ? (
        <Badge tone="ok" help="The file's name holds this episode's title.">
          title in the file name
        </Badge>
      ) : null}
      {info?.in_library ? (
        <Badge tone="warn" help="Another file is already identified as this episode.">
          already in the library
        </Badge>
      ) : null}
    </li>
  );
}

/** The poster, the anime and the episodes of a candidate or a suggestion. */
function EpisodeSet({ refs, titles, help }: { refs: EpisodeRef[]; titles: Map<number, string>; help: CandidateSearch | undefined }) {
  const aids = [...new Set(refs.map((r) => r.aid))];
  const anime = new Map((help?.anime ?? []).map((a) => [a.aid, a]));
  const infos = new Map((help?.refs ?? []).map((r) => [refKey(r), r]));
  const name = (aid: number) => anime.get(aid)?.title || titles.get(aid) || `AniDB ${aid}`;
  const first = aids[0];
  return (
    <>
      {first !== undefined ? (
        <div className="w-12 shrink-0">
          <Cover aid={first} id={first} title={name(first)} src={anime.get(first)?.poster_url} />
        </div>
      ) : null}
      <div className="min-w-0 flex-1">
        <p className="font-semibold wrap-anywhere">
          {aids.map(name).join(" + ")}
          <span className="ml-2 tnum text-accent">
            {refs.length === 1 ? "episode " : "episodes "}
            {episodeText(refs)}
          </span>
        </p>
        <ul className="flex flex-col text-xs text-faint tnum">
          {aids.map((aid) => (
            <li key={aid} className="flex flex-wrap items-center gap-x-2">
              {animeFacts(anime.get(aid)) ? <span>{animeFacts(anime.get(aid))}</span> : null}
              <ExternalLink href={anidbAnimeUrl(aid)}>AniDB {aid}</ExternalLink>
            </li>
          ))}
        </ul>
        {help ? (
          <ul className="mt-1.5 flex flex-col gap-1">
            {refs.slice(0, MAX_DESCRIBED).map((r) => (
              <EpisodeLine key={refKey(r)} info={infos.get(refKey(r))} />
            ))}
            {refs.length > MAX_DESCRIBED ? <li className="text-xs text-faint">and {refs.length - MAX_DESCRIBED} more</li> : null}
          </ul>
        ) : null}
      </div>
    </>
  );
}

function supporting(evidence: Evidence[], c: Candidate): { e: Evidence; via: string; confidence: string | undefined }[] {
  const out: { e: Evidence; via: string; confidence: string | undefined }[] = [];
  for (const e of evidence) {
    const r = e.readings.find((x) => sameRefs(x.refs, c.refs));
    if (r) out.push({ e, via: r.via, confidence: r.mapping_confidence });
  }
  return out;
}

export function CandidateCard({
  index,
  candidate,
  titles,
  help,
  evidence,
  disabled,
  onConfirm,
}: {
  index: number;
  candidate: Candidate;
  titles: Map<number, string>;
  help: CandidateSearch | undefined;
  evidence: Evidence[] | undefined;
  disabled: boolean;
  onConfirm: () => void;
}) {
  const rows = evidence ? supporting(evidence, candidate) : undefined;
  return (
    <li className="flex min-w-0 flex-col rounded-lg border border-line bg-surface" data-testid="candidate">
      <div className="flex items-start gap-3 border-b border-line p-3">
        <kbd className="mt-0.5">{index + 1}</kbd>
        <EpisodeSet refs={candidate.refs} titles={titles} help={help} />
        <Button size="sm" variant="primary" disabled={disabled} onClick={onConfirm} aria-label={`Confirm candidate ${index + 1}: ${candidate.label}`}>
          Confirm
        </Button>
      </div>
      <div className="p-3">
        <p className="mb-1.5 text-xs font-medium text-muted">Supported by</p>
        {rows === undefined ? (
          <Skeleton className="h-10" />
        ) : rows.length === 0 ? (
          <p className="text-xs text-faint">{candidate.via.map((v) => viaText(v.replace(/:/g, " "))).join(" · ")}</p>
        ) : (
          <ul className="flex flex-col gap-2">
            {rows.map(({ e, via, confidence }) => {
              const [origin, path] = splitProvenance(e.provenance);
              const fid = e.kind === "anidb_file" ? Number(e.detail?.fid) : 0;
              return (
                <li key={e.id} className="text-xs">
                  <p className="flex flex-wrap items-center gap-1.5">
                    <span className="font-medium text-fg">{evidenceName(e.kind)}</span>
                    {origin ? <Badge>{originName(origin)}</Badge> : null}
                    {confidence ? <StateBadge value={confidence} /> : null}
                    <span className="text-faint">by {viaText(via)}</span>
                    {fid > 0 ? <ExternalLink href={anidbFileUrl(fid)}>File on AniDB</ExternalLink> : null}
                  </p>
                  <p className="mt-0.5 font-mono text-muted wrap-anywhere">{basename(path)}</p>
                </li>
              );
            })}
          </ul>
        )}
      </div>
    </li>
  );
}

/** Episodes no evidence names that the file could still be: offered, never counted as evidence. */
export function Suggestions({ help, titles, disabled, onConfirm }: { help: CandidateSearch; titles: Map<number, string>; disabled: boolean; onConfirm: (s: CandidateSuggestion) => void }) {
  if (help.suggestions.length === 0) return null;
  return (
    <div data-testid="review-suggestions">
      <h3 className="text-sm font-semibold">Other possibilities</h3>
      <p className="mb-2 text-xs text-faint">From the same franchise. Nothing but the file&apos;s name points at these.</p>
      <ul className={cx("grid gap-3", help.suggestions.length > 1 && "xl:grid-cols-2")} aria-label="Other possibilities">
        {help.suggestions.map((s) => (
          <li key={s.label} className="flex min-w-0 items-start gap-3 rounded-lg border border-dashed border-line-strong p-3" data-testid="suggestion">
            <EpisodeSet refs={s.refs} titles={titles} help={help} />
            <div className="flex w-28 shrink-0 flex-col items-end gap-1.5">
              <Button size="sm" disabled={disabled} onClick={() => onConfirm(s)} aria-label={`Confirm other possibility: ${s.label}`}>
                Confirm
              </Button>
              <p className="text-right text-2xs text-faint">{SUGGESTED[s.reason]}</p>
            </div>
          </li>
        ))}
      </ul>
    </div>
  );
}
