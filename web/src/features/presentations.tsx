import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useState } from "react";
import { api, ApiError, buildUrl, describeError, request } from "../api/client";
import { presentationShowsQuery, presentationsQuery, qk } from "../api/queries";
import type { Conversion, Enqueued, ItemList, LayoutPreview, Plan, Presentation, PresentationMode, PresentationSeasonOrder, PresentationShow, PresentationShowSeason, ShowIdMode } from "../api/types";
import { cx, humanize, num, percent } from "../lib/format";
import { useDebounced } from "../lib/useDebounced";
import { Dialog } from "../ui/Dialog";
import { IconAlert, IconChevronLeft, IconPlus, IconTrash } from "../ui/icons";
import { Badge, Button, Card, Checkbox, EmptyState, ErrorState, Field, Input, Loading, Select, StateBadge } from "../ui/primitives";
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
          Mode: {modeLabel(presentation.mode)}. {MODES.find((m) => m.value === presentation.mode)?.explanation} The mode is chosen when a presentation is created; “Convert” in the list changes it and moves the published links.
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
  const reordered = plan.reordered_shows ?? [];
  const held = plan.order_held ?? [];
  const deferred = plan.deferred_new_shows ?? [];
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

      {reordered.length > 0 ? (
        <Section title="Seasons put into release order" total={reordered.length} shown={reordered.length}>
          <p className="text-xs text-muted">
            These shows are kept in release order: a new earlier member or start dates that arrived put them out of it, so this publish renumbers their seasons and moves the links, Season 00 included. A show in manual order is never renumbered.
          </p>
          <ul className="flex flex-col gap-2" data-testid="plan-reordered">
            {reordered.map((r) => (
              <li key={r.show_id} className="rounded-md border border-line p-2.5 text-xs">
                <p className="text-sm font-medium wrap-anywhere">{r.show}</p>
                <ul className="mt-1 flex flex-col gap-1">
                  {r.moves.map((m) => (
                    <li key={m.anime_id} className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
                      <span className="w-40 shrink-0 tnum">
                        <Change from={`Season ${m.from}`} to={`Season ${m.to}`} />
                      </span>
                      <span className="min-w-0 wrap-anywhere">{m.title}</span>
                    </li>
                  ))}
                </ul>
              </li>
            ))}
          </ul>
        </Section>
      ) : null}

      {deferred.length > 0 ? (
        <Section title="New shows waiting for relations" total={deferred.length} shown={deferred.length}>
          <p className="text-xs text-muted">
            These anime would start shows of their own, but no metadata source has read their relations yet, so they may belong in a show that exists. They are not published until their metadata is read or the wait in the settings has passed; a publish queues both.
          </p>
          <ul className="flex flex-col gap-1 text-xs" data-testid="plan-deferred">
            {deferred.map((d) => (
              <li key={d.anime_id} className="flex flex-wrap items-baseline gap-x-3">
                <span className="min-w-0 wrap-anywhere">{d.title}</span>
                <span className="ml-auto text-faint tnum">{d.aid ? `AniDB ${d.aid}` : "provisional"}</span>
              </li>
            ))}
          </ul>
        </Section>
      ) : null}

      {held.length > 0 ? (
        <Section title="Release order held back" total={held.length} shown={held.length}>
          <ul className="flex flex-col gap-1 text-xs" data-testid="plan-order-held">
            {held.map((h) => (
              <li key={h.show_id}>
                <span className="font-medium wrap-anywhere">{h.show}</span>: <span className="text-warn">{h.reason}</span>. It is renumbered at the first publish after the mount is healthy again.
              </li>
            ))}
          </ul>
        </Section>
      ) : null}

      {outOfOrder.length > 0 ? (
        <Section title="Seasons out of airing order" total={plan.out_of_order_seasons.length} shown={plan.out_of_order_seasons.length}>
          <p className="text-xs text-muted">
            These seasons are not in release order and this publish does not renumber them: the presentation's season order is frozen, or a mount is not healthy. Renumbering puts the seasons of a show in release order.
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

/* ---------- Show IDs: which provider ID a show's tvshow.nfo carries ---------- */

/** The show ID modes, each explained in two sentences: what it does, and what it costs. */
export const SHOW_ID_MODES: { value: ShowIdMode; label: string; explanation: string }[] = [
  {
    value: "none",
    label: "No ID",
    explanation:
      "The show's tvshow.nfo carries no provider ID, so the media server keeps the show apart from every other library. It then asks no marker provider and no other ID-keyed integration about the show's episodes.",
  },
  {
    value: "synthetic_imdb",
    label: "Synthetic IMDb ID",
    explanation:
      "The tvshow.nfo carries an IMDb-shaped ID that no real title has, so the media server asks its marker providers and the Kura plugin can recognise the show. The ID shows in the media server and goes to every ID-keyed integration, which will find nothing for it, and a show that was already scanned is re-keyed to the new ID.",
  },
  {
    value: "tmdb",
    label: "TMDB series ID",
    explanation:
      "The tvshow.nfo carries the real TMDB series of the show's first member, which lets stock integrations work. The media server may merge the show with the same TMDB show in any other library, and stock integrations will read a franchise show's seasons as TMDB's, which they are not.",
  },
];

export function showIdLabel(mode: string): string {
  return SHOW_ID_MODES.find((m) => m.value === mode)?.label ?? mode;
}

const SHOW_ID_ERRORS: Record<string, string> = {
  not_franchise: "Only a franchise presentation stores shows that can carry an ID.",
};

function showIdProblem(e: unknown): string {
  if (e instanceof ApiError) return SHOW_ID_ERRORS[e.code] ?? describeError(e);
  return describeError(e);
}

/** The presentation's show ID mode: the three modes with what each costs, and the choice. */
function ShowIdModeCard({ presentation, onChanged }: { presentation: Presentation; onChanged: () => void }) {
  const client = useQueryClient();
  const set = useMutation({
    mutationFn: (mode: ShowIdMode) => api.patch<Presentation>("/presentations/{id}", { params: { id: presentation.id }, body: { show_id_mode: mode } }),
    onSuccess: (p) => {
      toast.ok("Show ID mode set", showIdLabel(p.show_id_mode));
      client.setQueryData<ItemList<Presentation>>(presentationsQuery.queryKey, (old) => (old ? { ...old, items: old.items.map((x) => (x.id === p.id ? p : x)) } : old));
      void client.invalidateQueries({ queryKey: qk.presentations });
      void client.invalidateQueries({ queryKey: presentationShowsQuery(presentation.id).queryKey });
      onChanged();
    },
    onError: (e) => toast.error("The show ID mode was not changed", showIdProblem(e)),
  });
  return (
    <Card data-testid="show-id-mode">
      <div className="flex flex-col gap-3 p-4">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0">
            <h3 className="font-semibold">Show IDs</h3>
            <p className="mt-0.5 max-w-[75ch] text-sm text-muted">Which provider ID the tvshow.nfo of each show carries. A show below can differ from the presentation. Changing this rewrites tvshow.nfo files at the next publish and moves nothing.</p>
          </div>
          <Field label="Show ID mode of the presentation" className="w-full sm:w-64">
            {(a) => (
              <Select {...a} value={presentation.show_id_mode} disabled={set.isPending} onChange={(e) => set.mutate(e.target.value as ShowIdMode)}>
                {SHOW_ID_MODES.map((m) => (
                  <option key={m.value} value={m.value}>
                    {m.value === "none" ? `${m.label} (default)` : m.label}
                  </option>
                ))}
              </Select>
            )}
          </Field>
        </div>
        <dl className="grid gap-2 text-sm md:grid-cols-3">
          {SHOW_ID_MODES.map((m) => (
            <div key={m.value} className={cx("rounded-md border p-3", m.value === presentation.show_id_mode ? "border-accent/40 bg-accent-soft" : "border-line")} data-testid={`show-id-mode-${m.value}`}>
              <dt className="font-medium">{m.label}</dt>
              <dd className="mt-1 text-muted">{m.explanation}</dd>
            </div>
          ))}
        </dl>
      </div>
    </Card>
  );
}

/** One show's own show ID mode, and the ID its tvshow.nfo carries. */
function ShowIdControl({ presentation, show, onDone }: { presentation: Presentation; show: PresentationShow; onDone: (show: PresentationShow, what: string) => void }) {
  const set = useMutation({
    mutationFn: (mode: ShowIdMode | "inherit") => api.put<PresentationShow>("/presentations/{id}/shows/{show_id}/show-id", { params: { id: presentation.id, show_id: show.id }, body: { mode } }),
    onSuccess: (s) => onDone(s, "Show ID mode set"),
    onError: (e) => toast.error("The show ID mode was not changed", showIdProblem(e)),
  });
  return (
    <div className="flex flex-wrap items-end gap-x-3 gap-y-1 border-b border-line px-4 py-3" data-testid="show-id">
      <Field label="Show ID" className="w-full sm:w-64">
        {(a) => (
          <Select {...a} aria-label={`Show ID mode of ${show.title}`} value={show.show_id_mode || "inherit"} disabled={set.isPending} onChange={(e) => set.mutate(e.target.value as ShowIdMode | "inherit")}>
            <option value="inherit">As the presentation ({showIdLabel(presentation.show_id_mode)})</option>
            {SHOW_ID_MODES.map((m) => (
              <option key={m.value} value={m.value} disabled={m.value === "tmdb" && show.tmdb_problem !== ""} title={m.explanation}>
                {m.label}
                {m.value === "tmdb" && show.tmdb_problem ? " (not available)" : ""}
              </option>
            ))}
          </Select>
        )}
      </Field>
      <p className="mb-1.5 min-w-0 flex-1 basis-60 text-xs text-muted wrap-anywhere">
        {show.nfo_id ? (
          <>
            tvshow.nfo carries {show.nfo_id.type === "imdb" ? "IMDb" : "TMDB"} <span className="font-mono text-fg">{show.nfo_id.value}</span>
          </>
        ) : show.show_id_error ? (
          <span className="text-warn">No ID is written: {show.show_id_error}</span>
        ) : (
          "tvshow.nfo carries no provider ID"
        )}
        {show.synthetic_imdb_id && show.nfo_id?.value !== show.synthetic_imdb_id ? (
          <span className="block text-faint">
            Stored synthetic ID, kept for when the mode asks for it: <span className="font-mono">{show.synthetic_imdb_id}</span>
          </span>
        ) : null}
        {show.tmdb_problem && show.effective_show_id_mode !== "tmdb" ? <span className="block text-faint">TMDB series ID: {show.tmdb_problem}</span> : null}
        {show.tmdb_layout_problem ? (
          <span className={show.effective_show_id_mode === "tmdb" ? "block text-warn" : "block text-faint"}>TMDB numbers this show otherwise: {show.tmdb_layout_problem}</span>
        ) : null}
      </p>
    </div>
  );
}

const SEASON_ORDERS: { value: PresentationSeasonOrder; label: string; explanation: string }[] = [
  {
    value: "release",
    label: "Release order",
    explanation:
      "Every publish keeps each show's seasons in the order of release. When a member that aired earlier arrives later, or start dates arrive after the first publish, the show is renumbered and its links move (only while the mounts are healthy). A show you order by hand keeps your order.",
  },
  {
    value: "frozen",
    label: "Frozen",
    explanation: "Season numbers stay as they were first published. A show out of order is reported and renumbered only when you ask. Nothing moves by itself.",
  },
];

/** The presentation's season order: release order by default, or frozen. */
function SeasonOrderCard({ presentation, onChanged }: { presentation: Presentation; onChanged: () => void }) {
  const client = useQueryClient();
  const current = presentation.season_order || "release";
  const set = useMutation({
    mutationFn: (season_order: PresentationSeasonOrder) => api.patch<Presentation>("/presentations/{id}", { params: { id: presentation.id }, body: { season_order } }),
    onSuccess: (p) => {
      toast.ok("Season order set", SEASON_ORDERS.find((o) => o.value === p.season_order)?.label ?? p.season_order);
      client.setQueryData<ItemList<Presentation>>(presentationsQuery.queryKey, (old) => (old ? { ...old, items: old.items.map((x) => (x.id === p.id ? p : x)) } : old));
      void client.invalidateQueries({ queryKey: qk.presentations });
      void client.invalidateQueries({ queryKey: presentationShowsQuery(presentation.id).queryKey });
      onChanged();
    },
    onError: (e) => toast.error("The season order was not changed", describeError(e)),
  });
  return (
    <Card data-testid="season-order-mode">
      <div className="flex flex-col gap-3 p-4">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0">
            <h3 className="font-semibold">Season order</h3>
            <p className="mt-0.5 max-w-[75ch] text-sm text-muted">The media server lists a show's seasons by number only, so the order is in the numbers. A renumbered season moves its links; what the media server does with watch state when paths move has not been tested.</p>
          </div>
          <Field label="Season order of the presentation" className="w-full sm:w-64">
            {(a) => (
              <Select {...a} value={current} disabled={set.isPending} onChange={(e) => set.mutate(e.target.value as PresentationSeasonOrder)}>
                {SEASON_ORDERS.map((o) => (
                  <option key={o.value} value={o.value}>
                    {o.value === "release" ? `${o.label} (default)` : o.label}
                  </option>
                ))}
              </Select>
            )}
          </Field>
        </div>
        <dl className="grid gap-2 text-sm md:grid-cols-2">
          {SEASON_ORDERS.map((o) => (
            <div key={o.value} className={cx("rounded-md border p-3", o.value === current ? "border-accent/40 bg-accent-soft" : "border-line")} data-testid={`season-order-mode-${o.value}`}>
              <dt className="font-medium">{o.label}</dt>
              <dd className="mt-1 text-muted">{o.explanation}</dd>
            </div>
          ))}
        </dl>
      </div>
    </Card>
  );
}

const DATE_SOURCES: Record<string, string> = { anidb: "AniDB", anilist: "AniList", "ani.zip": "ani.zip", first_episode: "first episode", dataset: "datasets, year only" };

/** Release date first, then AniDB ID, as the server orders; for the "Sort by release date" button. */
function releaseOrder(seasons: PresentationShowSeason[]): number[] {
  return [...seasons].sort((a, b) => (a.chronological_position || Number.MAX_SAFE_INTEGER) - (b.chronological_position || Number.MAX_SAFE_INTEGER) || a.season - b.season).map((s) => s.anime_id);
}

/**
 * The seasons of one show in the order a person wants: dragged with the
 * mouse, or moved one place at a time with the buttons (which the keyboard
 * reaches). Position n becomes season n.
 */
function SeasonOrderList({ seasons, order, onChange }: { seasons: PresentationShowSeason[]; order: number[]; onChange: (order: number[]) => void }) {
  const byId = new Map(seasons.map((s) => [s.anime_id, s]));
  const [dragging, setDragging] = useState<number | null>(null);
  const [said, setSaid] = useState("");
  const name = (id: number) => {
    const s = byId.get(id);
    return s ? s.season_title || s.title : String(id);
  };
  function move(from: number, to: number) {
    if (from === to || to < 0 || to >= order.length) return;
    const next = [...order];
    const [id] = next.splice(from, 1);
    next.splice(to, 0, id!);
    onChange(next);
    setSaid(`${name(id!)} is now season ${to + 1}.`);
  }
  return (
    <div className="flex flex-col gap-2">
      <ol className="rounded-md border border-line" data-testid="season-order-list" aria-label="Seasons in the new order">
        {order.map((id, i) => {
          const s = byId.get(id);
          const label = name(id);
          return (
            <li
              key={id}
              draggable
              onDragStart={(e) => {
                setDragging(i);
                e.dataTransfer?.setData("text/plain", String(id));
              }}
              onDragOver={(e) => e.preventDefault()}
              onDrop={(e) => {
                e.preventDefault();
                if (dragging !== null) move(dragging, i);
                setDragging(null);
              }}
              onDragEnd={() => setDragging(null)}
              className={cx("flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-line px-3 py-1.5 last:border-b-0", dragging === i && "opacity-50")}
              data-testid="season-order-item"
              data-anime-id={id}
            >
              <span aria-hidden="true" className="cursor-grab select-none text-faint">
                ⠿
              </span>
              <span className="w-24 shrink-0 tnum">{s && s.season !== i + 1 ? <Change from={`Season ${s.season}`} to={`Season ${i + 1}`} /> : `Season ${i + 1}`}</span>
              <span className="min-w-0 flex-1 basis-40 wrap-anywhere">{label}</span>
              <span className="text-xs text-faint tnum">{s?.start_date || "no date"}</span>
              <span className="flex gap-1">
                <Button size="sm" variant="ghost" disabled={i === 0} onClick={() => move(i, i - 1)} aria-label={`Move ${label} up`}>
                  ↑
                </Button>
                <Button size="sm" variant="ghost" disabled={i === order.length - 1} onClick={() => move(i, i + 1)} aria-label={`Move ${label} down`}>
                  ↓
                </Button>
              </span>
            </li>
          );
        })}
      </ol>
      <p role="status" aria-live="polite" className="sr-only">
        {said}
      </p>
    </div>
  );
}

/* ---------- Shows: the stored layout of a franchise presentation ---------- */

function showLabel(s: Pick<PresentationShow, "title" | "year">): string {
  return s.year ? `${s.title} (${s.year})` : s.title;
}

const LAYOUT_NOTE = "This changes the stored layout only. Nothing moves on disk now: the links move at the next publish.";

type ShowDialog =
  | { kind: "renumber"; show: PresentationShow }
  | { kind: "reorder"; show: PresentationShow }
  | { kind: "release"; show: PresentationShow }
  | { kind: "rename-metadata"; show: PresentationShow }
  | { kind: "rename"; show: PresentationShow }
  | { kind: "place"; show: PresentationShow; season: PresentationShowSeason; suggestShow?: number };

const LAYOUT_ERRORS: Record<string, string> = {
  season_taken: "That show already has a season with this number.",
  folder_taken: "Another show of this presentation already has that folder name.",
  not_placed: "This anime has no season in the presentation yet: choose a show for it, or a show of its own.",
  not_franchise: "This presentation is not in franchise mode and has no stored shows.",
};

/** A refusal of a layout action: the known codes in the interface's words, any other in the server's. */
function layoutProblem(e: unknown): string | undefined {
  if (!(e instanceof ApiError)) return undefined;
  const known = LAYOUT_ERRORS[e.code];
  if (known) return known;
  if (e.fields.layout) return e.fields.layout;
  // Any other refusal of the request itself (409, 422) is the server's to word.
  if (e.status === 409 || e.status === 422) return describeError(e);
  return undefined;
}

function Change({ from, to }: { from: string; to: string }) {
  return from === to ? (
    <span>
      {to} <span className="text-faint">(unchanged)</span>
    </span>
  ) : (
    <>
      <span className="text-faint line-through">{from}</span> <span aria-hidden="true">→</span> <span className="font-medium">{to}</span>
    </>
  );
}

const MOVES_SHOWN = 8;

/**
 * What a layout action would store, and what the publish after it would do,
 * exactly as the server's dry run answered it. Nothing here is computed in
 * the browser beyond pairing the seasons of `before` and `show` by anime.
 */
export function LayoutPreviewView({ preview }: { preview: LayoutPreview }) {
  const { before, show, plan } = preview;
  const was = new Map((before?.seasons ?? []).map((s) => [s.anime_id, s]));
  const stays = new Set(show.seasons.map((s) => s.anime_id));
  const leaving = (before?.seasons ?? []).filter((s) => !stays.has(s.anime_id));
  const counts = Object.entries(plan.op_counts ?? {}).sort((a, b) => b[1] - a[1]);
  const moves = plan.moves ?? [];
  return (
    <div className="flex flex-col gap-3" data-testid="layout-preview" data-plan-available={plan.available}>
      <section aria-label="Stored layout after the change" className="flex flex-col gap-2">
        <h3 className="text-sm font-semibold">What would be stored</h3>
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1.5" data-testid="layout-preview-show">
          <dt className="text-faint">Show</dt>
          <dd className="wrap-anywhere">{before ? <Change from={showLabel(before)} to={showLabel(show)} /> : <><span className="font-medium">{showLabel(show)}</span> <Badge tone="info">new show</Badge></>}</dd>
          <dt className="text-faint">Folder</dt>
          <dd className="font-mono text-xs wrap-anywhere">{before ? <Change from={before.folder_name} to={show.folder_name} /> : <span className="font-medium">{show.folder_name}</span>}</dd>
        </dl>
        <ul className="rounded-md border border-line" data-testid="layout-preview-seasons">
          {show.seasons.map((s) => {
            const old = was.get(s.anime_id);
            const changed = !old || old.season !== s.season || old.title !== s.title;
            return (
              <li key={s.anime_id} className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 border-b border-line px-3 py-1.5 last:border-b-0" data-changed={changed || undefined}>
                <span className="w-40 shrink-0 tnum">{old ? <Change from={`Season ${old.season}`} to={`Season ${s.season}`} /> : <span className="font-medium">Season {s.season}</span>}</span>
                <span className="min-w-0 wrap-anywhere">{old ? <Change from={old.title} to={s.title} /> : s.title}</span>
                {!old && before ? <Badge tone="info">joins this show</Badge> : null}
                <span className="ml-auto text-xs text-faint tnum">{s.start_date || "no air date"}</span>
              </li>
            );
          })}
          {leaving.map((s) => (
            <li key={s.anime_id} className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 border-b border-line px-3 py-1.5 last:border-b-0" data-changed>
              <span className="w-40 shrink-0 text-faint line-through tnum">Season {s.season}</span>
              <span className="min-w-0 wrap-anywhere">{s.title}</span>
              <Badge tone="warn">leaves this show</Badge>
            </li>
          ))}
        </ul>
        {preview.removed_shows.length > 0 ? (
          <p className="text-xs text-warn wrap-anywhere" data-testid="layout-preview-removed">
            Left without seasons and deleted: <span className="font-mono">{preview.removed_shows.join(", ")}</span>
          </p>
        ) : null}
      </section>

      <section aria-label="The publish after it" className="flex flex-col gap-2">
        <h3 className="flex items-baseline gap-2 text-sm font-semibold">
          What the next publish would do {plan.available ? <span className="text-xs font-normal text-faint tnum">{num(plan.ops_total)} operations</span> : null}
        </h3>
        {!plan.available ? (
          <p className="rounded-md border border-warn/30 bg-warn-soft px-3 py-2 text-xs wrap-anywhere" data-testid="layout-preview-unavailable">
            The publish plan is not available{plan.reason ? `: ${plan.reason}` : "."}
          </p>
        ) : plan.ops_total === 0 ? (
          <p className="text-xs text-muted">Nothing: the published tree would already match.</p>
        ) : (
          <>
            <ul className="flex flex-wrap gap-1.5" data-testid="layout-preview-ops">
              {counts.map(([kind, n]) => (
                <li key={kind}>
                  <Badge tone={OP_TONE[kind] ?? "neutral"}>
                    {num(n)} {kind.replace(/_/g, " ")}
                  </Badge>
                </li>
              ))}
              <li>
                <Badge tone={plan.removals > 0 ? "warn" : "neutral"}>{num(plan.removals)} removals</Badge>
              </li>
            </ul>
            {moves.length > 0 ? (
              <>
                <p className="text-xs text-faint tnum">
                  Moves: {plan.moves_total > Math.min(moves.length, MOVES_SHOWN) ? `the first ${num(Math.min(moves.length, MOVES_SHOWN))} of ${num(plan.moves_total)}` : num(plan.moves_total)}
                </p>
                <ul className="max-h-48 overflow-y-auto rounded-md border border-line text-xs" data-testid="layout-preview-moves">
                  {moves.slice(0, MOVES_SHOWN).map((m, i) => (
                    <li key={i} className="flex items-start gap-2 border-b border-line px-2.5 py-1.5 last:border-b-0">
                      <Badge tone={OP_TONE[m.kind] ?? "neutral"} className="mt-px">
                        {m.kind.replace(/_/g, " ")}
                      </Badge>
                      <span className="min-w-0 font-mono wrap-anywhere">
                        <span className="text-faint">{m.from} → </span>
                        {m.to}
                      </span>
                    </li>
                  ))}
                </ul>
              </>
            ) : null}
          </>
        )}
      </section>
    </div>
  );
}

/** How long typing must pause before the server is asked for a preview again. */
export const PREVIEW_DEBOUNCE_MS = 300;

interface LayoutCall {
  method: "post" | "put";
  path: "/presentations/{id}/shows/{show_id}/renumber" | "/presentations/{id}/shows/{show_id}/rename" | "/presentations/{id}/shows/{show_id}/place" | "/presentations/{id}/shows/{show_id}/season-order" | "/presentations/{id}/seasons/{anime_id}";
  params: Record<string, number>;
  /** Undefined sends no body: the action with its defaults. */
  body: Record<string, unknown> | undefined;
}

/**
 * One layout action behind the server's own preview. The dialog asks for a
 * dry run when it opens and whenever its inputs change (typed inputs after a
 * pause), shows the answer, and confirms by sending the same body without
 * `dry_run`. A refusal of the dry run is shown and disables the confirmation.
 */
function ShowActionDialog({ presentation, shows, dialog, onClose, onDone }: { presentation: Presentation; shows: PresentationShow[]; dialog: ShowDialog; onClose: () => void; onDone: (show: PresentationShow, what: string) => void }) {
  const { show } = dialog;
  const [title, setTitle] = useState(dialog.kind === "place" ? dialog.season.title : show.title);
  const [year, setYear] = useState(show.year ? String(show.year) : "");
  // "Move to <franchise show>" opens the dialog on that show, with the season number left to the server.
  const suggested = dialog.kind === "place" ? dialog.suggestShow : undefined;
  const [target, setTarget] = useState<"season" | "show" | "own">(suggested ? "show" : "season");
  const [targetShow, setTargetShow] = useState(suggested ? String(suggested) : "");
  const [season, setSeason] = useState(dialog.kind === "place" && !suggested ? String(dialog.season.season) : "");
  // The reorder dialog starts from the stored order, by season number.
  const [order, setOrder] = useState(() => [...show.seasons].sort((a, b) => a.season - b.season).map((s) => s.anime_id));
  const others = shows.filter((s) => s.id !== show.id);

  /** The request the inputs describe, or null while they do not make one. The server validates the rest. */
  function call(): LayoutCall | null {
    const params = { id: presentation.id, show_id: show.id };
    switch (dialog.kind) {
      case "renumber":
        return { method: "post", path: "/presentations/{id}/shows/{show_id}/renumber", params, body: undefined };
      case "reorder":
        return { method: "put", path: "/presentations/{id}/shows/{show_id}/season-order", params, body: { anime_ids: order } };
      case "release":
        return { method: "put", path: "/presentations/{id}/shows/{show_id}/season-order", params, body: { mode: "release" } };
      case "rename-metadata":
        return { method: "post", path: "/presentations/{id}/shows/{show_id}/rename", params, body: undefined };
      case "rename":
        if (title.trim() === "" || (year.trim() !== "" && !/^\d{1,4}$/.test(year.trim()))) return null;
        return { method: "post", path: "/presentations/{id}/shows/{show_id}/rename", params, body: { title: title.trim(), year: year.trim() === "" ? 0 : Number(year) } };
      case "place": {
        if (title.trim() === "" || (target === "show" && targetShow === "")) return null;
        if (target !== "own" && season.trim() !== "" && !/^\d{1,3}$/.test(season.trim())) return null;
        const body: Record<string, unknown> = {};
        if (title.trim() !== dialog.season.title) body.title = title.trim();
        if (target === "own") return { method: "put", path: "/presentations/{id}/seasons/{anime_id}", params: { id: presentation.id, anime_id: dialog.season.anime_id }, body: { own_show: true, ...body } };
        if (season.trim() !== "" && (target === "show" || Number(season) !== dialog.season.season)) body.season = Number(season);
        return { method: "post", path: "/presentations/{id}/shows/{show_id}/place", params: { id: presentation.id, show_id: target === "show" ? Number(targetShow) : show.id }, body: { anime_id: dialog.season.anime_id, ...body } };
      }
    }
  }
  const current = call();
  const currentKey = current ? JSON.stringify(current) : null;
  // Typed inputs settle before the server is asked; the first request goes at once.
  const settledKey = useDebounced(currentKey, PREVIEW_DEBOUNCE_MS);
  const settled = settledKey === currentKey ? current : null;

  const preview = useQuery({
    // Outside the "presentations" family on purpose: an event must not ask for the preview again under the confirm button.
    queryKey: ["layout-preview", settledKey] as const,
    queryFn: ({ signal }) => {
      if (!settled) throw new Error("no request");
      return request<LayoutPreview>(settled.method, settled.path, { params: settled.params, body: { ...settled.body, dry_run: true }, signal });
    },
    enabled: settled !== null,
    retry: false,
    staleTime: 0,
    gcTime: 0,
    // The last answer stays visible, dimmed, while the next one is on its way.
    placeholderData: keepPreviousData,
  });

  const run = useMutation({
    // The variable is the request as previewed; a refusal is shown only while the inputs still describe it.
    mutationFn: (_key: string) => {
      if (!current) throw new Error("no request");
      return request<PresentationShow>(current.method, current.path, { params: current.params, ...(current.body ? { body: current.body } : {}) });
    },
    onSuccess: (s) => onDone(s, DONE[dialog.kind]),
  });
  const runError = run.error && run.variables === currentKey ? run.error : null;
  const failure = runError ?? (settled ? preview.error : null);
  const problem = layoutProblem(failure);
  const fields = failure instanceof ApiError ? failure.fields : {};
  const other = failure && !problem && Object.keys(fields).length === 0 ? failure : null;

  const heading: Record<ShowDialog["kind"], string> = {
    renumber: `Renumber the seasons of ${show.title}?`,
    reorder: `Order the seasons of ${show.title}`,
    release: `Return ${show.title} to release order?`,
    "rename-metadata": `Take the names of ${show.title} from metadata?`,
    rename: `Rename ${show.title}`,
    place: `Place ${dialog.kind === "place" ? dialog.season.current_title || dialog.season.title : ""}`,
  };
  const placeUnchanged = dialog.kind === "place" && target === "season" && Number(season) === dialog.season.season && title.trim() === dialog.season.title;
  // Confirming needs the server's preview of exactly what would be sent.
  const previewed = settled !== null && preview.isSuccess && !preview.isFetching && !preview.isPlaceholderData;
  const waiting = current !== null && (settled === null || preview.isFetching);

  return (
    <Dialog
      open
      onClose={onClose}
      size="lg"
      title={heading[dialog.kind]}
      description={LAYOUT_NOTE}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={run.isPending}>
            Cancel
          </Button>
          <Button variant="primary" busy={run.isPending} disabled={!previewed || placeUnchanged || currentKey === null} onClick={() => currentKey !== null && run.mutate(currentKey)}>
            {CONFIRM[dialog.kind]}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3 text-sm" data-testid="show-action-preview" data-action={dialog.kind}>
        {dialog.kind === "renumber" ? <p className="text-muted">The seasons are numbered again in the order they were released, and the show is kept in that order from now on.</p> : null}
        {dialog.kind === "release" ? <p className="text-muted">Your order is dropped. The seasons are numbered in the order they were released, and every publish keeps them in it.</p> : null}
        {dialog.kind === "reorder" ? (
          <>
            <p className="text-muted">Drag the seasons into the order you want, or move them with the arrow buttons. Position 1 becomes Season 01. The show keeps this order: no publish changes it until you return it to release order.</p>
            <SeasonOrderList seasons={show.seasons} order={order} onChange={setOrder} />
            <div>
              <Button size="sm" variant="ghost" onClick={() => setOrder(releaseOrder(show.seasons))}>
                Sort by release date
              </Button>
            </div>
          </>
        ) : null}
        {dialog.kind === "rename-metadata" ? <p className="text-muted">The show's title, year and folder and the titles its file names carry are derived again from the metadata as it is now.</p> : null}
        {dialog.kind === "rename" ? (
          <>
            <Field label="Show title" hint={`Stored now: ${show.title}. The metadata gives the folder “${show.current_folder_name}”.`} error={fields.title}>
              {(a) => <Input {...a} value={title} onChange={(e) => setTitle(e.target.value)} data-autofocus="" />}
            </Field>
            <Field label="Year" hint="Four digits, or empty for no year in the folder name. The season titles stay as they are." error={fields.year}>
              {(a) => <Input {...a} value={year} onChange={(e) => setYear(e.target.value)} inputMode="numeric" className="max-w-32 tnum" />}
            </Field>
          </>
        ) : null}
        {dialog.kind === "place" ? (
          <>
            <p className="text-muted">
              Now: season <span className="tnum">{dialog.season.season}</span> of <strong className="text-fg">{showLabel(show)}</strong>.
            </p>
            <fieldset className="flex flex-col gap-2">
              <legend className="mb-1 text-xs font-medium text-muted">Where it belongs</legend>
              {(
                [
                  ["season", "Keep it in this show"],
                  ["show", "Move it into another show"],
                  ["own", "Make it a show of its own"],
                ] as const
              ).map(([v, text]) => (
                <label key={v} className="flex items-center gap-2">
                  <input type="radio" name="place-target" className="size-4 accent-accent" checked={target === v} disabled={v === "show" && others.length === 0} onChange={() => setTarget(v)} />
                  <span className={v === "show" && others.length === 0 ? "text-faint" : undefined}>
                    {text}
                    {v === "show" && others.length === 0 ? " (there is no other show)" : ""}
                  </span>
                </label>
              ))}
            </fieldset>
            {target === "show" ? (
              <Field label="Show" error={fields.show_id}>
                {(a) => (
                  <Select {...a} value={targetShow} onChange={(e) => setTargetShow(e.target.value)}>
                    <option value="">Choose a show</option>
                    {others.map((s) => (
                      <option key={s.id} value={s.id}>
                        {showLabel(s)} · {s.seasons.length} {s.seasons.length === 1 ? "season" : "seasons"}
                      </option>
                    ))}
                  </Select>
                )}
              </Field>
            ) : null}
            {target !== "own" ? (
              <Field label="Season number" hint={target === "show" ? "Empty takes the next free season of that show." : "1 to 100. A number another season of the show holds is refused."} error={fields.season}>
                {(a) => <Input {...a} value={season} onChange={(e) => setSeason(e.target.value)} inputMode="numeric" className="max-w-32 tnum" />}
              </Field>
            ) : (
              <p className="text-xs text-muted">It becomes a show of its own, named from its own metadata. A show left without seasons is deleted.</p>
            )}
            <Field label="Title in file names" hint={dialog.season.current_title && dialog.season.current_title !== dialog.season.title ? `The metadata gives “${dialog.season.current_title}” now.` : "The stored title its published file names carry."} error={fields.title}>
              {(a) => <Input {...a} value={title} onChange={(e) => setTitle(e.target.value)} />}
            </Field>
          </>
        ) : null}

        {problem ? (
          <p role="alert" className="text-sm text-danger wrap-anywhere">
            {problem}
          </p>
        ) : null}
        {other ? <ErrorState error={other} title={runError ? "The layout was not changed" : "The preview could not be made"} {...(runError ? {} : { retry: () => void preview.refetch() })} /> : null}

        {current === null ? (
          <p className="text-xs text-faint" data-testid="layout-preview-incomplete">
            Fill in the fields to see what the server would store.
          </p>
        ) : waiting && !preview.data ? (
          <Loading label="Asking the server for a preview" />
        ) : preview.data && !preview.isError ? (
          <div className={cx(waiting && "opacity-60")} aria-busy={waiting || undefined}>
            <LayoutPreviewView preview={preview.data} />
          </div>
        ) : null}
      </div>
    </Dialog>
  );
}

/**
 * The poster of one season of a stored show, from Kura's image cache. The
 * server answers 404 when it has none; the image then hides itself.
 */
export function SeasonPoster({ presentationId, showId, season }: { presentationId: number; showId: number; season: number }) {
  const src = buildUrl("/presentations/{id}/shows/{show_id}/seasons/{season}/poster", { params: { id: presentationId, show_id: showId, season } });
  const [failed, setFailed] = useState<string | null>(null);
  if (failed === src) return null;
  return <img src={src} alt="" loading="lazy" decoding="async" onError={() => setFailed(src)} className="aspect-[2/3] w-9 shrink-0 rounded-sm bg-raised object-cover" data-testid="season-poster" />;
}

const CONFIRM: Record<ShowDialog["kind"], string> = { renumber: "Renumber", reorder: "Apply this order", release: "Back to release order", "rename-metadata": "Rename from metadata", rename: "Rename show", place: "Place anime" };
const DONE: Record<ShowDialog["kind"], string> = { renumber: "Seasons renumbered", reorder: "Season order set", release: "Back in release order", "rename-metadata": "Names taken from metadata", rename: "Show renamed", place: "Anime placed" };

/**
 * The stored shows and seasons of a franchise presentation. Names and
 * numbers are frozen at first publish; the actions here change them on
 * purpose, each after a preview, and only in the stored layout.
 */
export function ShowsView({ presentation, onBack }: { presentation: Presentation; onBack?: (() => void) | undefined }) {
  const client = useQueryClient();
  const q = useQuery(presentationShowsQuery(presentation.id));
  const [dialog, setDialog] = useState<ShowDialog | null>(null);
  const [changed, setChanged] = useState(false);
  const [planning, setPlanning] = useState(false);
  const notFranchise = q.error instanceof ApiError && q.error.code === "not_franchise";
  const shows = q.data?.items ?? [];

  function done(show: PresentationShow, what: string) {
    toast.ok(what, showLabel(show));
    setDialog(null);
    setChanged(true);
    // The answer is the show as stored now; the list is read again because a move changes two shows.
    client.setQueryData<ItemList<PresentationShow>>(presentationShowsQuery(presentation.id).queryKey, (old) => (old ? { ...old, items: old.items.map((s) => (s.id === show.id ? show : s)) } : old));
    void client.invalidateQueries({ queryKey: presentationShowsQuery(presentation.id).queryKey });
  }

  return (
    <div className="flex flex-col gap-3" data-testid="shows-view">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          {onBack ? (
            <Button variant="ghost" size="sm" icon={<IconChevronLeft />} onClick={onBack} className="-ml-2 mb-1">
              Presentations
            </Button>
          ) : null}
          <h2 className="text-lg font-semibold wrap-anywhere">
            Shows of {presentation.name} {q.data ? <span className="ml-1 text-muted tnum">{num(q.data.total)}</span> : null}
          </h2>
          <p className="mt-0.5 max-w-[75ch] text-sm text-muted">
            Show folders and the titles in file names are stored when they are first published and then kept. Season numbers follow release date unless the season order is frozen or you order a show by hand. Change them here on purpose.
          </p>
        </div>
        <Button variant="primary" onClick={() => setPlanning(true)}>
          Preview plan
        </Button>
      </div>

      {notFranchise ? null : <SeasonOrderCard presentation={presentation} onChanged={() => setChanged(true)} />}
      {notFranchise ? null : <ShowIdModeCard presentation={presentation} onChanged={() => setChanged(true)} />}

      {changed ? (
        <p role="status" className="flex flex-wrap items-center gap-3 rounded-md border border-accent/30 bg-accent-soft px-3 py-2 text-sm" data-testid="layout-changed">
          <span className="min-w-0 flex-1 basis-60">The stored layout changed. Nothing moved on disk: preview the plan to see what a publish would move or rewrite.</span>
          <Button size="sm" onClick={() => setPlanning(true)}>
            Preview plan
          </Button>
        </p>
      ) : null}

      {q.isPending ? (
        <Loading />
      ) : notFranchise ? (
        <Card>
          <EmptyState title="This presentation has no stored shows">It is in AniDB mode: one show per AniDB anime, named from the anime itself. Only a franchise presentation stores shows and seasons.</EmptyState>
        </Card>
      ) : q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      ) : shows.length === 0 ? (
        <Card>
          <EmptyState title="No shows are stored yet">Shows and seasons are assigned at the first publish. Preview the plan to see what would be assigned.</EmptyState>
        </Card>
      ) : (
        <ul className="flex flex-col gap-3">
          {shows.map((show) => (
            <li key={show.id} className="rounded-lg border border-line bg-surface" data-testid="stored-show" data-out-of-order={show.out_of_order || undefined} data-title-changed={show.title_changed || undefined} data-season-order={show.season_order}>
              <div className="flex flex-wrap items-start justify-between gap-3 border-b border-line p-4">
                <div className="min-w-0">
                  <p className="flex flex-wrap items-center gap-2">
                    <span className="font-semibold wrap-anywhere">{showLabel(show)}</span>
                    {show.out_of_order ? (
                      <Badge tone="warn" title={show.automatic_order ? "The season numbers do not follow the order of release; the next publish renumbers them" : "The season numbers do not follow the order of release"}>
                        seasons out of order
                      </Badge>
                    ) : null}
                    {show.season_order === "manual" ? (
                      <Badge tone="accent" title="An order you set; no publish changes it">
                        manual order
                      </Badge>
                    ) : show.automatic_order ? (
                      <Badge title="Every publish keeps the seasons in the order of release">release order</Badge>
                    ) : null}
                    {show.title_changed ? (
                      <Badge tone="info" title="The metadata gives another name now; the stored one is kept until you rename">
                        name changed in metadata
                      </Badge>
                    ) : null}
                  </p>
                  <p className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 font-mono text-xs text-muted">
                    <Badge title="Stored at first publish and kept">frozen</Badge>
                    <span className="min-w-0 wrap-anywhere">{show.folder_name}</span>
                  </p>
                  {show.reordered_at ? (
                    <p className="mt-1 text-xs text-muted" data-testid="reordered-at">
                      Renumbered into release order by a publish on <span className="tnum">{show.reordered_at.slice(0, 10)}</span>
                    </p>
                  ) : null}
                  {show.out_of_order && show.automatic_order ? <p className="mt-1 text-xs text-muted">The next publish puts the seasons in release order.</p> : null}
                  {show.title_changed && show.current_folder_name !== show.folder_name ? (
                    <p className="mt-1 text-xs text-faint wrap-anywhere">
                      Metadata now gives <span className="font-mono text-muted">{show.current_folder_name}</span>
                    </p>
                  ) : null}
                </div>
                <div className="flex flex-wrap gap-2">
                  <Button size="sm" disabled={show.seasons.length < 2} onClick={() => setDialog({ kind: "reorder", show })} aria-label={`Reorder ${show.title}`}>
                    Reorder…
                  </Button>
                  {show.season_order === "manual" ? (
                    <Button size="sm" onClick={() => setDialog({ kind: "release", show })} aria-label={`Back to release order for ${show.title}`}>
                      Back to release order
                    </Button>
                  ) : (
                    <Button size="sm" variant={show.out_of_order && !show.automatic_order ? "primary" : "secondary"} disabled={show.seasons.length < 2} onClick={() => setDialog({ kind: "renumber", show })} aria-label={`Renumber ${show.title}`}>
                      Renumber
                    </Button>
                  )}
                  <Button size="sm" variant={show.title_changed ? "primary" : "secondary"} onClick={() => setDialog({ kind: "rename-metadata", show })} aria-label={`Rename ${show.title} from metadata`}>
                    Rename from metadata
                  </Button>
                  <Button size="sm" onClick={() => setDialog({ kind: "rename", show })} aria-label={`Rename ${show.title}`}>
                    Rename…
                  </Button>
                </div>
              </div>
              <ShowIdControl presentation={presentation} show={show} onDone={done} />
              <table className="rtable">
                <thead>
                  <tr>
                    <th className="num">Season</th>
                    <th>Title in file names</th>
                    <th>Season title</th>
                    <th>Released</th>
                    <th className="num">Release order</th>
                    <th>
                      <span className="sr-only">Actions</span>
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {show.seasons.map((s) => {
                    const off = s.season !== s.chronological_position;
                    return (
                      <tr key={s.anime_id} data-testid="stored-season" data-out-of-order={off || undefined}>
                        <td data-label="Season" className="num font-medium">
                          {s.season}
                        </td>
                        <td data-label="Title in file names">
                          <div className="flex min-w-0 items-start gap-2.5">
                            <SeasonPoster presentationId={presentation.id} showId={show.id} season={s.season} />
                            <div className="min-w-0">
                            <span className="wrap-anywhere">{s.title}</span>
                            {s.manual ? <Badge tone="accent" className="ml-2" title="Placed by a person">manual</Badge> : null}
                            {s.current_title && s.current_title !== s.title ? <span className="mt-0.5 block text-xs text-faint wrap-anywhere">metadata now: {s.current_title}</span> : null}
                            <span className="mt-0.5 block text-xs text-faint tnum">{s.aid ? `AniDB ${s.aid}` : "provisional"}</span>
                            {s.franchise_show_id ? (
                              <span className="mt-0.5 block text-xs text-warn wrap-anywhere" data-testid="season-franchise-show">
                                Its franchise is in {s.franchise_show}
                              </span>
                            ) : null}
                            </div>
                          </div>
                        </td>
                        <td data-label="Season title" className="text-muted">
                          {s.season_title || "–"}
                        </td>
                        <td data-label="Released" className="tnum">
                          {s.start_date || <span className="text-faint">unknown</span>}
                          {s.start_date && s.start_date_source ? <span className="block text-xs text-faint">from {DATE_SOURCES[s.start_date_source] ?? s.start_date_source}</span> : null}
                        </td>
                        <td data-label="Release order" className="num">
                          <span className={off ? "font-medium text-warn" : "text-muted"} title={off ? `It was released ${s.chronological_position}. in this show and is stored as season ${s.season}` : undefined}>
                            {s.chronological_position}
                            {off ? " ≠ season" : ""}
                          </span>
                        </td>
                        <td data-label="">
                          <div className="flex flex-wrap justify-end gap-1">
                            {s.franchise_show_id ? (
                              <Button size="sm" variant="secondary" onClick={() => setDialog({ kind: "place", show, season: s, suggestShow: s.franchise_show_id })} aria-label={`Move ${s.title} to ${s.franchise_show}`}>
                                Move to {s.franchise_show}…
                              </Button>
                            ) : null}
                            <Button size="sm" variant="ghost" onClick={() => setDialog({ kind: "place", show, season: s })} aria-label={`Place ${s.title}`}>
                              Place…
                            </Button>
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </li>
          ))}
        </ul>
      )}
      {dialog ? <ShowActionDialog key={`${dialog.kind}:${dialog.show.id}:${dialog.kind === "place" ? dialog.season.anime_id : 0}`} presentation={presentation} shows={shows} dialog={dialog} onClose={() => setDialog(null)} onDone={done} /> : null}
      {planning ? <PlanDialog presentation={presentation} onClose={() => setPlanning(false)} /> : null}
    </div>
  );
}

/* ---------- Convert ---------- */

const CONVERT_ERRORS: Record<string, string> = {
  no_targets: "Nothing can be planned: no storage root gives the links a target yet.",
  too_many_removals: "The conversion would remove more of the published links than the removal gate allows.",
  convert_failed: "The conversion did not go through.",
};

function otherMode(mode: string): PresentationMode {
  return mode === "franchise" ? "anidb" : "franchise";
}

/** The plan of a conversion, as the server's dry run answered it. */
export function ConversionPlan({ plan }: { plan: Conversion }) {
  const counts = Object.entries(plan.op_counts ?? {}).sort((a, b) => b[1] - a[1]);
  const SHOWN = 12;
  return (
    <div className="flex flex-col gap-4" data-testid="conversion-plan">
      <p className="text-sm text-muted">
        A dry run: nothing was changed. In {modeLabel(plan.to_mode)} mode the published tree would hold <strong className="text-fg tnum">{num(plan.desired.links)}</strong> links in{" "}
        <strong className="text-fg tnum">{num(plan.desired.shows)}</strong> shows.
      </p>
      <section aria-label="Operation counts" className="flex flex-col gap-2">
        <h3 className="flex items-baseline gap-2 text-sm font-semibold">
          Operations <span className="text-xs font-normal text-faint tnum">{num(plan.ops_total)}</span>
        </h3>
        {counts.length === 0 ? (
          <p className="text-sm text-muted">No operation on disk: only the mode would change.</p>
        ) : (
          <ul className="grid grid-cols-2 gap-2 sm:grid-cols-4" data-testid="conversion-op-counts">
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
        <Count label={`Removals (${percent(plan.remove_fraction)} of ${num(plan.owned_links)} links)`} value={plan.removals} tone={plan.remove_fraction > REMOVE_GATE ? "danger" : "warn"} />
        <Count label="Held operations" value={plan.held_total} tone="warn" />
        <Count label="Conflicts" value={plan.conflicts_total} tone="danger" />
        <Count label="Drifted entries" value={plan.drifted_total} tone="warn" />
        <Count label="Foreign files" value={plan.foreign_total} tone="warn" />
        <Count label="New shows" value={plan.new_shows.length} />
        <Count label="New seasons" value={plan.new_seasons.length} />
        <Count label="Seasons out of airing order" value={plan.out_of_order_seasons.length} tone="warn" />
      </div>
      {plan.new_shows.length > 0 ? (
        <Section title="New shows" total={plan.new_shows.length} shown={Math.min(SHOWN, plan.new_shows.length)}>
          <ul className="max-h-48 overflow-y-auto rounded-md border border-line text-xs" data-testid="conversion-new-shows">
            {plan.new_shows.slice(0, SHOWN).map((s) => (
              <li key={s.ref} className="border-b border-line px-2.5 py-1.5 font-mono wrap-anywhere last:border-b-0">
                {s.folder_name}
              </li>
            ))}
          </ul>
        </Section>
      ) : null}
      {plan.new_seasons.length > 0 ? (
        <Section title="New seasons" total={plan.new_seasons.length} shown={Math.min(SHOWN, plan.new_seasons.length)}>
          <ul className="max-h-48 overflow-y-auto rounded-md border border-line text-xs" data-testid="conversion-new-seasons">
            {plan.new_seasons.slice(0, SHOWN).map((s) => (
              <li key={s.anime_id} className="flex flex-wrap items-baseline gap-x-3 border-b border-line px-2.5 py-1.5 last:border-b-0">
                <span className="tnum">Season {s.season}</span>
                <span className="min-w-0 wrap-anywhere">{s.title}</span>
                <span className="ml-auto text-faint tnum">{s.aid ? `AniDB ${s.aid}` : "provisional"}</span>
              </li>
            ))}
          </ul>
        </Section>
      ) : null}
      {plan.title_changes.length > 0 ? (
        <p className="text-xs text-muted">
          <span className="tnum">{num(plan.title_changes.length)}</span> stored names differ from what the metadata gives now; they are kept.
        </p>
      ) : null}
    </div>
  );
}

/**
 * Converting a presentation to the other mode. The dialog first asks for a
 * dry run and shows its plan; only then is the conversion offered. Force is
 * offered only after the server refused the conversion over its removal
 * gate, and then needs the typed phrase.
 */
export function ConvertDialog({ presentation, onClose }: { presentation: Presentation; onClose: () => void }) {
  const client = useQueryClient();
  const to = otherMode(presentation.mode);
  const plan = useQuery({
    // Outside the "presentations" family on purpose: the conversion itself invalidates that family.
    queryKey: ["convert-plan", presentation.id, to],
    queryFn: () => api.post<Conversion>("/presentations/{id}/convert", { params: { id: presentation.id }, body: { mode: to, dry_run: true } }),
    staleTime: 0,
    gcTime: 0,
    retry: false,
  });
  const [typed, setTyped] = useState("");
  const phrase = forcePhrase(presentation.name);
  const convert = useMutation({
    mutationFn: (force: boolean) => api.post<Conversion>("/presentations/{id}/convert", { params: { id: presentation.id }, body: force ? { mode: to, force: true, confirm: typed } : { mode: to } }),
    onSuccess: (r) => {
      toast.ok(`Converted to ${modeLabel(r.to_mode)} mode`, presentation.name);
      void client.invalidateQueries({ queryKey: qk.presentations });
      void client.invalidateQueries({ queryKey: qk.anime });
      void client.invalidateQueries({ queryKey: qk.jobs });
    },
  });
  const err = convert.error instanceof ApiError ? convert.error : null;
  // Force is the answer to one refusal only, and stays on offer once the server gave it.
  const [gated, setGated] = useState(false);
  if (err?.code === "too_many_removals" && !gated) setGated(true);
  const planErr = plan.error instanceof ApiError ? plan.error : null;
  const done = convert.data;
  const result = Object.entries(done?.result ?? {});
  return (
    <Dialog
      open
      onClose={onClose}
      size="lg"
      title={`Convert ${presentation.name} to ${modeLabel(to)} mode`}
      description={`${modeLabel(presentation.mode)} → ${modeLabel(to)}. ${MODES.find((m) => m.value === to)?.explanation ?? ""} The conversion publishes in the new mode at once: every link keeps its target and moves to its new path.`}
      footer={
        done ? (
          <Button variant="primary" onClick={onClose}>
            Done
          </Button>
        ) : (
          <>
            {gated ? (
              <div className="mr-auto flex min-w-0 flex-1 flex-col gap-1">
                <label htmlFor="convert-force-confirm" className="text-xs text-muted">
                  To lift the removal gate, type <code className="text-fg">{phrase}</code>
                </label>
                <Input id="convert-force-confirm" value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" spellCheck={false} aria-invalid={err?.fields.confirm ? true : undefined} />
              </div>
            ) : null}
            <Button variant="ghost" onClick={onClose} disabled={convert.isPending}>
              Cancel
            </Button>
            <Button onClick={() => void plan.refetch()} busy={plan.isFetching} disabled={convert.isPending}>
              Plan again
            </Button>
            {gated ? (
              <Button variant="danger" busy={convert.isPending} disabled={!plan.data || plan.isFetching || typed !== phrase} onClick={() => convert.mutate(true)}>
                Force convert
              </Button>
            ) : (
              <Button variant="primary" busy={convert.isPending} disabled={!plan.data || plan.isFetching} onClick={() => convert.mutate(false)}>
                Convert
              </Button>
            )}
          </>
        )
      }
    >
      <div className="flex flex-col gap-4" data-testid="convert-dialog">
        {done ? (
          <div role="status" className="flex flex-col gap-2 text-sm" data-testid="conversion-done">
            <p className="font-medium">
              {presentation.name} is in {modeLabel(done.to_mode)} mode now. <span className="tnum">{num(done.ops_total)}</span> operations were planned.
            </p>
            {result.length > 0 ? (
              <ul className="flex flex-wrap gap-1.5">
                {result.map(([k, n]) => (
                  <li key={k}>
                    <Badge tone={n > 0 && /fail|drift/i.test(k) ? "danger" : "neutral"}>
                      {num(n)} {humanize(k).toLowerCase()}
                    </Badge>
                  </li>
                ))}
              </ul>
            ) : null}
            <p className="text-xs text-muted">The media server was told about the directories that changed, when one is configured.</p>
          </div>
        ) : plan.isPending ? (
          <Loading label="Planning the conversion" />
        ) : plan.isError ? (
          planErr && CONVERT_ERRORS[planErr.code] ? (
            <div role="alert" className="flex flex-col gap-1 rounded-md border border-warn/30 bg-warn-soft p-3 text-sm" data-testid="conversion-refused" data-code={planErr.code}>
              <p className="font-medium">{CONVERT_ERRORS[planErr.code]}</p>
              <p className="text-xs text-muted wrap-anywhere">{planErr.message}</p>
            </div>
          ) : (
            <ErrorState error={plan.error} retry={() => void plan.refetch()} title="The conversion could not be planned" />
          )
        ) : (
          <ConversionPlan plan={plan.data} />
        )}
        {!done && convert.error ? (
          err && CONVERT_ERRORS[err.code] ? (
            <div role="alert" className="flex flex-col gap-1 rounded-md border border-danger/30 bg-danger-soft p-3 text-sm" data-testid="conversion-refused" data-code={err.code}>
              <p className="font-medium text-danger">{CONVERT_ERRORS[err.code]}</p>
              <p className="text-xs text-muted wrap-anywhere">{err.message}</p>
              {err.code === "too_many_removals" ? <p className="text-xs text-muted">Nothing was changed. Check the plan above; forcing lifts the gate for this conversion only.</p> : null}
            </div>
          ) : (
            <ErrorState error={convert.error} title="The presentation was not converted" />
          )
        ) : null}
      </div>
    </Dialog>
  );
}

/* ---------- Delete ---------- */

interface InUse {
  shows?: number;
  seasons?: number;
  links?: number;
  [key: string]: unknown;
}

/**
 * Deleting a presentation. One that owns nothing goes at once. One that
 * owns published entries is refused by the server until `unpublish` is
 * asked for, and that is asked for here only after the counts were shown.
 */
export function DeletePresentationDialog({ presentation, onClose }: { presentation: Presentation; onClose: () => void }) {
  const client = useQueryClient();
  const [unpublish, setUnpublish] = useState(false);
  const [typed, setTyped] = useState("");
  const remove = useMutation({
    mutationFn: (withUnpublish: boolean) => api.delete("/presentations/{id}", { params: { id: presentation.id }, ...(withUnpublish ? { body: { unpublish: true } } : {}) }),
    onSuccess: (_r, withUnpublish) => {
      toast.ok("Presentation deleted", withUnpublish ? `${presentation.name} · what Kura published under its root was removed` : presentation.name);
      void client.invalidateQueries({ queryKey: qk.presentations });
      void client.invalidateQueries({ queryKey: qk.anime });
      onClose();
    },
  });
  const err = remove.error instanceof ApiError ? remove.error : null;
  const inUse = err?.code === "presentation_in_use";
  const incomplete = err?.code === "unpublish_incomplete";
  const counts = inUse && err.details && typeof err.details === "object" ? Object.entries(err.details as InUse).filter(([, v]) => typeof v === "number" && v > 0) : [];
  const ready = !inUse || (unpublish && typed === presentation.name);
  return (
    <Dialog
      open
      onClose={onClose}
      size="md"
      title={`Delete ${presentation.name}?`}
      description="The presentation and its stored shows and seasons are deleted. The library, its files and its identifications are not touched."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="danger" busy={remove.isPending} disabled={!ready} onClick={() => remove.mutate(inUse && unpublish)}>
            {inUse ? "Unpublish and delete" : "Delete presentation"}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3 text-sm" data-testid="delete-presentation">
        <p className="font-mono text-xs wrap-anywhere">{presentation.root_path}</p>
        {inUse ? (
          <div role="alert" className="flex flex-col gap-3 rounded-md border border-warn/30 bg-warn-soft p-3">
            <p>
              <strong>This presentation still owns published entries.</strong> It cannot be deleted while it does.
            </p>
            {counts.length > 0 ? (
              <ul className="flex flex-wrap gap-1.5" data-testid="in-use-counts">
                {counts.map(([k, v]) => (
                  <li key={k}>
                    <Badge tone="warn">
                      {num(v as number)} {k.replace(/_/g, " ")}
                    </Badge>
                  </li>
                ))}
              </ul>
            ) : null}
            <Checkbox
              label="Unpublish first"
              hint="Removes the links, sidecar files and directories Kura created under this root, through the publisher. Nothing Kura did not create is touched. The media server is not told: rescan it yourself."
              checked={unpublish}
              onChange={(e) => setUnpublish(e.target.checked)}
            />
            {unpublish ? (
              <Field label={`Type ${presentation.name} to confirm`}>
                {(a) => <Input {...a} value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" spellCheck={false} />}
              </Field>
            ) : null}
          </div>
        ) : null}
        {incomplete ? (
          <p role="alert" className="rounded-md border border-danger/30 bg-danger-soft p-3">
            <strong className="text-danger">The unpublish stopped part-way.</strong> The publisher held an entry back (it drifted, or its target is on a mount that is not healthy), so the presentation was kept. Preview its plan to see what is held.
          </p>
        ) : null}
        {err && !inUse && !incomplete ? <ErrorState error={err} title="The presentation was not deleted" /> : null}
        {remove.error && !err ? <ErrorState error={remove.error} title="The presentation was not deleted" /> : null}
      </div>
    </Dialog>
  );
}

export function PresentationManager({ showsOf, onShows }: { showsOf?: number | undefined; onShows?: ((id: number | undefined) => void) | undefined } = {}) {
  const q = useQuery(presentationsQuery);
  const [editing, setEditing] = useState<Presentation | "new" | null>(null);
  const [planning, setPlanning] = useState<Presentation | null>(null);
  const [removing, setRemoving] = useState<Presentation | null>(null);
  const [converting, setConverting] = useState<Presentation | null>(null);
  if (q.isPending) return <Loading />;
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  const open = showsOf === undefined ? undefined : q.data.items.find((p) => p.id === showsOf);
  if (open) return <ShowsView presentation={open} onBack={() => onShows?.(undefined)} />;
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
              <div className="flex flex-wrap gap-2">
                {p.mode === "franchise" && onShows ? (
                  <Button size="sm" onClick={() => onShows(p.id)}>
                    Shows
                  </Button>
                ) : null}
                <Button size="sm" onClick={() => setEditing(p)}>
                  Edit
                </Button>
                <Button size="sm" onClick={() => setConverting(p)} title={`Plans the conversion first; nothing changes until you confirm. ${MODES.find((m) => m.value === otherMode(p.mode))?.explanation ?? ""}`}>
                  Convert to {modeLabel(otherMode(p.mode))}…
                </Button>
                <Button size="sm" variant="danger" icon={<IconTrash size={14} />} onClick={() => setRemoving(p)}>
                  Delete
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
      {removing ? <DeletePresentationDialog presentation={removing} onClose={() => setRemoving(null)} /> : null}
      {converting ? <ConvertDialog presentation={converting} onClose={() => setConverting(null)} /> : null}
    </div>
  );
}
