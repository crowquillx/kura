import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { useState } from "react";
import { api } from "../api/client";
import { qk, rootListingQuery, storageRootsQuery } from "../api/queries";
import type { ImportPreview, ImportPreviewFile, ImportResult, StorageRoot } from "../api/types";
import { applyAnime, type Choice, importFiles, initialChoice } from "../features/manualimport";
import { bytes, cx, KIND_NAMES, KIND_ORDER, num, percent } from "../lib/format";
import { TIER_WORDS } from "../lib/identification";
import type { ImportSearch } from "../router";
import { IconChevronRight, IconFolder, IconRefresh } from "../ui/icons";
import { Badge, Button, Card, CardHeader, Checkbox, EmptyState, ErrorState, Field, Input, Loading, PageHeader, Select, StateBadge, Textarea } from "../ui/primitives";
import { ReasonBadge } from "../ui/Reason";
import { toast } from "../ui/Toast";

const route = getRouteApi("/app/import");

export function ImportPage() {
  const search = route.useSearch();
  const navigate = route.useNavigate();
  return <ImportView search={search} onSearch={(next) => void navigate({ search: next })} />;
}

/** Choose a folder of a storage root, see what it holds, import what you decide. */
export function ImportView({ search, onSearch }: { search: ImportSearch; onSearch: (next: ImportSearch) => void }) {
  const roots = useQuery(storageRootsQuery);
  const list = roots.data?.items ?? [];
  const root = list.find((r) => r.id === search.root) ?? null;
  return (
    <div className="flex flex-col gap-4">
      <PageHeader
        title="Import a folder"
        description="Pick a folder on a storage root, see what Kura reads each video file as, correct what is wrong and import the rest. Kura lists folders and reads names and sizes; it never opens a file."
      />
      {roots.isPending ? (
        <Loading />
      ) : roots.isError ? (
        <ErrorState error={roots.error} retry={() => void roots.refetch()} />
      ) : list.length === 0 ? (
        <Card>
          <EmptyState title="No storage root yet" action={<Link to="/settings/$section" params={{ section: "storage" }} className="text-accent underline">Add a storage root</Link>}>
            A folder is imported from a storage root: a mount, or a library Kura reads.
          </EmptyState>
        </Card>
      ) : (
        <>
          <Field label="Storage root" className="max-w-sm">
            {(a) => (
              <Select {...a} value={root?.id ?? ""} onChange={(e) => onSearch(e.target.value ? { root: Number(e.target.value) } : {})}>
                <option value="">Choose a root</option>
                {list.map((r) => (
                  <option key={r.id} value={r.id}>
                    {r.name} ({r.kind === "reference" ? "reference, list only" : r.kind})
                  </option>
                ))}
              </Select>
            )}
          </Field>
          {root ? <Browser key={root.id} root={root} path={search.path ?? ""} onPath={(p) => onSearch({ root: root.id, ...(p ? { path: p } : {}) })} /> : null}
        </>
      )}
    </div>
  );
}

function Crumbs({ root, path, onPath }: { root: StorageRoot; path: string; onPath: (p: string) => void }) {
  const parts = path ? path.split("/") : [];
  return (
    <nav aria-label="Folder" className="flex min-w-0 flex-wrap items-center gap-1 text-sm">
      <button type="button" className="font-medium text-accent hover:underline" onClick={() => onPath("")} aria-current={parts.length === 0 ? "location" : undefined}>
        {root.name}
      </button>
      {parts.map((p, i) => (
        <span key={i} className="flex min-w-0 items-center gap-1">
          <IconChevronRight size={12} className="text-faint" />
          {i === parts.length - 1 ? (
            <span aria-current="location" className="font-mono text-xs wrap-anywhere">
              {p}
            </span>
          ) : (
            <button type="button" className="font-mono text-xs text-accent wrap-anywhere hover:underline" onClick={() => onPath(parts.slice(0, i + 1).join("/"))}>
              {p}
            </button>
          )}
        </span>
      ))}
    </nav>
  );
}

function Browser({ root, path, onPath }: { root: StorageRoot; path: string; onPath: (p: string) => void }) {
  const q = useQuery(rootListingQuery(root.id, path));
  const [preview, setPreview] = useState<ImportPreview | null>(null);
  const run = useMutation({
    mutationFn: () => api.post<ImportPreview>("/storage/roots/{id}/import/preview", { params: { id: root.id }, body: { path } }),
    onSuccess: setPreview,
    onError: (e) => toast.error("The folder could not be previewed", e),
  });
  const reference = root.kind === "reference";
  if (preview && preview.path === path) return <PreviewPanel key={path} preview={preview} onClose={() => setPreview(null)} />;
  return (
    <Card>
      <CardHeader
        title={<Crumbs root={root} path={path} onPath={onPath} />}
        description={reference ? "A reference library is listed and nothing else: nothing in it is imported, and no link in it is followed." : "The preview takes every video file in this folder and in the folders inside it, four levels deep."}
        actions={
          <>
            <Button size="sm" variant="ghost" icon={<IconRefresh />} aria-label="List again" onClick={() => void q.refetch()} busy={q.isFetching && !q.isPending} />
            {!reference ? (
              <Button size="sm" variant="primary" busy={run.isPending} onClick={() => run.mutate()}>
                Preview this folder
              </Button>
            ) : null}
          </>
        }
      />
      {q.isPending ? (
        <Loading />
      ) : q.isError ? (
        <div className="p-4">
          <ErrorState error={q.error} retry={() => void q.refetch()} />
        </div>
      ) : (
        <>
          {q.data.items.length === 0 ? (
            <EmptyState title="This folder is empty" />
          ) : (
            <ul aria-label="Folder entries" className="divide-y divide-line">
              {q.data.parent !== null ? (
                <li>
                  <button type="button" className="flex w-full items-center gap-2 px-4 py-1.5 text-left text-sm text-muted hover:bg-hover" onClick={() => onPath(q.data.parent ?? "")}>
                    <IconFolder size={14} /> ..
                  </button>
                </li>
              ) : null}
              {q.data.items.map((e) => (
                <li key={e.name}>
                  {e.type === "dir" ? (
                    <button type="button" className="flex w-full items-center gap-2 px-4 py-1.5 text-left text-sm hover:bg-hover" onClick={() => onPath(e.path)}>
                      <IconFolder size={14} className="shrink-0 text-accent" />
                      <span className="font-mono text-xs wrap-anywhere">{e.name}</span>
                    </button>
                  ) : (
                    <div className={cx("flex items-center gap-2 px-4 py-1.5 text-sm", !e.video && "text-faint")}>
                      <span className="w-3.5 shrink-0" />
                      <span className="font-mono text-xs wrap-anywhere">{e.name}</span>
                      {e.video ? <Badge tone="info">video</Badge> : null}
                      {e.type === "symlink" ? <Badge>link</Badge> : null}
                    </div>
                  )}
                </li>
              ))}
            </ul>
          )}
          <p className="border-t border-line px-4 py-2 text-xs text-faint">
            {num(q.data.total)} entries, {num(q.data.videos)} video files here{q.data.truncated ? "; the list is cut short at 2000" : ""}.
          </p>
        </>
      )}
    </Card>
  );
}

function refsText(preview: ImportPreview, refs: readonly { aid: number; kind: string; number: number }[]): string {
  const byAid = new Map<number, string[]>();
  for (const r of refs) byAid.set(r.aid, [...(byAid.get(r.aid) ?? []), r.kind === "R" ? String(r.number) : `${r.kind}${r.number}`]);
  return [...byAid].map(([aid, eps]) => `${preview.titles[String(aid)] ?? `AniDB ${aid}`}, episode ${eps.join(", ")}`).join("; ");
}

function choiceValue(c: Choice): string {
  return c.kind === "candidate" ? `candidate:${c.index}` : c.kind;
}

function Row({ preview, row, index, choice, problem, onChoice }: { preview: ImportPreview; row: ImportPreviewFile; index: number; choice: Choice; problem?: string; onChoice: (c: Choice) => void }) {
  const id = `import-row-${index}`;
  return (
    <li className="flex flex-col gap-2 px-4 py-3" aria-labelledby={`${id}-name`} data-testid="import-row">
      <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
        <span id={`${id}-name`} className="min-w-0 font-mono text-xs wrap-anywhere">
          {row.name}
        </span>
        <span className="text-xs text-faint tnum">{bytes(row.size)}</span>
        <StateBadge value={row.status} />
        <Badge help={TIER_WORDS[row.tier]?.text ?? row.tier_label}>{row.tier}</Badge>
        <span className="text-xs text-muted tnum">{percent(row.confidence)} sure</span>
        {row.reason ? <ReasonBadge code={row.reason} family="identification" tone={row.status === "review" ? "warn" : "neutral"} /> : null}
        {row.asset_id !== null ? <Badge tone={row.manual ? "accent" : "neutral"}>{row.manual ? "decided by a person" : `recorded, ${row.current || "no decision"}`}</Badge> : null}
      </div>
      <p className="text-xs text-muted">{row.summary}</p>
      <div className="flex flex-wrap items-end gap-2">
        <Field label="Import as" className="min-w-60 flex-1">
          {(a) => (
            <Select
              {...a}
              value={choiceValue(choice)}
              onChange={(e) => {
                const v = e.target.value;
                if (v === "proposed" || v === "skip") onChoice({ kind: v });
                else if (v === "enter") onChoice({ kind: "enter", aid: "", episodeKind: "R", numbers: row.parsed.episodes.join(", ") });
                else onChoice({ kind: "candidate", index: Number(v.split(":")[1]) });
              }}
            >
              {row.proposed && row.proposed.length > 0 ? <option value="proposed">Kura's reading: {refsText(preview, row.proposed)}</option> : null}
              {row.candidates.map((c, i) => (
                <option key={i} value={`candidate:${i}`}>
                  Candidate: {refsText(preview, c.refs)}
                </option>
              ))}
              <option value="enter">Enter the episodes…</option>
              <option value="skip">Leave out</option>
            </Select>
          )}
        </Field>
        {choice.kind === "enter" ? (
          <>
            <Field label="AniDB anime ID" className="w-36">
              {(a) => <Input {...a} inputMode="numeric" value={choice.aid} onChange={(e) => onChoice({ ...choice, aid: e.target.value.trim() })} />}
            </Field>
            <Field label="Kind" className="w-32">
              {(a) => (
                <Select {...a} value={choice.episodeKind} onChange={(e) => onChoice({ ...choice, episodeKind: e.target.value })}>
                  {KIND_ORDER.map((k) => (
                    <option key={k} value={k}>
                      {KIND_NAMES[k] ?? k}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
            <Field label="Episodes" className="w-36">
              {(a) => <Input {...a} value={choice.numbers} onChange={(e) => onChoice({ ...choice, numbers: e.target.value })} placeholder="1, 2" />}
            </Field>
          </>
        ) : null}
      </div>
      {problem ? (
        <p role="alert" className="text-xs text-danger">
          {problem}
        </p>
      ) : null}
    </li>
  );
}

/** The files of a folder with what Kura reads each as, a choice per file, and the import. */
export function PreviewPanel({ preview, onClose }: { preview: ImportPreview; onClose: () => void }) {
  const client = useQueryClient();
  const rows = preview.files;
  const [choices, setChoices] = useState<Choice[]>(() => rows.map(initialChoice));
  const [aid, setAid] = useState("");
  const [note, setNote] = useState("");
  const [publish, setPublish] = useState(true);
  const [done, setDone] = useState<ImportResult | null>(null);
  const { files, problems } = importFiles(rows, choices);
  const leftOut = rows.length - files.length - problems.size;
  const go = useMutation({
    mutationFn: () =>
      api.post<ImportResult>("/storage/roots/{id}/import", { params: { id: preview.root.id }, body: { path: preview.path, files, publish, ...(note.trim() ? { note: note.trim() } : {}) } }),
    onSuccess: (r) => {
      toast.ok("Files imported", `${num(r.imported.length)} file${r.imported.length === 1 ? "" : "s"}`);
      for (const k of [qk.assets, qk.anime, qk.identifications, qk.dashboard, qk.calendar, qk.monitors, qk.jobs]) void client.invalidateQueries({ queryKey: k });
      setDone(r);
    },
    onError: (e) => toast.error("Nothing was imported", e),
  });
  const set = (i: number, c: Choice) => setChoices((list) => list.map((x, j) => (j === i ? c : x)));

  if (done)
    return (
      <Card>
        <CardHeader title="Imported" />
        <div className="flex flex-col gap-2 p-4 text-sm" data-testid="import-done">
          <p>
            {num(done.imported.length)} file{done.imported.length === 1 ? "" : "s"} recorded as decided by you ({num(done.created)} new), {num(done.left_out)} left out.
          </p>
          <p className="text-muted">
            {done.publish_job_ids.length > 0 ? "A publish is queued, so the library links follow." : "Nothing was published; the links follow at the next publish."} Later scans never replace these decisions; reopening one in Review undoes it.
          </p>
          <div>
            <Button onClick={onClose}>Back to the folder</Button>
          </div>
        </div>
      </Card>
    );

  return (
    <Card>
      <CardHeader
        title={`Preview of ${preview.path || preview.root.name}`}
        description="Nothing is recorded yet. A file Kura cannot decide on its own is left out until you choose what it is."
        actions={
          <Button size="sm" variant="ghost" onClick={onClose}>
            Back to the folder
          </Button>
        }
      />
      <div className="flex flex-wrap items-end gap-2 border-b border-line px-4 py-3">
        <Field label="Same anime for every file left out (AniDB ID)" hint="Each such file becomes its own number as a regular episode of this anime." className="max-w-xs">
          {(a) => <Input {...a} inputMode="numeric" value={aid} onChange={(e) => setAid(e.target.value.trim())} />}
        </Field>
        <Button disabled={!/^[1-9]\d*$/.test(aid)} onClick={() => setChoices((c) => applyAnime(rows, c, aid))}>
          Apply
        </Button>
      </div>
      <ul aria-label="Files" className="divide-y divide-line">
        {rows.map((row, i) => (
          <Row key={row.content_path} preview={preview} row={row} index={i} choice={choices[i] ?? { kind: "skip" }} problem={problems.get(i)} onChoice={(c) => set(i, c)} />
        ))}
      </ul>
      <div className="flex flex-col gap-3 border-t border-line px-4 py-3">
        <Field label="Note (optional)">{(a) => <Textarea {...a} value={note} onChange={(e) => setNote(e.target.value)} maxLength={2000} className="min-h-14" />}</Field>
        <Checkbox label="Publish afterwards" hint="Queues a publish of every presentation, so the library links follow at once." checked={publish} onChange={(e) => setPublish(e.target.checked)} />
        <div className="flex flex-wrap items-center gap-3">
          <p className="text-sm text-muted tnum" aria-live="polite">
            {num(files.length)} to import, {num(leftOut)} left out{problems.size > 0 ? `, ${num(problems.size)} incomplete` : ""}.
          </p>
          <Button
            variant="primary"
            className="ml-auto"
            busy={go.isPending}
            disabled={files.length === 0 || problems.size > 0}
            onClick={() => go.mutate()}
          >
            Import {num(files.length)} file{files.length === 1 ? "" : "s"}
          </Button>
        </div>
      </div>
    </Card>
  );
}

