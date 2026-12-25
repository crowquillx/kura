import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { getRouteApi } from "@tanstack/react-router";
import { type FormEvent, useState } from "react";
import { api, ApiError } from "../api/client";
import { type LookupParams, mappingConflictsQuery, mappingLookupQuery, overridesQuery, qk } from "../api/queries";
import type { LookupResult, MappingOverride, OverrideInput, Segment } from "../api/types";
import { refsText } from "../features/why";
import { dateTime, epLabel, KIND_NAMES, KIND_ORDER, num, numberError } from "../lib/format";
import type { MappingTab } from "../router";
import { Dialog } from "../ui/Dialog";
import { IconPlus, IconTrash } from "../ui/icons";
import { Pagination } from "../ui/Pagination";
import { Badge, Button, Card, Checkbox, EmptyState, ErrorState, Field, IconButton, Input, Loading, PageHeader, Select, StateBadge, Textarea } from "../ui/primitives";
import { Segmented } from "../ui/Segmented";
import { Tabs } from "../ui/Tabs";
import { toast } from "../ui/Toast";

const route = getRouteApi("/app/mapping");
const PROVIDERS = ["tvdb", "tmdb", "anilist", "mal", "imdb"] as const;
const ORDERINGS = ["aired", "absolute", "entry"] as const;

function range(a: number, b: number): string {
  if (b === 0) return `${a}–end`;
  return a === b ? String(a) : `${a}–${b}`;
}

/** One mapping segment in words: AniDB range → provider coordinates. */
export function SegmentLine({ s }: { s: Segment }) {
  const target = s.state === "absent" ? "nothing" : `${s.has_season ? `S${String(s.season).padStart(2, "0")} ` : ""}${s.ordering === "absolute" ? "absolute " : ""}${range(s.tgt_start, s.tgt_end)}`;
  return (
    <span className="text-xs tnum">
      <span className="font-medium text-fg">
        {s.kind || "all kinds"} {range(s.src_start, s.src_end)}
      </span>
      <span className="text-faint"> → </span>
      <span className="text-fg">
        {s.provider} {s.external_id} · {target}
      </span>
      {s.src_per_step !== 1 || s.tgt_per_step !== 1 ? <span className="text-faint"> · {s.src_per_step}:{s.tgt_per_step}</span> : null}
      {s.note ? <span className="text-faint"> · {s.note}</span> : null}
    </span>
  );
}

function Sources({ sources, origin }: { sources: string[] | null; origin?: string }) {
  return (
    <span className="flex flex-wrap items-center gap-1">
      {(sources ?? []).map((s) => (
        <Badge key={s}>{s}</Badge>
      ))}
      {origin && origin !== "import" ? <Badge tone="accent">{origin}</Badge> : null}
    </span>
  );
}

function LookupResults({ r }: { r: LookupResult }) {
  if (r.direction === "to_provider") {
    return (
      <div className="flex flex-col gap-3" data-testid="lookup-result">
        <p className="text-sm">
          <span className="font-semibold tnum">
            AniDB {r.anime.aid} · {r.anime.type} · episode {r.label}
          </span>{" "}
          <span className="text-faint">maps to {r.targets.length === 0 ? "no provider episode" : `${r.targets.length} provider reading${r.targets.length === 1 ? "" : "s"}`}</span>
        </p>
        {r.targets.length > 0 ? (
          <Card>
            <table className="rtable">
              <thead>
                <tr>
                  <th>Provider episode</th>
                  <th>State</th>
                  <th>Confidence</th>
                  <th>Sources</th>
                  <th>Segment used</th>
                </tr>
              </thead>
              <tbody>
                {r.targets.map((t, i) => (
                  <tr key={i}>
                    <td data-label="Provider episode" className="tnum">
                      {(t.episodes ?? []).length === 0 ? (
                        <span className="text-faint">none</span>
                      ) : (
                        (t.episodes ?? []).map((e, j) => (
                          <span key={j} className="block">
                            <span className="font-medium">{e.provider}</span> {e.external_id} ·{" "}
                            {e.ordering === "absolute" ? `absolute ${e.number}` : e.ordering === "entry" ? `entry ${e.number}` : `S${String(e.season).padStart(2, "0")}E${String(e.number).padStart(2, "0")}`}
                          </span>
                        ))
                      )}
                      <span className="text-xs text-faint">{t.ordering} order</span>
                    </td>
                    <td data-label="State">
                      <StateBadge value={t.state} />
                    </td>
                    <td data-label="Confidence">
                      <StateBadge value={t.confidence} />
                    </td>
                    <td data-label="Sources">
                      <Sources sources={t.sources} origin={t.origin} />
                    </td>
                    <td data-label="Segment used">
                      <SegmentLine s={t.segment} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </Card>
        ) : null}
        <p className="text-xs text-faint">Dataset index {r.dataset_version}</p>
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-3" data-testid="lookup-result">
      <p className="text-sm">
        <span className="font-semibold">
          {Object.entries(r.coordinate)
            .map(([k, v]) => `${k.replace(/_/g, " ")} ${v}`)
            .join(" · ")}
        </span>{" "}
        <span className="text-faint">
          is {r.matches.length === 0 ? "no AniDB episode" : `${r.matches.length} AniDB reading${r.matches.length === 1 ? "" : "s"}`}
          {r.anime && r.anime.length > 0 ? ` · the ID belongs to aid ${r.anime.join(", ")}` : ""}
        </span>
      </p>
      {r.matches.length > 0 ? (
        <Card>
          <table className="rtable">
            <thead>
              <tr>
                <th>AniDB episode</th>
                <th>State</th>
                <th>Confidence</th>
                <th>Sources</th>
                <th>Segment used</th>
              </tr>
            </thead>
            <tbody>
              {r.matches.map((m, i) => (
                <tr key={i}>
                  <td data-label="AniDB episode" className="font-medium tnum">
                    {refsText(m.refs ?? []) || <span className="text-faint">none</span>}
                    {m.part_count > 1 ? (
                      <span className="block text-xs font-normal text-faint">
                        part {m.part_index} of {m.part_count}
                      </span>
                    ) : null}
                  </td>
                  <td data-label="State">
                    <StateBadge value={m.state} />
                  </td>
                  <td data-label="Confidence">
                    <StateBadge value={m.confidence} />
                  </td>
                  <td data-label="Sources">
                    <Sources sources={m.sources} origin={m.origin} />
                  </td>
                  <td data-label="Segment used">
                    <SegmentLine s={m.segment} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </Card>
      ) : null}
      <p className="text-xs text-faint">Dataset index {r.dataset_version}</p>
    </div>
  );
}

function Options({ values, names }: { values: readonly string[]; names?: Record<string, string> }) {
  return values.map((v) => (
    <option key={v} value={v}>
      {names ? names[v] : v}
    </option>
  ));
}

function Lookup() {
  const [direction, setDirection] = useState<"to" | "from">("to");
  const [f, setF] = useState({ aid: "", kind: "R", number: "1", narrow: "", provider: "tvdb", ordering: "", external_id: "", season: "1", epnum: "1", absolute: "" });
  const [params, setParams] = useState<LookupParams | null>(null);
  const q = useQuery(mappingLookupQuery(params));
  const set = (k: keyof typeof f) => (e: { target: { value: string } }) => setF({ ...f, [k]: e.target.value });
  const fields = q.error instanceof ApiError ? q.error.fields : {};

  function submit(e: FormEvent) {
    e.preventDefault();
    if (direction === "to") {
      setParams({ aid: f.aid, kind: f.kind, number: f.number, provider: f.narrow || undefined, ordering: f.ordering || undefined });
    } else if (f.absolute.trim() !== "") {
      setParams({ provider: f.provider, external_id: f.external_id.trim(), absolute: f.absolute });
    } else {
      setParams({ provider: f.provider, external_id: f.external_id.trim(), season: f.season, number: f.epnum });
    }
  }

  return (
    <div className="flex flex-col gap-4">
      <Card className="p-4">
        <Segmented
          label="Direction"
          items={[
            ["to", "AniDB → provider"],
            ["from", "Provider → AniDB"],
          ]}
          value={direction}
          onChange={(v) => {
            setDirection(v);
            setParams(null);
          }}
        />
        <form onSubmit={submit} className="flex flex-col gap-3" aria-label="Mapping lookup">
          {direction === "to" ? (
            <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-5">
              <Field label="AniDB anime ID" error={fields.aid}>
                {(a) => <Input {...a} value={f.aid} onChange={set("aid")} inputMode="numeric" required placeholder="239" />}
              </Field>
              <Field label="Kind" error={fields.kind}>
                {(a) => (
                  <Select {...a} value={f.kind} onChange={set("kind")}>
                    <Options values={KIND_ORDER} names={KIND_NAMES} />
                  </Select>
                )}
              </Field>
              <Field label="Episode number" error={fields.number}>
                {(a) => <Input {...a} value={f.number} onChange={set("number")} inputMode="numeric" required />}
              </Field>
              <Field label="Provider" hint="Narrows the answer.">
                {(a) => (
                  <Select {...a} value={f.narrow} onChange={set("narrow")}>
                    <option value="">Any</option>
                    <Options values={PROVIDERS} />
                  </Select>
                )}
              </Field>
              <Field label="Ordering" error={fields.ordering}>
                {(a) => (
                  <Select {...a} value={f.ordering} onChange={set("ordering")}>
                    <option value="">Any</option>
                    <Options values={ORDERINGS} />
                  </Select>
                )}
              </Field>
            </div>
          ) : (
            <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-5">
              <Field label="Provider" error={fields.provider}>
                {(a) => (
                  <Select {...a} value={f.provider} onChange={set("provider")}>
                    <Options values={PROVIDERS} />
                  </Select>
                )}
              </Field>
              <Field label="Provider ID" error={fields.external_id}>
                {(a) => <Input {...a} value={f.external_id} onChange={set("external_id")} required placeholder="78857" />}
              </Field>
              <Field label="Season" error={fields.season}>
                {(a) => <Input {...a} value={f.season} onChange={set("season")} inputMode="numeric" disabled={f.absolute.trim() !== ""} />}
              </Field>
              <Field label="Episode" error={fields.number}>
                {(a) => <Input {...a} value={f.epnum} onChange={set("epnum")} inputMode="numeric" disabled={f.absolute.trim() !== ""} />}
              </Field>
              <Field label="or absolute number" error={fields.absolute}>
                {(a) => <Input {...a} value={f.absolute} onChange={set("absolute")} inputMode="numeric" />}
              </Field>
            </div>
          )}
          <div>
            <Button type="submit" variant="primary" busy={q.isFetching}>
              Look up
            </Button>
          </div>
        </form>
      </Card>
      {params === null ? null : q.isPending ? <Loading label="Resolving" /> : q.isError ? Object.keys(fields).length > 0 ? null : <ErrorState error={q.error} title="The lookup failed" /> : <LookupResults r={q.data} />}
    </div>
  );
}

const CONFLICTS_PAGE = 50;

function Conflicts({ aid }: { aid: number | undefined }) {
  const navigate = route.useNavigate();
  const [text, setText] = useState(aid ? String(aid) : "");
  const [offset, setOffset] = useState(0);
  const q = useQuery(mappingConflictsQuery(aid, CONFLICTS_PAGE, offset));
  const wanted = text.trim();
  const wrong = wanted !== "" && !/^[1-9]\d*$/.test(wanted);
  function submit(e: FormEvent) {
    e.preventDefault();
    setOffset(0);
    void navigate({ search: (prev) => ({ ...prev, aid: wanted === "" ? undefined : Number(wanted) }) });
  }
  return (
    <div className="flex flex-col gap-3">
      <form onSubmit={submit} className="flex flex-wrap items-end gap-2" aria-label="Filter conflicts">
        <Field label="AniDB anime ID" className="w-40" error={wrong ? "A positive whole number." : undefined}>
          {(a) => <Input {...a} value={text} onChange={(e) => setText(e.target.value)} inputMode="numeric" placeholder="all anime" />}
        </Field>
        <Button type="submit" disabled={wrong}>
          Filter
        </Button>
        {q.data ? <span className="pb-2 text-sm text-muted tnum">{num(q.data.total)} conflicts</span> : null}
      </form>
      <p className="text-xs text-faint">Ranges on which the datasets disagree. Animap outranks Anime-Lists, except on TMDB TV episodes and absolute numbering, which Animap does not have; an override outranks both.</p>
      {q.isPending ? (
        <Loading />
      ) : q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      ) : q.data.items.length === 0 ? (
        <Card>
          <EmptyState title="No conflicts">{aid ? "The datasets agree on this anime." : "The datasets agree everywhere."}</EmptyState>
        </Card>
      ) : (
        <Card>
          <table className="rtable" data-testid="conflicts-table">
            <thead>
              <tr>
                <th className="num">AniDB</th>
                <th>Episodes</th>
                <th>Provider</th>
                <th>Used</th>
                <th>Overruled</th>
              </tr>
            </thead>
            <tbody>
              {q.data.items.map((c, i) => (
                <tr key={i}>
                  <td data-label="AniDB" className="num">
                    {c.aid}
                  </td>
                  <td data-label="Episodes" className="tnum">
                    {c.kind} {range(c.src_start, c.src_end)}
                  </td>
                  <td data-label="Provider">{c.provider}</td>
                  <td data-label="Used">
                    <span className="mb-1 flex flex-wrap items-center gap-1">
                      <StateBadge value={c.winner.state} />
                      <Badge>{c.winner.source ?? "?"}</Badge>
                    </span>
                    <SegmentLine s={c.winner} />
                  </td>
                  <td data-label="Overruled">
                    <span className="mb-1 flex flex-wrap items-center gap-1">
                      <StateBadge value={c.loser.state} />
                      <Badge>{c.loser.source ?? "?"}</Badge>
                    </span>
                    <SegmentLine s={c.loser} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </Card>
      )}
      {q.data ? <Pagination total={q.data.total} limit={CONFLICTS_PAGE} offset={offset} onChange={setOffset} label="Conflict pages" /> : null}
    </div>
  );
}

const OBJECT_NAMES: Record<string, string> = { series: "Series", movie: "Movie", anime: "Anime entry" };

/** The object a provider's IDs usually name. */
function objectOf(provider: string): string {
  return provider === "tvdb" || provider === "tmdb" ? "series" : provider === "imdb" ? "movie" : "anime";
}

interface SegmentDraft {
  kind: string;
  obj_kind: string;
  external_id: string;
  ordering: string;
  season: string;
  src_start: string;
  src_end: string;
  tgt_start: string;
  tgt_end: string;
  /** What the form does not show and must not lose. */
  kept?: Pick<Segment, "state" | "src_per_step" | "tgt_per_step" | "note" | "provider_episode_ids">;
}

/** Changing one of these points at other provider episodes, so stored episode IDs no longer hold. */
const TARGET_FIELDS = ["obj_kind", "external_id", "ordering", "season", "tgt_start"] as const;

function withoutEpisodeIDs(s: SegmentDraft): SegmentDraft {
  return s.kept ? { ...s, kept: { ...s.kept, provider_episode_ids: undefined } } : s;
}

/** A film or an entry is addressed as a whole; a series by season and episode. */
function objectChange(obj_kind: string): Pick<SegmentDraft, "obj_kind" | "ordering"> {
  return { obj_kind, ordering: obj_kind === "series" ? "aired" : "entry" };
}

const emptySegment = { external_id: "", season: "1", src_start: "1", src_end: "0", tgt_start: "1", tgt_end: "0" };

function draftOf(s: Segment): SegmentDraft {
  return {
    kind: s.kind,
    obj_kind: s.obj_kind || objectOf(s.provider),
    external_id: s.external_id,
    ordering: s.ordering || "aired",
    season: s.ordering === "aired" && !s.has_season ? "" : String(s.season),
    src_start: String(s.src_start),
    src_end: String(s.src_end),
    tgt_start: String(s.tgt_start),
    tgt_end: String(s.tgt_end),
    kept: { state: s.state, src_per_step: s.src_per_step, tgt_per_step: s.tgt_per_step, note: s.note, provider_episode_ids: s.provider_episode_ids },
  };
}

function newSegment(provider: string, kind: string): SegmentDraft {
  return { ...emptySegment, kind: kind || "R", ...objectChange(objectOf(provider)) };
}

/** Creates an override, or with `override` changes one: every field, and whether it is in force. */
export function OverrideForm({ override, onDone }: { override?: MappingOverride | undefined; onDone: () => void }) {
  const client = useQueryClient();
  const [action, setAction] = useState<OverrideInput["action"]>(override?.action ?? "replace");
  const [aid, setAid] = useState(override ? String(override.aid) : "");
  const [kind, setKind] = useState(override ? override.kind : "R");
  const [provider, setProvider] = useState<OverrideInput["provider"]>((override?.provider as OverrideInput["provider"] | undefined) ?? "tvdb");
  const [srcStart, setSrcStart] = useState(override ? String(override.src_start) : "1");
  const [srcEnd, setSrcEnd] = useState(override ? String(override.src_end) : "0");
  const [reason, setReason] = useState(override?.reason ?? "");
  const [enabled, setEnabled] = useState(override?.enabled ?? true);
  const [segments, setSegments] = useState<SegmentDraft[]>(override?.segments && override.segments.length > 0 ? override.segments.map(draftOf) : [newSegment(provider, kind)]);

  const create = useMutation({
    mutationFn: () => {
      const body: OverrideInput = { action, aid: Number(aid), kind, provider, src_start: Number(srcStart), src_end: Number(srcEnd), reason: reason.trim() };
      if (action !== "suppress") {
        body.segments = segments.map((s) => ({
          ...s.kept,
          kind: s.kind,
          obj_kind: s.obj_kind,
          external_id: s.external_id.trim(),
          ordering: s.ordering,
          season: Number(s.season),
          has_season: s.ordering === "aired" && s.season.trim() !== "",
          src_start: Number(s.src_start),
          src_end: Number(s.src_end),
          tgt_start: Number(s.tgt_start),
          tgt_end: Number(s.tgt_end),
        }));
      } else body.segments = []; // left out of an edit, the stored ones would stay
      if (override) return api.patch<MappingOverride>("/mapping/overrides/{id}", { params: { id: override.id }, body: { ...body, enabled } });
      return api.post<MappingOverride>("/mapping/overrides", { body });
    },
    onSuccess: () => {
      toast.ok(override ? "Override saved" : "Override created", "The index was rebuilt and a re-identification is queued.");
      void client.invalidateQueries({ queryKey: qk.mapping });
      void client.invalidateQueries({ queryKey: qk.jobs });
      onDone();
    },
  });
  const fields = create.error instanceof ApiError ? create.error.fields : {};
  const segmentErrors = Object.entries(fields).filter(([k]) => k.startsWith("segments"));
  const other = create.error && Object.keys(fields).length === 0 ? create.error : null;
  const numbers = [aid, srcStart, srcEnd, ...(action === "suppress" ? [] : segments.flatMap((s) => [s.ordering === "aired" ? s.season : "", s.src_start, s.src_end, s.tgt_start, s.tgt_end]))];
  const invalid = numbers.some((v) => numberError(v) !== undefined);
  const patch = (i: number, change: Partial<SegmentDraft>) =>
    setSegments(segments.map((s, j) => (j !== i ? s : { ...(TARGET_FIELDS.some((k) => k in change) ? withoutEpisodeIDs(s) : s), ...change })));
  function changeProvider(next: OverrideInput["provider"]) {
    const object = objectOf(next);
    setSegments(segments.map((s) => ({ ...withoutEpisodeIDs(s), ...(object === objectOf(provider) ? {} : objectChange(object)) })));
    setProvider(next);
  }
  function changeKind(next: string) {
    if (next !== "") setSegments(segments.map((s) => ({ ...s, kind: next })));
    setKind(next);
  }

  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        create.mutate();
      }}
      className="flex flex-col gap-4"
      aria-label={override ? "Edit override" : "Create override"}
    >
      {override ? (
        <Checkbox label="In force" hint="Switched off, the override is kept and the datasets apply for its range." checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
      ) : null}
      <div className="grid gap-3 sm:grid-cols-3">
        <Field label="Action" error={fields.action} hint={action === "replace" ? "Use these segments instead of the datasets'." : action === "add" ? "Add these segments to the datasets'." : "Drop what the datasets say for this range."}>
          {(a) => (
            <Select {...a} value={action} onChange={(e) => setAction(e.target.value as OverrideInput["action"])}>
              <option value="replace">Replace</option>
              <option value="add">Add</option>
              <option value="suppress">Suppress</option>
            </Select>
          )}
        </Field>
        <Field label="AniDB anime ID" error={numberError(aid) ?? fields.aid}>
          {(a) => <Input {...a} value={aid} onChange={(e) => setAid(e.target.value)} inputMode="numeric" required data-autofocus="" />}
        </Field>
        <Field label="Provider" error={fields.provider}>
          {(a) => (
            <Select {...a} value={provider} onChange={(e) => changeProvider(e.target.value as OverrideInput["provider"])}>
              <Options values={PROVIDERS} />
            </Select>
          )}
        </Field>
        <Field label="Kind" error={fields.kind}>
          {(a) => (
            <Select {...a} value={kind} onChange={(e) => changeKind(e.target.value)}>
              <option value="">Every kind</option>
              <Options values={KIND_ORDER} names={KIND_NAMES} />
            </Select>
          )}
        </Field>
        <Field label="From episode" error={numberError(srcStart) ?? fields.src_start}>
          {(a) => <Input {...a} value={srcStart} onChange={(e) => setSrcStart(e.target.value)} inputMode="numeric" />}
        </Field>
        <Field label="To episode" hint="0 is open ended." error={numberError(srcEnd)}>
          {(a) => <Input {...a} value={srcEnd} onChange={(e) => setSrcEnd(e.target.value)} inputMode="numeric" />}
        </Field>
      </div>

      {action !== "suppress" ? (
        <fieldset className="flex flex-col gap-2">
          <legend className="text-sm font-semibold">Segments</legend>
          <p className="text-xs text-faint">Each maps a run of AniDB episodes onto a run of provider episodes. An end of 0 is open ended.</p>
          {segments.map((s, i) => (
            <div key={i} className="grid grid-cols-2 items-end gap-2 rounded-md border border-line p-2 sm:grid-cols-4 lg:grid-cols-5">
              {kind === "" || s.kind !== kind ? (
                <Field label="Kind">
                  {(a) => (
                    <Select {...a} value={s.kind} onChange={(e) => patch(i, { kind: e.target.value })}>
                      <Options values={KIND_ORDER} names={KIND_NAMES} />
                    </Select>
                  )}
                </Field>
              ) : null}
              <Field label="Object">
                {(a) => (
                  <Select {...a} value={s.obj_kind} onChange={(e) => patch(i, objectChange(e.target.value))}>
                    <Options values={Object.keys(OBJECT_NAMES)} names={OBJECT_NAMES} />
                  </Select>
                )}
              </Field>
              <Field label="Provider ID">{(a) => <Input {...a} value={s.external_id} onChange={(e) => patch(i, { external_id: e.target.value })} required />}</Field>
              <Field label="Ordering">
                {(a) => (
                  <Select {...a} value={s.ordering} onChange={(e) => patch(i, { ordering: e.target.value })}>
                    <Options values={ORDERINGS} />
                  </Select>
                )}
              </Field>
              <Field label="Season" error={s.ordering === "aired" ? numberError(s.season) : undefined}>{(a) => <Input {...a} value={s.season} onChange={(e) => patch(i, { season: e.target.value })} inputMode="numeric" disabled={s.ordering !== "aired"} />}</Field>
              <Field label="AniDB from" error={numberError(s.src_start)}>{(a) => <Input {...a} value={s.src_start} onChange={(e) => patch(i, { src_start: e.target.value })} inputMode="numeric" />}</Field>
              <Field label="AniDB to" error={numberError(s.src_end)}>{(a) => <Input {...a} value={s.src_end} onChange={(e) => patch(i, { src_end: e.target.value })} inputMode="numeric" />}</Field>
              <Field label="Provider from" error={numberError(s.tgt_start)}>{(a) => <Input {...a} value={s.tgt_start} onChange={(e) => patch(i, { tgt_start: e.target.value })} inputMode="numeric" />}</Field>
              <Field label="Provider to" error={numberError(s.tgt_end)}>{(a) => <Input {...a} value={s.tgt_end} onChange={(e) => patch(i, { tgt_end: e.target.value })} inputMode="numeric" />}</Field>
              <IconButton label={`Remove segment ${i + 1}`} disabled={segments.length === 1} onClick={() => setSegments(segments.filter((_, j) => j !== i))}>
                <IconTrash />
              </IconButton>
            </div>
          ))}
          {segmentErrors.map(([k, v]) => (
            <p key={k} className="text-xs text-danger">
              {k}: {v}
            </p>
          ))}
          <div>
            <Button size="sm" icon={<IconPlus />} onClick={() => setSegments([...segments, newSegment(provider, kind)])}>
              Add segment
            </Button>
          </div>
        </fieldset>
      ) : null}

      <Field label="Reason" hint="Why the datasets are wrong here. Kept with the override." error={fields.reason}>
        {(a) => <Textarea {...a} value={reason} onChange={(e) => setReason(e.target.value)} maxLength={2000} className="min-h-14" />}
      </Field>
      {other ? <ErrorState error={other} title={override ? "The override was not saved" : "The override was not created"} /> : null}
      <div className="flex justify-end gap-2">
        <Button variant="ghost" onClick={onDone}>
          Cancel
        </Button>
        <Button type="submit" variant="primary" busy={create.isPending} disabled={invalid}>
          {override ? "Save override" : "Create override"}
        </Button>
      </div>
    </form>
  );
}

function Overrides() {
  const client = useQueryClient();
  const q = useQuery(overridesQuery);
  const [creating, setCreating] = useState(false);
  const [removing, setRemoving] = useState<MappingOverride | null>(null);
  const [editing, setEditing] = useState<MappingOverride | null>(null);
  const toggle = useMutation({
    mutationFn: (o: MappingOverride) => api.patch<MappingOverride>("/mapping/overrides/{id}", { params: { id: o.id }, body: { enabled: !o.enabled } }),
    onSuccess: (_r, o) => {
      toast.ok(o.enabled ? "Override switched off" : "Override switched on", "The index was rebuilt and a re-identification is queued.");
      void client.invalidateQueries({ queryKey: qk.mapping });
      void client.invalidateQueries({ queryKey: qk.jobs });
    },
    onError: (e) => toast.error("The override was not changed", e),
  });
  const remove = useMutation({
    mutationFn: (id: number) => api.delete("/mapping/overrides/{id}", { params: { id } }),
    onSuccess: () => {
      toast.ok("Override deleted", "The index was rebuilt and a re-identification is queued.");
      setRemoving(null);
      void client.invalidateQueries({ queryKey: qk.mapping });
      void client.invalidateQueries({ queryKey: qk.jobs });
    },
    onError: (e) => toast.error("The override was not deleted", e),
  });
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="max-w-[70ch] text-sm text-muted">Your corrections to the mapping datasets. An override outranks both datasets and survives dataset updates.</p>
        <Button icon={<IconPlus />} onClick={() => setCreating(true)}>
          Add override
        </Button>
      </div>
      {q.isPending ? (
        <Loading />
      ) : q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      ) : q.data.items.length === 0 ? (
        <Card>
          <EmptyState title="No overrides">The datasets are used as they are.</EmptyState>
        </Card>
      ) : (
        <Card>
          <table className="rtable" data-testid="overrides-table">
            <thead>
              <tr>
                <th>Action</th>
                <th className="num">AniDB</th>
                <th>Episodes</th>
                <th>Provider</th>
                <th>Segments</th>
                <th>Reason</th>
                <th>Created</th>
                <th>
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {q.data.items.map((o) => (
                <tr key={o.id}>
                  <td data-label="Action">
                    <Badge tone={o.action === "suppress" ? "warn" : "accent"}>{o.action}</Badge>
                    {!o.enabled ? <Badge className="ml-1">disabled</Badge> : null}
                  </td>
                  <td data-label="AniDB" className="num">
                    {o.aid}
                  </td>
                  <td data-label="Episodes" className="tnum">
                    {o.kind ? epLabel(o.kind, o.src_start) : `all kinds ${o.src_start}`}
                    {o.src_end === 0 ? "–end" : o.src_end !== o.src_start ? `–${o.src_end}` : ""}
                  </td>
                  <td data-label="Provider">{o.provider}</td>
                  <td data-label="Segments">
                    {(o.segments ?? []).length === 0 ? (
                      <span className="text-faint">none</span>
                    ) : (
                      (o.segments ?? []).map((s, i) => (
                        <span key={i} className="block">
                          <SegmentLine s={s} />
                        </span>
                      ))
                    )}
                  </td>
                  <td data-label="Reason" className="max-w-xs text-muted wrap-anywhere">
                    {o.reason || "–"}
                  </td>
                  <td data-label="Created">{dateTime(o.created_at)}</td>
                  <td data-label="">
                    <div className="flex flex-wrap justify-end gap-1.5">
                      <Button size="sm" busy={toggle.isPending && toggle.variables?.id === o.id} onClick={() => toggle.mutate(o)} aria-label={`${o.enabled ? "Switch off" : "Switch on"} override ${o.id}`}>
                        {o.enabled ? "Switch off" : "Switch on"}
                      </Button>
                      <Button size="sm" onClick={() => setEditing(o)} aria-label={`Edit override ${o.id}`}>
                        Edit
                      </Button>
                      <Button size="sm" variant="danger" onClick={() => setRemoving(o)}>
                        Delete
                      </Button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </Card>
      )}
      <Dialog open={creating} onClose={() => setCreating(false)} size="xl" title="Add mapping override" description="The index is rebuilt at once and every file is identified again.">
        <OverrideForm onDone={() => setCreating(false)} />
      </Dialog>
      <Dialog open={editing !== null} onClose={() => setEditing(null)} size="xl" title="Edit mapping override" description="The whole override is validated again, the index is rebuilt and every file is identified again.">
        {editing ? <OverrideForm key={editing.id} override={editing} onDone={() => setEditing(null)} /> : null}
      </Dialog>
      <Dialog
        open={removing !== null}
        onClose={() => setRemoving(null)}
        size="sm"
        title="Delete this override?"
        description="The datasets apply again for this range, and every file is identified again."
        footer={
          <>
            <Button variant="ghost" onClick={() => setRemoving(null)}>
              Cancel
            </Button>
            <Button variant="danger" busy={remove.isPending} onClick={() => removing && remove.mutate(removing.id)}>
              Delete override
            </Button>
          </>
        }
      >
        <p className="text-sm tnum">
          {removing?.action} · aid {removing?.aid} · {removing?.provider}
        </p>
      </Dialog>
    </div>
  );
}

export function MappingPage() {
  const search = route.useSearch();
  const navigate = route.useNavigate();
  const tab: MappingTab = search.tab ?? "lookup";
  return (
    <>
      <PageHeader title="Mapping" description="How AniDB episodes line up with other providers, where the datasets disagree, and your corrections." />
      <Tabs
        label="Mapping"
        value={tab}
        onChange={(t) => void navigate({ search: (prev) => ({ ...(t === "conflicts" && prev.aid ? { aid: prev.aid } : {}), ...(t === "lookup" ? {} : { tab: t }) }) })}
        items={[
          { value: "lookup", label: "Lookup" },
          { value: "conflicts", label: "Conflicts" },
          { value: "overrides", label: "Overrides" },
        ]}
      >
        {tab === "lookup" ? <Lookup /> : tab === "conflicts" ? <Conflicts key={search.aid ?? 0} aid={search.aid} /> : <Overrides />}
      </Tabs>
    </>
  );
}
