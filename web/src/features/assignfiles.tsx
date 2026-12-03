/**
 * "Assign files": the episodes of an acquisition's files, chosen in one
 * dialog. Built for usenet packs whose file names are scrambled: the server
 * suggests a pairing from the NZB's order, and only a person's submission
 * confirms anything (POST /acquisitions/{id}/assignment).
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, ApiError } from "../api/client";
import { assignmentQuery, qk } from "../api/queries";
import type { AcquisitionAssignment, AssignmentEpisode, AssignmentFile, AssignmentInput, AssignmentResult } from "../api/types";
import { bytes, cx, KIND_NAMES, num } from "../lib/format";
import { reasonInfo } from "../lib/reasons";
import { Dialog } from "../ui/Dialog";
import { IconChevronDown, IconChevronUp } from "../ui/icons";
import { Badge, Button, Checkbox, ErrorState, Field, Input, Loading, Select } from "../ui/primitives";
import { toast } from "../ui/Toast";

type Ref = { aid: number; kind: AssignmentEpisode["kind"]; number: number };

export const refKey = (r: Ref): string => `${r.aid}:${r.kind}:${r.number}`;

function parseKey(key: string): Ref {
  const [aid, kind, number] = key.split(":");
  return { aid: Number(aid), kind: kind as Ref["kind"], number: Number(number) };
}

function episodeName(e: { kind: string; number: number; title?: string | null }): string {
  const base = e.kind === "R" ? `Episode ${e.number}` : `${KIND_NAMES[e.kind] ?? e.kind} ${e.number}`;
  return e.title ? `${base} · ${e.title}` : base;
}

const ORDER_BASIS: Record<string, string> = {
  nzb: "in the NZB's order",
  nzb_partial: "partly in the NZB's order",
  name: "by file name",
};

/** The files in the order they are shown, with the episode chosen for each ("" = none). */
interface Plan {
  order: number[];
  choice: Record<number, string>;
}

/** The request body for a plan: only the files with an episode chosen. */
export function planInput(plan: Plan): AssignmentInput["assignments"] {
  return plan.order.filter((id) => plan.choice[id]).map((id) => ({ asset_id: id, episodes: [parseKey(plan.choice[id] ?? "")] }));
}

/** The episode keys chosen for more than one file. */
export function duplicateKeys(plan: Plan): Set<string> {
  const seen = new Map<string, number>();
  for (const id of plan.order) {
    const k = plan.choice[id];
    if (k) seen.set(k, (seen.get(k) ?? 0) + 1);
  }
  return new Set([...seen].filter(([, n]) => n > 1).map(([k]) => k));
}

/** The suggestion applied: its files first in its order, each with its episode; the others keep theirs. */
export function fillSuggested(plan: Plan, data: AcquisitionAssignment): Plan {
  const pairs = data.suggestion.pairs;
  const first = pairs.map((p) => p.asset_id);
  const choice = { ...plan.choice };
  for (const p of pairs) {
    const e = p.episodes[0];
    if (e) choice[p.asset_id] = refKey(e);
  }
  return { order: [...first, ...plan.order.filter((id) => !first.includes(id))], choice };
}

/** Moves a file one place; the episode stays with the place, so the two files swap episodes. */
export function moveFile(plan: Plan, index: number, by: -1 | 1): Plan {
  const j = index + by;
  if (j < 0 || j >= plan.order.length) return plan;
  const order = [...plan.order];
  const a = order[index] as number;
  const b = order[j] as number;
  order[index] = b;
  order[j] = a;
  const choice = { ...plan.choice, [a]: plan.choice[b] ?? "", [b]: plan.choice[a] ?? "" };
  return { order, choice };
}

function FileStatus({ f }: { f: AssignmentFile }) {
  if (f.decided_by_person) return <Badge tone="accent">decided by a person</Badge>;
  if (f.auto_identified) return <Badge tone="ok">identified</Badge>;
  return <Badge tone="warn">in review</Badge>;
}

/** Which assignment an error field belongs to: "assignments[2].episodes[0]" → 2. */
function fieldIndex(key: string): number | null {
  const m = /^assignments\[(\d+)\]/.exec(key);
  return m ? Number(m[1]) : null;
}

export function AssignFilesDialog({ acquisitionId, onClose, onDone }: { acquisitionId: number; onClose: () => void; onDone?: () => void }) {
  const client = useQueryClient();
  const [include, setInclude] = useState(false);
  const q = useQuery(assignmentQuery(acquisitionId, include));
  const [edited, setEdited] = useState<Plan | null>(null);
  const [note, setNote] = useState("");
  const [preview, setPreview] = useState<{ sig: string; result: AssignmentResult } | null>(null);

  const data = q.data;
  const files = data?.files ?? [];
  const byId = new Map(files.map((f) => [f.asset_id, f]));
  // The plan starts with the files as listed and no episode chosen; files
  // the list gains later (the "include" switch does not change the files)
  // are added at the end.
  const base: Plan = edited ?? { order: files.map((f) => f.asset_id), choice: {} };
  const plan: Plan = { order: [...base.order.filter((id) => byId.has(id)), ...files.map((f) => f.asset_id).filter((id) => !base.order.includes(id))], choice: base.choice };
  const assignments = planInput(plan);
  const dups = duplicateKeys(plan);
  const sig = JSON.stringify(assignments);
  const current = preview && preview.sig === sig ? preview.result : null;

  const run = useMutation({
    mutationFn: (dryRun: boolean) =>
      api.post<AssignmentResult>("/acquisitions/{id}/assignment", {
        params: { id: acquisitionId },
        body: { assignments, dry_run: dryRun, ...(note.trim() ? { note: note.trim() } : {}) },
      }),
    onSuccess: (result, dryRun) => {
      if (dryRun) {
        setPreview({ sig, result });
        return;
      }
      const left = result.unchanged > 0 ? `${num(result.unchanged)} already so` : undefined;
      toast.ok(`${num(result.confirmed)} file${result.confirmed === 1 ? "" : "s"} confirmed`, left);
      for (const key of [qk.identifications, qk.acquisitions, qk.dashboard, qk.anime, qk.assets, qk.jobs]) void client.invalidateQueries({ queryKey: key });
      onDone?.();
      onClose();
    },
  });
  const fields = run.error instanceof ApiError ? run.error.fields : {};
  const rowErrors = new Map<number, string[]>();
  const otherErrors: string[] = [];
  for (const [k, v] of Object.entries(fields)) {
    const i = fieldIndex(k);
    const id = i === null ? undefined : assignments[i]?.asset_id;
    if (id === undefined) otherErrors.push(`${k}: ${v}`);
    else rowErrors.set(id, [...(rowErrors.get(id) ?? []), v]);
  }

  const update = (next: Plan) => {
    setEdited(next);
    run.reset();
  };
  const suggestion = data?.suggestion;
  const suggestionWhy = suggestion && !suggestion.available && suggestion.reason ? reasonInfo(suggestion.reason, "assignment") : null;
  const ready = assignments.length > 0 && dups.size === 0;

  return (
    <Dialog
      open
      onClose={onClose}
      size="xl"
      title="Assign files to episodes"
      description={data ? `${data.anime_title || `AniDB ${data.aid}`} · ${num(files.length)} video file${files.length === 1 ? "" : "s"}` : undefined}
      footer={
        <>
          <p className="mr-auto basis-full text-xs text-faint sm:basis-auto">
            {current ? "The preview matches your choices." : "Preview first: confirming is possible once the preview matches your choices."}
          </p>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button disabled={!ready} busy={run.isPending && run.variables === true} onClick={() => run.mutate(true)}>
            Preview
          </Button>
          <Button variant="primary" disabled={!ready || !current || current.would_confirm === 0} busy={run.isPending && run.variables === false} onClick={() => run.mutate(false)}>
            {current ? `Confirm ${num(current.would_confirm)} file${current.would_confirm === 1 ? "" : "s"}` : "Confirm"}
          </Button>
        </>
      }
    >
      {q.isPending ? (
        <Loading />
      ) : q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      ) : files.length === 0 ? (
        <p className="text-sm text-muted">This acquisition brought in no video file.</p>
      ) : (
        <div className="flex flex-col gap-4">
          <p className="text-sm text-muted">
            Choose the episode of each file. What you confirm here is recorded as your decision, file by file, exactly as if you had assigned each one in Review; Kura never changes it on its own. Moving a
            file up or down swaps its episode with its neighbour&apos;s.
          </p>

          <section aria-label="Suggestion" className="flex flex-col gap-2 rounded-md border border-line p-3">
            <div className="flex flex-wrap items-center gap-2">
              <Button
                disabled={!suggestion?.available}
                onClick={() => data && update(fillSuggested(plan, data))}
                className="h-11 sm:h-8.5"
              >
                Fill in suggested order
              </Button>
              {suggestion?.available && suggestion.order_basis ? <span className="text-xs text-faint">Files {ORDER_BASIS[suggestion.order_basis] ?? suggestion.order_basis}, episodes by number.</span> : null}
            </div>
            <p className="text-xs text-muted" data-testid="assign-suggestion">
              {suggestionWhy ? <strong className="font-medium">{suggestionWhy.label}: </strong> : null}
              {suggestion?.message}
            </p>
            <Checkbox
              label="Include files that already have episodes"
              hint="Files you decided before, and files Kura placed on its own, are listed either way; this puts them into the suggestion too."
              checked={include}
              onChange={(e) => {
                setInclude(e.target.checked);
                run.reset();
              }}
            />
          </section>

          <ol className="flex flex-col divide-y divide-line rounded-md border border-line" aria-label="Files">
            {plan.order.map((id, i) => {
              const f = byId.get(id);
              if (!f) return null;
              const key = plan.choice[id] ?? "";
              const known = [...(data?.episodes ?? []), ...(data?.other_episodes ?? [])].some((e) => refKey(e) === key);
              const errs = rowErrors.get(id);
              return (
                <li key={id} className="flex flex-col gap-2 p-3 sm:grid sm:grid-cols-[minmax(0,1fr)_minmax(0,16rem)_auto] sm:items-center sm:gap-3" data-testid="assign-row">
                  <div className="min-w-0">
                    <p className="font-mono text-xs wrap-anywhere">
                      <span className="mr-2 text-faint tnum">{i + 1}.</span>
                      {f.name}
                    </p>
                    <p className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted">
                      <span className="tnum">{bytes(f.size)}</span>
                      <span className="tnum">{f.nzb_position !== null ? `NZB #${f.nzb_position}` : "not in the NZB's list"}</span>
                      <FileStatus f={f} />
                      {f.episodes.length > 0 ? <span>now {f.episodes.map((e) => e.label).join(", ")}</span> : null}
                    </p>
                  </div>
                  <Select
                    aria-label={`Episode for ${f.name}`}
                    value={key}
                    onChange={(e) => update({ order: plan.order, choice: { ...plan.choice, [id]: e.target.value } })}
                    className={cx("h-11 w-full sm:h-8.5", dups.has(key) && "border-danger")}
                    aria-invalid={dups.has(key) || errs !== undefined}
                  >
                    <option value="">{f.in_review ? "Choose an episode" : "Leave as it is"}</option>
                    {!known && key ? <option value={key}>{key}</option> : null}
                    <optgroup label="Grabbed for">
                      {(data?.episodes ?? []).map((e) => (
                        <option key={refKey(e)} value={refKey(e)}>
                          {episodeName(e)}
                        </option>
                      ))}
                    </optgroup>
                    {(data?.other_episodes ?? []).length > 0 ? (
                      <optgroup label="Other episodes of this anime">
                        {(data?.other_episodes ?? []).map((e) => (
                          <option key={refKey(e)} value={refKey(e)}>
                            {episodeName(e)}
                          </option>
                        ))}
                      </optgroup>
                    ) : null}
                  </Select>
                  <div className="flex gap-2">
                    <Button aria-label={`Move ${f.name} up`} disabled={i === 0} onClick={() => update(moveFile(plan, i, -1))} className="h-11 w-11 px-0 sm:h-8.5 sm:w-8.5" icon={<IconChevronUp />} />
                    <Button aria-label={`Move ${f.name} down`} disabled={i === plan.order.length - 1} onClick={() => update(moveFile(plan, i, 1))} className="h-11 w-11 px-0 sm:h-8.5 sm:w-8.5" icon={<IconChevronDown />} />
                  </div>
                  {dups.has(key) ? <p className="text-xs text-danger sm:col-span-3">This episode is chosen for another file too. One episode goes to one file.</p> : null}
                  {errs ? (
                    <p role="alert" className="text-xs text-danger sm:col-span-3">
                      {errs.join(" ")}
                    </p>
                  ) : null}
                </li>
              );
            })}
          </ol>

          <Field label="Note (optional)" hint="Kept with each decision." error={fields.note}>
            {(a) => <Input {...a} value={note} onChange={(e) => setNote(e.target.value)} maxLength={2000} />}
          </Field>

          <section aria-label="Summary" className="text-sm" data-testid="assign-summary">
            {assignments.length === 0 ? (
              <p className="text-muted">No episode chosen yet.</p>
            ) : (
              <p>
                {num(assignments.length)} file{assignments.length === 1 ? "" : "s"} will be confirmed as your decision
                {plan.order.length > assignments.length ? `; ${num(plan.order.length - assignments.length)} left as they are` : ""}.
                {dups.size > 0 ? <span className="text-danger"> Some episodes are chosen twice: fix them before the preview.</span> : null}
              </p>
            )}
          </section>

          {otherErrors.length > 0 ? (
            <p role="alert" className="text-sm text-danger wrap-anywhere">
              {otherErrors.join("; ")}
            </p>
          ) : null}
          {run.error && Object.keys(fields).length === 0 ? <ErrorState error={run.error} title="The request failed" /> : null}

          {current ? (
            <section aria-label="Preview" className="flex flex-col gap-2" data-testid="assign-preview">
              <h3 className="flex flex-wrap items-baseline gap-x-3 text-sm font-semibold">
                Preview
                <span className="font-normal text-ok tnum">{num(current.would_confirm)} would be confirmed</span>
                {current.unchanged > 0 ? <span className="font-normal text-muted tnum">{num(current.unchanged)} already so</span> : null}
              </h3>
              <div className="rounded-md border border-line">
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
                          {it.name}
                        </td>
                        <td data-label="Becomes">
                          {it.label}
                          {it.warnings.map((w) => (
                            <p key={w} className="text-xs text-warn">
                              {w}
                            </p>
                          ))}
                        </td>
                        <td data-label="Now">
                          {it.change === "unchanged" ? (
                            <span className="text-faint">already so</span>
                          ) : it.previous ? (
                            <span className="inline-flex flex-wrap items-center gap-1.5">
                              {it.previous.status}
                              {it.previous.manual ? <Badge tone="accent">{it.change === "replace_decision" ? "replaces your decision" : "manual"}</Badge> : null}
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
      )}
    </Dialog>
  );
}
