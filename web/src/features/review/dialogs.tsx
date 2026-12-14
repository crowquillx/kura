import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";
import { api, ApiError } from "../../api/client";
import { candidatesQuery, qk } from "../../api/queries";
import { type BulkInput, type BulkResult, type CandidateAnime, type ConfirmBody, type EpisodeKind, type IdentificationListItem, PROVISIONAL_TYPES, type ProvisionalType } from "../../api/types";
import { anidbAnimeUrl } from "../../lib/anidb";
import { basename, cx, epLabel, KIND_NAMES, KIND_ORDER, num } from "../../lib/format";
import { Dialog } from "../../ui/Dialog";
import { ExternalLink } from "../../ui/ExternalLink";
import { IconSearch, IconX } from "../../ui/icons";
import { Badge, Button, Checkbox, ErrorState, Field, Input, Loading, Select, StateBadge, Textarea } from "../../ui/primitives";
import { Term } from "../../ui/Term";
import { toast } from "../../ui/Toast";
import { refsText } from "../why";
import { manualEpisodes, type PickedEpisode } from "./logic";

function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value);
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms);
    return () => clearTimeout(t);
  }, [value, ms]);
  return v;
}

function lastText(a: CandidateAnime): string {
  if (!a.episode_count_known) return "episode count unknown";
  return KIND_ORDER.filter((k) => a.last[k])
    .map((k) => `${a.last[k]} ${k === "R" ? "episodes" : (KIND_NAMES[k] ?? k).toLowerCase()}`)
    .join(" · ");
}

/** Search box and result list over the candidates endpoint. */
function AnimeSearch({ identId, selected, onPick }: { identId: number; selected: number | null; onPick: (a: CandidateAnime) => void }) {
  const [text, setText] = useState("");
  const q = useDebounced(text.trim(), 250);
  const results = useQuery(candidatesQuery(identId, q));
  return (
    <div className="flex flex-col gap-2">
      <div className="relative">
        <IconSearch className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-faint" />
        <Input
          type="search"
          aria-label="Search anime by title or AniDB ID"
          placeholder="Search anime by title or AniDB ID"
          value={text}
          onChange={(e) => setText(e.target.value)}
          className="pl-8"
          data-autofocus=""
        />
      </div>
      {results.isPending ? (
        <Loading label="Searching" />
      ) : results.isError ? (
        <ErrorState error={results.error} retry={() => void results.refetch()} />
      ) : results.data.items.length === 0 ? (
        <p className="text-sm text-muted">{q ? "No anime in the datasets match." : "The evidence names no anime. Search for one."}</p>
      ) : (
        <ul className="max-h-48 overflow-y-auto rounded-md border border-line" aria-label={q ? "Search results" : "Anime named by the evidence"}>
          {results.data.items.map((a) => (
            <li key={a.aid} className="border-b border-line last:border-b-0">
              <button
                type="button"
                aria-pressed={selected === a.aid}
                onClick={() => onPick(a)}
                className={cx("flex w-full flex-wrap items-baseline gap-x-2 px-3 py-1.5 text-left text-sm hover:bg-hover", selected === a.aid && "bg-accent-soft")}
              >
                <span className="font-medium">{a.title}</span>
                <span className="text-xs text-faint tnum">
                  aid {a.aid} · {a.type}
                  {a.year ? ` · ${a.year}` : ""}
                </span>
                <span className="ml-auto text-xs text-muted tnum">{lastText(a)}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
      {!q && results.data && results.data.items.length > 0 ? <p className="text-xs text-faint">Shown: the anime the evidence names. Type to search all of the datasets.</p> : null}
    </div>
  );
}

export interface ManualAssignProps {
  item: IdentificationListItem;
  busy: boolean;
  onClose: () => void;
  /** The confirm body, and words for the toast. */
  onConfirm: (body: ConfirmBody, label: string) => void;
}

/** "1, 2, 5" → [1, 2, 5]; null when a part is not a positive whole number. */
export function parseNumbers(text: string): number[] | null {
  const parts = text.split(/[\s,]+/).filter(Boolean);
  const out: number[] = [];
  for (const p of parts) {
    if (!/^[1-9]\d*$/.test(p)) return null;
    out.push(Number(p));
  }
  return out;
}

/** For a show the datasets do not know: the file becomes an episode of a provisional anime. */
function ProvisionalForm({ onSubmit, formId, setError }: { onSubmit: (body: ConfirmBody, label: string) => void; formId: string; setError: (e: string | null) => void }) {
  const [title, setTitle] = useState("");
  const [type, setType] = useState<ProvisionalType>("TV");
  const [total, setTotal] = useState("");
  const [kind, setKind] = useState<EpisodeKind>("R");
  const [numbers, setNumbers] = useState("");
  return (
    <form
      id={formId}
      className="flex flex-col gap-3"
      aria-label="Provisional anime"
      onSubmit={(e) => {
        e.preventDefault();
        const list = parseNumbers(numbers);
        if (!title.trim()) return setError("Give the anime a title.");
        if (list === null) return setError("Episode numbers are whole numbers, separated by commas.");
        if (total.trim() !== "" && !/^[1-9]\d*$/.test(total.trim())) return setError("The episode count is a whole number.");
        const body: ConfirmBody = { provisional: { title: title.trim(), type, ...(total.trim() ? { episode_count: Number(total) } : {}) } };
        if (list.length > 0) body.episodes = list.map((number) => ({ kind, number }));
        onSubmit(body, `${title.trim()} (provisional)`);
      }}
    >
      <p className="text-sm text-muted">
        Kura creates a <Term term="provisional">provisional anime</Term>, with no AniDB identity, or reuses one with the same title. Bind it to an
        AniDB entry later from its page, once the datasets know it.
      </p>
      <div className="grid gap-3 sm:grid-cols-[minmax(0,2fr)_minmax(0,1fr)_minmax(0,1fr)]">
        <Field label="Title">{(a) => <Input {...a} value={title} onChange={(e) => setTitle(e.target.value)} maxLength={300} required data-autofocus="" />}</Field>
        <Field label="Type">
          {(a) => (
            <Select {...a} value={type} onChange={(e) => setType(e.target.value as ProvisionalType)}>
              {PROVISIONAL_TYPES.map((t) => (
                <option key={t} value={t}>
                  {t}
                </option>
              ))}
            </Select>
          )}
        </Field>
        <Field label="Episode count" hint="Optional.">
          {(a) => <Input {...a} value={total} onChange={(e) => setTotal(e.target.value)} inputMode="numeric" />}
        </Field>
      </div>
      <div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]">
        <Field label="Episode kind">
          {(a) => (
            <Select {...a} value={kind} onChange={(e) => setKind(e.target.value as EpisodeKind)}>
              {KIND_ORDER.map((k) => (
                <option key={k} value={k}>
                  {KIND_NAMES[k]}
                </option>
              ))}
            </Select>
          )}
        </Field>
        <Field label="Episode numbers" hint="Leave empty to use the number written in the release name.">
          {(a) => <Input {...a} value={numbers} onChange={(e) => setNumbers(e.target.value)} placeholder="1, 2" inputMode="numeric" />}
        </Field>
      </div>
    </form>
  );
}

/** Assign a file by hand: search anime, pick episodes, optionally a percent range per episode. */
export function ManualAssignDialog({ item, busy, onClose, onConfirm }: ManualAssignProps) {
  const [anime, setAnime] = useState<CandidateAnime | null>(null);
  const [kind, setKind] = useState<string>("R");
  const [picked, setPicked] = useState<PickedEpisode[]>([]);
  const [remember, setRemember] = useState(false);
  const [note, setNote] = useState("");
  const [extra, setExtra] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [mode, setMode] = useState<"datasets" | "provisional">("datasets");

  const kinds = useMemo(() => {
    if (!anime) return [];
    const present = new Set(anime.episodes.map((e) => e.kind as string));
    return KIND_ORDER.filter((k) => present.has(k));
  }, [anime]);
  const titleOf = (k: string, n: number) => anime?.episodes.find((e) => e.kind === k && e.number === n)?.title;
  const isPicked = (k: string, n: number) => picked.some((p) => p.kind === k && p.number === n);

  function toggle(k: string, n: number, label: string) {
    setError(null);
    setPicked((list) =>
      list.some((p) => p.kind === k && p.number === n)
        ? list.filter((p) => !(p.kind === k && p.number === n))
        : [...list, { kind: k, number: n, label, split: false, percentStart: "0", percentEnd: "50" }],
    );
  }
  function patch(i: number, change: Partial<PickedEpisode>) {
    setPicked((list) => list.map((p, j) => (j === i ? { ...p, ...change } : p)));
  }
  function pick(a: CandidateAnime) {
    setAnime(a);
    setPicked([]);
    setError(null);
    setKind(a.episodes.some((e) => e.kind === "R") || a.episodes.length === 0 ? "R" : (a.episodes[0]?.kind ?? "R"));
  }
  function addExtra() {
    const n = Number(extra);
    if (!Number.isInteger(n) || n < 1) return;
    if (!isPicked(kind, n)) toggle(kind, n, epLabel(kind, n));
    setExtra("");
  }
  function submit() {
    if (!anime) return;
    const eps = manualEpisodes(anime.aid, picked);
    if (typeof eps === "string") {
      setError(eps);
      return;
    }
    const body: ConfirmBody = { episodes: eps, remember };
    if (note.trim()) body.note = note.trim();
    onConfirm(body, `${eps.length} episode${eps.length === 1 ? "" : "s"} of ${anime.title}`);
  }

  return (
    <Dialog
      open
      onClose={onClose}
      size="lg"
      title="Assign manually"
      description={<span className="font-mono text-xs wrap-anywhere">{basename(item.asset.rel_path)}</span>}
      footer={
        <>
          {error ? (
            <p role="alert" className="mr-auto text-sm text-danger">
              {error}
            </p>
          ) : null}
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          {mode === "provisional" ? (
            <Button variant="primary" type="submit" form="provisional-form" busy={busy}>
              Confirm as provisional
            </Button>
          ) : (
            <Button variant="primary" disabled={!anime || picked.length === 0} busy={busy} onClick={submit}>
              Confirm {picked.length > 0 ? `${picked.length} episode${picked.length === 1 ? "" : "s"}` : ""}
            </Button>
          )}
        </>
      }
    >
      <div className="mb-4 flex rounded-md border border-line bg-raised p-0.5 sm:w-fit" role="group" aria-label="Where the anime comes from">
        {(
          [
            ["datasets", "An anime in the datasets"],
            ["provisional", "Not in the datasets"],
          ] as const
        ).map(([v, label]) => (
          <button
            key={v}
            type="button"
            aria-pressed={mode === v}
            onClick={() => {
              setMode(v);
              setError(null);
            }}
            className={cx("h-7 flex-1 rounded-sm px-3 text-sm", mode === v ? "bg-surface font-medium text-fg shadow-pop" : "text-muted hover:text-fg")}
          >
            {label}
          </button>
        ))}
      </div>
      {mode === "provisional" ? (
        <ProvisionalForm formId="provisional-form" setError={setError} onSubmit={onConfirm} />
      ) : (
      <div className="flex flex-col gap-5">
        <AnimeSearch identId={item.id} selected={anime?.aid ?? null} onPick={pick} />

        {anime ? (
          <section aria-label="Episodes" className="flex flex-col gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="text-sm font-semibold">Episodes of {anime.title}</h3>
              <ExternalLink href={anidbAnimeUrl(anime.aid)} className="text-xs">
                AniDB
              </ExternalLink>
              {kinds.length > 1 ? (
                <Select aria-label="Episode kind" className="ml-auto w-auto" value={kind} onChange={(e) => setKind(e.target.value)}>
                  {kinds.map((k) => (
                    <option key={k} value={k}>
                      {KIND_NAMES[k] ?? k}
                    </option>
                  ))}
                </Select>
              ) : null}
            </div>
            {anime.episodes.length === 0 ? (
              <p className="text-sm text-muted">The datasets list no episodes for this anime. Add a number below.</p>
            ) : (
              <ul className="flex max-h-44 flex-wrap gap-1 overflow-y-auto rounded-md border border-line p-2" aria-label={`${KIND_NAMES[kind] ?? kind} episodes`}>
                {anime.episodes
                  .filter((e) => e.kind === kind)
                  .map((e) => {
                    const on = isPicked(e.kind, e.number);
                    return (
                      <li key={`${e.kind}${e.number}`}>
                        <button
                          type="button"
                          aria-pressed={on}
                          aria-label={`Episode ${e.label}${e.in_library ? ", already in the library" : ""}`}
                          title={[e.title, e.in_library ? "A file is already identified as this episode" : ""].filter(Boolean).join(" · ") || undefined}
                          onClick={() => toggle(e.kind, e.number, e.label)}
                          className={cx(
                            "relative h-7 min-w-9 rounded-sm border px-1.5 text-xs tnum",
                            on ? "border-accent bg-accent text-accent-fg" : "border-line bg-raised text-fg hover:border-line-strong",
                          )}
                        >
                          {e.label}
                          {e.in_library ? <span aria-hidden="true" className={cx("absolute right-0.5 top-0.5 size-1 rounded-full", on ? "bg-accent-fg" : "bg-ok")} /> : null}
                        </button>
                      </li>
                    );
                  })}
              </ul>
            )}
            <div className="flex flex-wrap items-center gap-2 text-xs text-faint">
              <span className="inline-flex items-center gap-1">
                <span aria-hidden="true" className="size-1.5 rounded-full bg-ok" /> already in the library
              </span>
              {anime.episodes_truncated ? <span>The list is cut short by the server.</span> : null}
              <span className="ml-auto flex items-center gap-1.5">
                <label htmlFor="manual-extra">Add number</label>
                <Input id="manual-extra" value={extra} onChange={(e) => setExtra(e.target.value)} inputMode="numeric" className="h-7 w-16" onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); addExtra(); } }} />
                <Button size="sm" onClick={addExtra}>
                  Add
                </Button>
              </span>
            </div>
          </section>
        ) : null}

        {picked.length > 0 ? (
          <section aria-label="Selected episodes" className="flex flex-col gap-2">
            <h3 className="text-sm font-semibold">This file is</h3>
            <ul className="flex flex-col gap-1.5">
              {picked.map((p, i) => (
                <li key={`${p.kind}${p.number}`} className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-md border border-line px-2.5 py-1.5 text-sm">
                  <span className="font-medium tnum">
                    Episode {p.label}
                    {titleOf(p.kind, p.number) ? <span className="font-normal text-muted"> · {titleOf(p.kind, p.number)}</span> : null}
                  </span>
                  <Checkbox label="only part of it" checked={p.split} onChange={(e) => patch(i, { split: e.target.checked })} />
                  {p.split ? (
                    <span className="flex items-center gap-1.5 text-xs text-muted">
                      <Input aria-label={`Episode ${p.label}: percent start`} value={p.percentStart} onChange={(e) => patch(i, { percentStart: e.target.value })} inputMode="numeric" className="h-7 w-14" />
                      –
                      <Input aria-label={`Episode ${p.label}: percent end`} value={p.percentEnd} onChange={(e) => patch(i, { percentEnd: e.target.value })} inputMode="numeric" className="h-7 w-14" />%
                    </span>
                  ) : null}
                  <button type="button" aria-label={`Remove episode ${p.label}`} className="ml-auto rounded-sm p-1 text-faint hover:text-fg" onClick={() => toggle(p.kind, p.number, p.label)}>
                    <IconX size={14} />
                  </button>
                </li>
              ))}
            </ul>
            <p className="text-xs text-faint">A percent range says which part of an episode a split file holds. Without one the episode is shared evenly between its files.</p>
          </section>
        ) : null}

        {anime ? (
          <div className="flex flex-col gap-3">
            <Checkbox
              label="Remember for this release folder"
              hint={`Stores a rule: files in “${item.asset.release_folder}” belong to ${anime.title}. When this file's name states a season, the rule covers only files that state the same season or none. The folder is identified again at once.`}
              checked={remember}
              onChange={(e) => setRemember(e.target.checked)}
            />
            <Field label="Note (optional)">{(a) => <Textarea {...a} value={note} onChange={(e) => setNote(e.target.value)} maxLength={2000} className="min-h-14" />}</Field>
          </div>
        ) : null}
      </div>
      )}
    </Dialog>
  );
}

function signature(i: BulkInput): string {
  return JSON.stringify([i.root_id, i.release_folder, i.aid, i.kind, i.offset]);
}

/** Bulk-confirm a whole release folder. Applying needs a preview of the same inputs. */
export function BulkConfirmDialog({ item, onClose }: { item: IdentificationListItem; onClose: () => void }) {
  const client = useQueryClient();
  const [anime, setAnime] = useState<CandidateAnime | null>(null);
  const [kind, setKind] = useState<EpisodeKind>("R");
  const [offset, setOffset] = useState("0");
  const [remember, setRemember] = useState(false);
  const [note, setNote] = useState("");
  const [preview, setPreview] = useState<{ sig: string; result: BulkResult } | null>(null);

  const offsetNumber = Number(offset);
  const valid = anime !== null && Number.isInteger(offsetNumber);
  const input: BulkInput | null = valid && anime ? { root_id: item.asset.storage_root_id, release_folder: item.asset.release_folder, aid: anime.aid, kind, offset: offsetNumber } : null;
  const current = input && preview && preview.sig === signature(input) ? preview.result : null;

  const dry = useMutation({
    mutationFn: (i: BulkInput) => api.post<BulkResult>("/identifications/bulk", { body: { ...i, dry_run: true } }),
    onSuccess: (result, i) => setPreview({ sig: signature(i), result }),
  });
  const apply = useMutation({
    mutationFn: (i: BulkInput) => api.post<BulkResult>("/identifications/bulk", { body: { ...i, dry_run: false, remember, ...(note.trim() ? { note: note.trim() } : {}) } }),
    onSuccess: (r) => {
      const notes = [r.skipped > 0 ? `${num(r.skipped)} skipped` : "", typeof r.rerun_job_id === "number" ? `rules stored, folder re-identified by job ${r.rerun_job_id}` : ""].filter(Boolean);
      toast.ok(`${num(r.confirmed)} file${r.confirmed === 1 ? "" : "s"} confirmed`, notes.join(" · ") || undefined);
      for (const key of [qk.identifications, qk.dashboard, qk.anime, qk.assets, qk.findings, qk.rules, qk.jobs]) void client.invalidateQueries({ queryKey: key });
      onClose();
    },
  });
  const failed = dry.error ?? apply.error;
  const fields = failed instanceof ApiError ? failed.fields : {};

  return (
    <Dialog
      open
      onClose={onClose}
      size="xl"
      title="Confirm a whole release folder"
      description={<span className="font-mono text-xs wrap-anywhere">{item.asset.release_folder}</span>}
      footer={
        <>
          <p className="mr-auto text-xs text-faint">{current ? "The preview matches these settings." : "Preview first: applying is enabled once the preview matches the settings."}</p>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button disabled={!input} busy={dry.isPending} onClick={() => input && dry.mutate(input)}>
            Preview
          </Button>
          <Button variant="primary" disabled={!input || !current || current.would_confirm === 0} busy={apply.isPending} onClick={() => input && apply.mutate(input)}>
            {current ? `Confirm ${num(current.would_confirm)} files` : "Confirm"}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-5">
        <p className="text-sm text-muted">
          Every file in this folder becomes the episode whose number is written in its release name, plus the offset, of
          one anime. Files whose name has no usable number are skipped.
        </p>
        <section aria-label="Anime" className="flex flex-col gap-2">
          <h3 className="text-sm font-semibold">
            Anime{anime ? <span className="ml-2 font-normal text-muted">{anime.title} · aid {anime.aid}</span> : null}
          </h3>
          <AnimeSearch identId={item.id} selected={anime?.aid ?? null} onPick={setAnime} />
          {fields.aid ? <p className="text-xs text-danger">{fields.aid}</p> : null}
        </section>
        <div className="grid gap-3 sm:grid-cols-3">
          <Field label="Episode kind" error={fields.kind}>
            {(a) => (
              <Select {...a} value={kind} onChange={(e) => setKind(e.target.value as EpisodeKind)}>
                {KIND_ORDER.map((k) => (
                  <option key={k} value={k}>
                    {KIND_NAMES[k]}
                  </option>
                ))}
              </Select>
            )}
          </Field>
          <Field label="Offset" hint="Added to the number in each name. Use −12 when a release numbers a second season from 13." error={fields.offset ?? (Number.isInteger(offsetNumber) ? undefined : "A whole number.")}>
            {(a) => <Input {...a} value={offset} onChange={(e) => setOffset(e.target.value)} inputMode="numeric" />}
          </Field>
          <Field label="Note (optional)" error={fields.note}>
            {(a) => <Input {...a} value={note} onChange={(e) => setNote(e.target.value)} maxLength={2000} />}
          </Field>
        </div>
        <Checkbox
          label="Remember for this release folder"
          hint="Stores the anime, and the offset when it is not 0, as rules for this folder, and identifies the folder again."
          checked={remember}
          onChange={(e) => setRemember(e.target.checked)}
        />
        {failed && Object.keys(fields).length === 0 ? <ErrorState error={failed} title="The request failed" /> : null}

        {current ? (
          <section aria-label="Preview" className="flex flex-col gap-2" data-testid="bulk-preview">
            <h3 className="flex flex-wrap items-baseline gap-x-3 text-sm font-semibold">
              Preview
              <span className="font-normal text-ok tnum">{num(current.would_confirm)} would be confirmed</span>
              {current.skipped > 0 ? <span className="font-normal text-warn tnum">{num(current.skipped)} skipped</span> : null}
            </h3>
            <div className="max-h-80 overflow-y-auto rounded-md border border-line">
              <table className="rtable">
                <thead>
                  <tr>
                    <th>File</th>
                    <th>Becomes</th>
                    <th>Now</th>
                  </tr>
                </thead>
                <tbody>
                  {current.items.map((it) => (
                    <tr key={it.asset_id}>
                      <td data-label="File" className="font-mono text-xs wrap-anywhere">
                        {basename(it.rel_path)}
                      </td>
                      <td data-label="Becomes" className="tnum">
                        {it.skip_reason ? <span className="text-warn">skipped: {it.skip_reason}</span> : refsText(it.episodes ?? [])}
                      </td>
                      <td data-label="Now">
                        {it.current ? (
                          <span className="inline-flex items-center gap-1.5">
                            <StateBadge value={it.current.status} />
                            {it.current.manual ? <Badge tone="accent">manual</Badge> : null}
                          </span>
                        ) : (
                          <span className="text-faint">none</span>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </section>
        ) : null}
      </div>
    </Dialog>
  );
}

export function ShortcutsDialog({ onClose }: { onClose: () => void }) {
  const rows: [string[], string][] = [
    [["j"], "Next item"],
    [["k"], "Previous item"],
    [["1", "…", "9"], "Confirm that candidate"],
    [["x"], "Reject: leaves the queue, is not published"],
    [["i"], "Ignore"],
    [["m"], "Assign manually"],
    [["b"], "Confirm the whole release folder"],
    [["r"], "Toggle “remember for this release folder”"],
    [["?"], "This list"],
  ];
  return (
    <Dialog open onClose={onClose} size="sm" title="Keyboard shortcuts">
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] items-center gap-x-4 gap-y-2 text-sm">
        {rows.map(([keys, what]) => (
          <div key={what} className="contents">
            <dt className="flex gap-1">
              {keys.map((k) => (k === "…" ? <span key={k}>…</span> : <kbd key={k}>{k}</kbd>))}
            </dt>
            <dd>{what}</dd>
          </div>
        ))}
      </dl>
      <p className="mt-4 text-xs text-faint">Keys act on the selected item. They are off while a form field or a dialog has focus.</p>
    </Dialog>
  );
}
