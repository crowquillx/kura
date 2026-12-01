import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useState } from "react";
import { api, ApiError, request } from "../api/client";
import { presentationsQuery, qk } from "../api/queries";
import type { Enqueued, Plan, Presentation, PresentationMode, PresentationShow } from "../api/types";
import { cx, humanize, num, percent } from "../lib/format";
import { Dialog } from "../ui/Dialog";
import { IconAlert, IconPlus } from "../ui/icons";
import { Badge, Button, EmptyState, ErrorState, Field, Input, Loading, Select, StateBadge } from "../ui/primitives";
import { toast } from "../ui/Toast";

/** The API refuses a plan that removes more than this share of the published links unless forced. */
export const REMOVE_GATE = 0.2;

export function forcePhrase(name: string): string {
  return `force publish ${name}`;
}

/** The modes the server has. The first is the one it uses when a new presentation names none. */
export const MODES: { value: PresentationMode; label: string; explanation: string }[] = [
  { value: "franchise", label: "Franchise", explanation: "One show per franchise, one season per AniDB anime." },
  { value: "anidb", label: "AniDB", explanation: "One show per AniDB anime." },
];

export function modeLabel(mode: string): string {
  return MODES.find((m) => m.value === mode)?.label ?? mode;
}

export function PresentationForm({ presentation, onSaved, onCancel }: { presentation?: Presentation | undefined; onSaved?: (p: Presentation) => void; onCancel?: () => void }) {
  const client = useQueryClient();
  const [name, setName] = useState(presentation?.name ?? "anidb");
  const [rootPath, setRootPath] = useState(presentation?.root_path ?? "");
  const [mode, setMode] = useState<PresentationMode>("franchise");
  const save = useMutation({
    mutationFn: () => {
      const body = { name: name.trim(), root_path: rootPath.trim() };
      if (presentation) return api.patch<Presentation>("/presentations/{id}", { params: { id: presentation.id }, body });
      return api.post<Presentation>("/presentations", { body: { ...body, mode } });
    },
    onSuccess: (p) => {
      toast.ok(presentation ? "Presentation saved" : "Presentation created", p.name);
      void client.invalidateQueries({ queryKey: qk.presentations });
      onSaved?.(p);
    },
  });
  const fields = save.error instanceof ApiError ? save.error.fields : {};
  const other = save.error && Object.keys(fields).length === 0 ? save.error : null;
  function submit(e: FormEvent) {
    e.preventDefault();
    save.mutate();
  }
  return (
    <form onSubmit={submit} className="flex flex-col gap-3" aria-label={presentation ? `Edit presentation ${presentation.name}` : "Create presentation"}>
      <Field label="Name" error={fields.name}>
        {(a) => <Input {...a} value={name} onChange={(e) => setName(e.target.value)} required autoComplete="off" data-autofocus="" />}
      </Field>
      <Field
        label="Root path"
        hint="An existing directory on local disk. It must not contain, or lie inside, a storage root. The root can move only while nothing is published under it."
        error={fields.root_path}
      >
        {(a) => <Input {...a} value={rootPath} onChange={(e) => setRootPath(e.target.value)} required placeholder="/srv/kura/library" className="font-mono" />}
      </Field>
      {presentation ? (
        <p className="text-xs text-faint">
          Mode: {modeLabel(presentation.mode)}. {MODES.find((m) => m.value === presentation.mode)?.explanation} The mode is chosen when a presentation is created.
        </p>
      ) : (
        <Field
          label="Mode"
          hint={
            <>
              {MODES.map((m) => (
                <span key={m.value} className="block">
                  {m.label}: {m.explanation}
                </span>
              ))}
            </>
          }
          error={fields.mode}
        >
          {(a) => (
            <Select {...a} value={mode} onChange={(e) => setMode(e.target.value as PresentationMode)}>
              {MODES.map((m, i) => (
                <option key={m.value} value={m.value}>
                  {i === 0 ? `${m.label} (default)` : m.label}
                </option>
              ))}
            </Select>
          )}
        </Field>
      )}
      {other ? <ErrorState error={other} title="The presentation was not saved" /> : null}
      <div className="flex justify-end gap-2">
        {onCancel ? (
          <Button variant="ghost" onClick={onCancel}>
            Cancel
          </Button>
        ) : null}
        <Button type="submit" variant="primary" busy={save.isPending}>
          {presentation ? "Save" : "Create presentation"}
        </Button>
      </div>
    </form>
  );
}

function Count({ label, value, tone }: { label: string; value: number; tone?: "warn" | "danger" }) {
  return (
    <div className="rounded-md border border-line bg-raised px-3 py-2">
      <p className="text-xs text-faint">{label}</p>
      <p className={cx("text-lg font-semibold tnum", value > 0 && tone === "warn" && "text-warn", value > 0 && tone === "danger" && "text-danger")}>
        {num(value)}
      </p>
    </div>
  );
}

function Section({ title, total, shown, children }: { title: string; total: number; shown: number; children: React.ReactNode }) {
  return (
    <section aria-label={title} className="flex flex-col gap-2">
      <h3 className="flex items-baseline gap-2 text-sm font-semibold">
        {title}
        <span className="text-xs font-normal text-faint tnum">
          {total > shown ? `${num(shown)} of ${num(total)} shown` : num(total)}
        </span>
      </h3>
      {children}
    </section>
  );
}

const OP_TONE: Record<string, "ok" | "danger" | "info" | "neutral" | "warn"> = {
  create_link: "ok",
  mkdir: "neutral",
  write_file: "info",
  remove_link: "danger",
  rmdir: "danger",
  remove_file: "danger",
  retarget: "warn",
  rename: "warn",
};

interface ShowGroup<T> {
  showId: number;
  show: string;
  rows: T[];
}

/** Rows of the plan grouped per show, in the order the plan lists the shows. */
function byShow<T extends { show_id: number; show: string }>(rows: T[]): ShowGroup<T>[] {
  const groups = new Map<string, ShowGroup<T>>();
  for (const r of rows) {
    const key = `${r.show_id}:${r.show}`;
    const g = groups.get(key);
    if (g) g.rows.push(r);
    else groups.set(key, { showId: r.show_id, show: r.show, rows: [r] });
  }
  return [...groups.values()];
}

const SHOW_ACTIONS = {
  renumber: { label: "Renumber this show", done: "Seasons renumbered", failed: "The show was not renumbered" },
  rename: { label: "Rename from metadata", done: "Names taken from metadata", failed: "The show was not renamed" },
} as const;

/** One explicit change to a stored show, behind a confirm step. It changes the stored layout only. */
function ShowAction({ presentationId, showId, show, action, onChanged }: { presentationId: number; showId: number; show: string; action: keyof typeof SHOW_ACTIONS; onChanged: () => void }) {
  const [confirming, setConfirming] = useState(false);
  const text = SHOW_ACTIONS[action];
  const run = useMutation({
    // These paths are not in the generated schema yet, so the call goes through `request`.
    mutationFn: () => request<PresentationShow>("post", `/presentations/{id}/shows/{show_id}/${action}`, { params: { id: presentationId, show_id: showId } }),
    onSuccess: (s) => {
      toast.ok(text.done, s.title);
      setConfirming(false);
      onChanged();
    },
    onError: (e) => toast.error(text.failed, e),
  });
  if (!confirming) {
    return (
      <Button size="sm" onClick={() => setConfirming(true)}>
        {text.label}
      </Button>
    );
  }
  return (
    <div role="group" aria-label={`${text.label}: ${show}`} className="flex flex-wrap items-center gap-2 rounded-md border border-warn/30 bg-warn-soft p-2 text-xs">
      <p className="min-w-0 flex-1 basis-60">This changes the stored layout of this show. Nothing moves on disk now: the links move at the next publish.</p>
      <Button size="sm" variant="ghost" onClick={() => setConfirming(false)} disabled={run.isPending}>
        Cancel
      </Button>
      <Button size="sm" variant="primary" busy={run.isPending} onClick={() => run.mutate()}>
        Confirm
      </Button>
    </div>
  );
}

function ShowGroupCard({ show, stored, action, children }: { show: string; stored: boolean; action: React.ReactNode; children: React.ReactNode }) {
  return (
    <li className="flex flex-col gap-2 rounded-md border border-line p-2.5 text-xs" data-testid="plan-show-group">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="min-w-0 text-sm font-medium wrap-anywhere">{show}</p>
        {stored ? action : <span className="text-faint">Not stored yet: publish first.</span>}
      </div>
      {children}
    </li>
  );
}

/**
 * A dry-run plan: what a publish would do. Takes the plan as data. With
 * `onLayoutChanged` it also offers the explicit layout actions (renumber,
 * rename) and calls it after one succeeded, so the caller can plan again.
 */
export function PlanPreview({ plan, onLayoutChanged }: { plan: Plan; onLayoutChanged?: (() => void) | undefined }) {
  const outOfOrder = byShow(plan.out_of_order_seasons);
  const titleChanges = byShow(plan.title_changes);
  const pid = plan.presentation.id;
  const counts = Object.entries(plan.op_counts).sort((a, b) => b[1] - a[1]);
  const overGate = plan.remove_fraction > REMOVE_GATE;
  const unpublished = Object.entries(plan.unpublished_kinds ?? {});
  const mounts = Object.entries(plan.mounts ?? {});
  return (
    <div className="flex flex-col gap-5" data-testid="plan-preview">
      <p className="text-sm text-muted">
        A dry run. Nothing on disk or in the database was changed. The published tree would hold{" "}
        <strong className="text-fg tnum">{num(plan.desired.links)}</strong> links in{" "}
        <strong className="text-fg tnum">{num(plan.desired.shows)}</strong> shows.
        {plan.new_shows.length > 0 || plan.new_seasons.length > 0 ? (
          <span data-testid="plan-new-layout">
            {" "}
            {[
              plan.new_shows.length > 0 ? `${num(plan.new_shows.length)} new ${plan.new_shows.length === 1 ? "show" : "shows"}` : "",
              plan.new_seasons.length > 0 ? `${num(plan.new_seasons.length)} ${plan.new_seasons.length === 1 ? "season" : "seasons"}` : "",
            ]
              .filter(Boolean)
              .join(" and ")}{" "}
            will be assigned.
          </span>
        ) : null}
      </p>

      {overGate ? (
        <div role="alert" className="flex items-start gap-2 rounded-md border border-danger/30 bg-danger-soft p-3 text-sm">
          <IconAlert className="mt-0.5 shrink-0 text-danger" />
          <p>
            This plan removes <strong className="tnum">{num(plan.removals)}</strong> links,{" "}
            <strong className="tnum">{percent(plan.remove_fraction)}</strong> of the{" "}
            <span className="tnum">{num(plan.owned_links)}</span> published. A publish is refused above{" "}
            {percent(REMOVE_GATE)} unless it is forced.
          </p>
        </div>
      ) : null}

      <section aria-label="Operation counts" className="flex flex-col gap-2">
        <h3 className="flex items-baseline gap-2 text-sm font-semibold">
          Operations <span className="text-xs font-normal text-faint tnum">{num(plan.ops_total)}</span>
        </h3>
        {counts.length === 0 ? (
          <p className="text-sm text-muted">Nothing to do: the published tree already matches.</p>
        ) : (
          <ul className="grid grid-cols-2 gap-2 sm:grid-cols-4" data-testid="plan-op-counts">
            {counts.map(([kind, n]) => (
              <li key={kind} className="rounded-md border border-line bg-raised px-3 py-2">
                <p className="text-xs text-faint">{humanize(kind)}</p>
                <p className="text-lg font-semibold tnum" data-op={kind}>
                  {num(n)}
                </p>
              </li>
            ))}
          </ul>
        )}
      </section>

      <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
        <Count label="Removals" value={plan.removals} tone={overGate ? "danger" : "warn"} />
        <Count label="Held operations" value={plan.held_total} tone="warn" />
        <Count label="Foreign files" value={plan.foreign_total} tone="warn" />
        <Count label="Conflicts" value={plan.conflicts_total} tone="danger" />
        <Count label="Drifted entries" value={plan.drifted_total} tone="warn" />
        <Count label="Episodes with alternates" value={plan.alternates_total} />
        <Count label="Missing, link kept" value={plan.missing_kept} tone="warn" />
        <Count label="Missing, grace expired" value={plan.missing_expired} tone="danger" />
      </div>

      {mounts.length > 0 ? (
        <p className="flex flex-wrap items-center gap-2 text-sm">
          <span className="text-faint">Mounts</span>
          {mounts.map(([name, health]) => (
            <span key={name} className="inline-flex items-center gap-1">
              {name} <StateBadge value={health} />
            </span>
          ))}
        </p>
      ) : null}

      {plan.ops_sample.length > 0 ? (
        <Section title="Sample operations" total={plan.ops_total} shown={plan.ops_sample.length}>
          <ul className="max-h-72 overflow-y-auto rounded-md border border-line text-xs" data-testid="plan-ops-sample">
            {plan.ops_sample.map((op, i) => (
              <li key={i} className="flex items-start gap-2 border-b border-line px-2.5 py-1.5 last:border-b-0">
                <Badge tone={OP_TONE[op.kind] ?? "neutral"} className="mt-px">
                  {op.kind.replace(/_/g, " ")}
                </Badge>
                <span className="min-w-0 font-mono wrap-anywhere">
                  {op.old_rel_path ? <span className="text-faint">{op.old_rel_path} → </span> : null}
                  {op.rel_path}
                  {op.target ? <span className="block text-faint">→ {op.target}</span> : null}
                </span>
              </li>
            ))}
          </ul>
        </Section>
      ) : null}

      {plan.held_total > 0 ? (
        <Section title="Held operations" total={plan.held_total} shown={plan.held_sample.length}>
          <p className="text-xs text-muted">Not applied while the mount behind the target is not healthy.</p>
          <ul className="rounded-md border border-line text-xs" data-testid="plan-held">
            {plan.held_sample.map((h, i) => (
              <li key={i} className="flex items-start gap-2 border-b border-line px-2.5 py-1.5 last:border-b-0">
                <Badge tone="warn">{h.kind.replace(/_/g, " ")}</Badge>
                <span className="min-w-0 font-mono wrap-anywhere">{h.rel_path}</span>
                <StateBadge value={h.health} className="ml-auto" />
              </li>
            ))}
          </ul>
        </Section>
      ) : null}

      {plan.foreign_total > 0 ? (
        <Section title="Foreign files" total={plan.foreign_total} shown={plan.foreign_sample.length}>
          <p className="text-xs text-muted">Entries under the presentation root that Kura did not write. They are left alone.</p>
          <ul className="rounded-md border border-line text-xs" data-testid="plan-foreign">
            {plan.foreign_sample.map((f, i) => (
              <li key={i} className="flex items-start gap-2 border-b border-line px-2.5 py-1.5 last:border-b-0">
                <Badge>{f.type}</Badge>
                <span className="min-w-0 font-mono wrap-anywhere">{f.rel_path}</span>
              </li>
            ))}
          </ul>
        </Section>
      ) : null}

      {[
        ["Conflicts", plan.conflicts_total, plan.conflicts] as const,
        ["Drifted entries", plan.drifted_total, plan.drifted] as const,
      ].map(([title, total, list]) =>
        total > 0 ? (
          <Section key={title} title={title} total={total} shown={list.length}>
            <ul className="rounded-md border border-line text-xs">
              {list.map((c, i) => (
                <li key={i} className="border-b border-line px-2.5 py-1.5 last:border-b-0">
                  <span className="font-mono wrap-anywhere">{c.rel_path}</span>
                  <span className="block text-muted">{c.reason}</span>
                </li>
              ))}
            </ul>
          </Section>
        ) : null,
      )}

      {outOfOrder.length > 0 ? (
        <Section title="Seasons out of airing order" total={plan.out_of_order_seasons.length} shown={plan.out_of_order_seasons.length}>
          <p className="text-xs text-muted">
            An anime that joined a show later was appended, so that published seasons keep their numbers. Renumbering puts the seasons of a show in first-airing order.
          </p>
          <ul className="flex flex-col gap-2" data-testid="plan-out-of-order">
            {outOfOrder.map((g) => (
              <ShowGroupCard
                key={`${g.showId}:${g.show}`}
                show={g.show}
                stored={g.showId !== 0}
                action={onLayoutChanged ? <ShowAction presentationId={pid} showId={g.showId} show={g.show} action="renumber" onChanged={onLayoutChanged} /> : null}
              >
                <ul className="flex flex-col gap-1">
                  {g.rows.map((r) => (
                    <li key={r.anime_id} className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
                      <span className="tnum">Season {r.season}</span>
                      <span className="min-w-0 wrap-anywhere">{r.title}</span>
                      <span className={cx("tnum", r.season === r.chronological_position ? "text-faint" : "text-warn")}>airing order {r.chronological_position}</span>
                    </li>
                  ))}
                </ul>
              </ShowGroupCard>
            ))}
          </ul>
        </Section>
      ) : null}

      {titleChanges.length > 0 ? (
        <Section title="Names changed in metadata" total={plan.title_changes.length} shown={plan.title_changes.length}>
          <p className="text-xs text-muted">Stored names are kept as they were published. These differ from what the metadata gives now.</p>
          <ul className="flex flex-col gap-2" data-testid="plan-title-changes">
            {titleChanges.map((g) => (
              <ShowGroupCard
                key={`${g.showId}:${g.show}`}
                show={g.show}
                stored={g.showId !== 0}
                action={onLayoutChanged ? <ShowAction presentationId={pid} showId={g.showId} show={g.show} action="rename" onChanged={onLayoutChanged} /> : null}
              >
                <ul className="flex flex-col gap-1">
                  {g.rows.map((r, i) => (
                    <li key={i} className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
                      <Badge>{r.what}</Badge>
                      <span className="min-w-0 wrap-anywhere">
                        <span className="text-faint">{r.stored} → </span>
                        {r.current}
                      </span>
                    </li>
                  ))}
                </ul>
              </ShowGroupCard>
            ))}
          </ul>
        </Section>
      ) : null}

      {plan.alternates_total > 0 ? (
        <Section title="Alternates" total={plan.alternates_total} shown={plan.alternates.length}>
          <p className="text-xs text-muted">Episodes with more than one usable file. One is published; the others stay as alternates.</p>
          <ul className="rounded-md border border-line text-xs" data-testid="plan-alternates">
            {plan.alternates.map((a, i) => (
              <li key={i} className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-line px-2.5 py-1.5 last:border-b-0 tnum">
                <span>
                  aid {a.aid} · ep {a.episodes}
                </span>
                <span className="text-muted">published asset {a.published_asset}</span>
                <span className="text-faint">alternates {a.alternate_assets.join(", ")}</span>
              </li>
            ))}
          </ul>
        </Section>
      ) : null}

      <section aria-label="Unpublished kinds" className="flex flex-col gap-2">
        <h3 className="text-sm font-semibold">Unpublished kinds</h3>
        {unpublished.length === 0 ? (
          <p className="text-sm text-muted">Every identified episode has a place in this tree.</p>
        ) : (
          <>
            <p className="text-xs text-muted">Identified episodes of kinds this presentation does not publish yet.</p>
            <ul className="flex flex-wrap gap-2" data-testid="plan-unpublished">
              {unpublished.map(([kind, n]) => (
                <li key={kind}>
                  <Badge tone="warn">
                    {kind} · {num(n)}
                  </Badge>
                </li>
              ))}
            </ul>
          </>
        )}
      </section>

      {plan.notes.length > 0 || plan.provisional_anime_skipped > 0 || plan.mount_unavailable_kept > 0 ? (
        <section aria-label="Notes" className="flex flex-col gap-1 text-xs text-muted">
          <h3 className="text-sm font-semibold text-fg">Notes</h3>
          {plan.provisional_anime_skipped > 0 ? <p>{num(plan.provisional_anime_skipped)} provisional anime skipped.</p> : null}
          {plan.mount_unavailable_kept > 0 ? <p>{num(plan.mount_unavailable_kept)} links kept while their mount is unavailable.</p> : null}
          {plan.notes.map((n, i) => (
            <p key={i} className="wrap-anywhere">
              aid {n.aid}, asset {n.asset_id}: {n.what}
            </p>
          ))}
        </section>
      ) : null}
    </div>
  );
}

/** Plan a presentation, show the preview, then publish; force needs the typed phrase. */
export function PlanDialog({ presentation, onClose }: { presentation: Presentation; onClose: () => void }) {
  const client = useQueryClient();
  const plan = useQuery({
    queryKey: [...qk.presentations, "plan", presentation.id],
    queryFn: () => api.post<Plan>("/presentations/{id}/plan", { params: { id: presentation.id } }),
    staleTime: 0,
    gcTime: 0,
    retry: false,
  });
  const [typed, setTyped] = useState("");
  const phrase = forcePhrase(presentation.name);
  const needsForce = (plan.data?.remove_fraction ?? 0) > REMOVE_GATE;
  const publish = useMutation({
    mutationFn: () =>
      api.post<Enqueued>("/presentations/{id}/publish", {
        params: { id: presentation.id },
        body: needsForce ? { force: true, confirm: typed } : {},
      }),
    onSuccess: (r) => {
      toast.ok(r.created ? "Publish queued" : "A publish is already queued", `Job ${r.job_id}`);
      void client.invalidateQueries({ queryKey: qk.jobs });
      onClose();
    },
    onError: (e) => toast.error("The publish was not queued", e),
  });
  const nothing = plan.data ? plan.data.ops_total === 0 : false;
  return (
    <Dialog
      open
      onClose={onClose}
      size="lg"
      title={`Publish plan: ${presentation.name}`}
      description={<span className="font-mono wrap-anywhere">{presentation.root_path}</span>}
      footer={
        <>
          {needsForce ? (
            <div className="mr-auto flex min-w-0 flex-1 flex-col gap-1">
              <label htmlFor="force-confirm" className="text-xs text-muted">
                To lift the removal gate, type <code className="text-fg">{phrase}</code>
              </label>
              <Input id="force-confirm" value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" spellCheck={false} />
            </div>
          ) : null}
          <Button variant="ghost" onClick={onClose}>
            Close
          </Button>
          <Button onClick={() => void plan.refetch()} busy={plan.isFetching}>
            Plan again
          </Button>
          <Button
            variant={needsForce ? "danger" : "primary"}
            disabled={!plan.data || nothing || (needsForce && typed !== phrase)}
            busy={publish.isPending}
            onClick={() => publish.mutate()}
          >
            {needsForce ? "Force publish" : "Publish"}
          </Button>
        </>
      }
    >
      {plan.isPending ? (
        <Loading label="Planning" />
      ) : plan.isError ? (
        <ErrorState error={plan.error} retry={() => void plan.refetch()} title="The plan could not be made" />
      ) : (
        <PlanPreview plan={plan.data} onLayoutChanged={() => void plan.refetch()} />
      )}
    </Dialog>
  );
}

export function PresentationManager() {
  const q = useQuery(presentationsQuery);
  const [editing, setEditing] = useState<Presentation | "new" | null>(null);
  const [planning, setPlanning] = useState<Presentation | null>(null);
  if (q.isPending) return <Loading />;
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  return (
    <div className="flex flex-col gap-3">
      <div className="flex justify-end">
        <Button icon={<IconPlus />} onClick={() => setEditing("new")}>
          Add presentation
        </Button>
      </div>
      {q.data.items.length === 0 ? (
        <EmptyState title="No presentations">
          A presentation is the tree of links Kura publishes for the media server. Create one, then preview its plan.
        </EmptyState>
      ) : (
        <ul className="flex flex-col gap-3">
          {q.data.items.map((p) => (
            <li key={p.id} className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line bg-surface p-4" data-testid={`presentation-${p.name}`}>
              <div className="min-w-0">
                <p className="flex items-center gap-2">
                  <span className="font-semibold">{p.name}</span>
                  <Badge tone="accent" title={MODES.find((m) => m.value === p.mode)?.explanation}>
                    {modeLabel(p.mode)} mode
                  </Badge>
                </p>
                <p className="mt-1 font-mono text-xs text-muted wrap-anywhere">{p.root_path}</p>
              </div>
              <div className="flex gap-2">
                <Button size="sm" onClick={() => setEditing(p)}>
                  Edit
                </Button>
                <Button size="sm" variant="primary" onClick={() => setPlanning(p)}>
                  Preview plan
                </Button>
              </div>
            </li>
          ))}
        </ul>
      )}
      <Dialog open={editing !== null} onClose={() => setEditing(null)} title={editing === "new" ? "Add presentation" : `Edit ${editing?.name ?? ""}`}>
        {editing !== null ? (
          <PresentationForm presentation={editing === "new" ? undefined : editing} onSaved={() => setEditing(null)} onCancel={() => setEditing(null)} />
        ) : null}
      </Dialog>
      {planning ? <PlanDialog presentation={planning} onClose={() => setPlanning(null)} /> : null}
    </div>
  );
}
