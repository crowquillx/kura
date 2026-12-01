import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useState } from "react";
import { api, ApiError, request } from "../api/client";
import { presentationShowsQuery, presentationsQuery, qk } from "../api/queries";
import type { Enqueued, ItemList, Plan, Presentation, PresentationMode, PresentationShow, PresentationShowSeason } from "../api/types";
import { cx, humanize, num, percent } from "../lib/format";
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

/* ---------- Shows: the stored layout of a franchise presentation ---------- */

/** What a renumber would store: seasons 1 to n in the order of first airing. */
export function renumbered(show: PresentationShow): { season: PresentationShowSeason; to: number }[] {
  return [...show.seasons]
    .sort((a, b) => a.chronological_position - b.chronological_position || a.season - b.season)
    .map((season, i) => ({ season, to: i + 1 }));
}

function showLabel(s: Pick<PresentationShow, "title" | "year">): string {
  return s.year ? `${s.title} (${s.year})` : s.title;
}

const LAYOUT_NOTE = "This changes the stored layout only. Nothing moves on disk now: the links move at the next publish.";

type ShowDialog =
  | { kind: "renumber"; show: PresentationShow }
  | { kind: "rename-metadata"; show: PresentationShow }
  | { kind: "rename"; show: PresentationShow }
  | { kind: "place"; show: PresentationShow; season: PresentationShowSeason };

const LAYOUT_ERRORS: Record<string, string> = {
  season_taken: "That show already has a season with this number.",
  folder_taken: "Another show of this presentation already has that folder name.",
  not_placed: "This anime has no season in the presentation yet: choose a show for it, or a show of its own.",
  not_franchise: "This presentation is not in franchise mode and has no stored shows.",
};

function layoutProblem(e: unknown): string | undefined {
  if (!(e instanceof ApiError)) return undefined;
  return LAYOUT_ERRORS[e.code] ?? e.fields.layout;
}

function Change({ from, to }: { from: string; to: string }) {
  return from === to ? (
    <span className="text-faint">unchanged</span>
  ) : (
    <>
      <span className="text-faint line-through">{from}</span> <span aria-hidden="true">→</span> <span className="font-medium">{to}</span>
    </>
  );
}

/** A preview of what an action stores, and the confirmation that stores it. */
function ShowActionDialog({ presentation, shows, dialog, onClose, onDone }: { presentation: Presentation; shows: PresentationShow[]; dialog: ShowDialog; onClose: () => void; onDone: (show: PresentationShow, what: string) => void }) {
  const { show } = dialog;
  const [title, setTitle] = useState(dialog.kind === "place" ? dialog.season.title : show.title);
  const [year, setYear] = useState(show.year ? String(show.year) : "");
  const [target, setTarget] = useState<"season" | "show" | "own">("season");
  const [targetShow, setTargetShow] = useState("");
  const [season, setSeason] = useState(dialog.kind === "place" ? String(dialog.season.season) : "");
  const others = shows.filter((s) => s.id !== show.id);

  const run = useMutation({
    mutationFn: () => {
      const params = { id: presentation.id, show_id: show.id };
      switch (dialog.kind) {
        case "renumber":
          return api.post<PresentationShow>("/presentations/{id}/shows/{show_id}/renumber", { params });
        case "rename-metadata":
          return api.post<PresentationShow>("/presentations/{id}/shows/{show_id}/rename", { params });
        case "rename":
          return api.post<PresentationShow>("/presentations/{id}/shows/{show_id}/rename", { params, body: { title: title.trim(), year: year.trim() === "" ? 0 : Number(year) } });
        case "place": {
          const body: { show_id?: number; own_show?: boolean; season?: number; title?: string } = {};
          if (target === "show") body.show_id = Number(targetShow);
          if (target === "own") body.own_show = true;
          if (target !== "own" && season.trim() !== "" && (target === "show" || Number(season) !== dialog.season.season)) body.season = Number(season);
          if (title.trim() !== dialog.season.title) body.title = title.trim();
          return api.put<PresentationShow>("/presentations/{id}/seasons/{anime_id}", { params: { id: presentation.id, anime_id: dialog.season.anime_id }, body });
        }
      }
    },
    onSuccess: (s) => onDone(s, DONE[dialog.kind]),
  });
  const problem = layoutProblem(run.error);
  const fields = run.error instanceof ApiError ? run.error.fields : {};
  const other = run.error && !problem && Object.keys(fields).length === 0 ? run.error : null;

  const heading: Record<ShowDialog["kind"], string> = {
    renumber: `Renumber the seasons of ${show.title}?`,
    "rename-metadata": `Take the names of ${show.title} from metadata?`,
    rename: `Rename ${show.title}`,
    place: `Place ${dialog.kind === "place" ? dialog.season.current_title || dialog.season.title : ""}`,
  };
  const placeUnchanged = dialog.kind === "place" && target === "season" && Number(season) === dialog.season.season && title.trim() === dialog.season.title;
  const disabled =
    (dialog.kind === "rename" && (title.trim() === "" || (year.trim() !== "" && !/^\d{4}$/.test(year.trim())))) ||
    (dialog.kind === "place" && ((target === "show" && targetShow === "") || (target !== "own" && season.trim() !== "" && !/^[1-9]\d?$|^100$/.test(season.trim())) || placeUnchanged || title.trim() === ""));

  return (
    <Dialog
      open
      onClose={onClose}
      size="md"
      title={heading[dialog.kind]}
      description={LAYOUT_NOTE}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={run.isPending}>
            Cancel
          </Button>
          <Button variant="primary" busy={run.isPending} disabled={disabled} onClick={() => run.mutate()}>
            {CONFIRM[dialog.kind]}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3 text-sm" data-testid="show-action-preview" data-action={dialog.kind}>
        {dialog.kind === "renumber" ? (
          <>
            <p className="text-muted">The seasons are numbered 1 to {show.seasons.length} in the order they first aired.</p>
            <ul className="rounded-md border border-line">
              {renumbered(show).map(({ season: s, to }) => (
                <li key={s.anime_id} className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 border-b border-line px-3 py-1.5 last:border-b-0" data-changed={s.season !== to || undefined}>
                  <span className="w-36 shrink-0 tnum">
                    <Change from={`Season ${s.season}`} to={`Season ${to}`} />
                  </span>
                  <span className="min-w-0 wrap-anywhere">{s.title}</span>
                  <span className="ml-auto text-xs text-faint tnum">{s.start_date || "no air date"}</span>
                </li>
              ))}
            </ul>
          </>
        ) : null}
        {dialog.kind === "rename-metadata" ? (
          <>
            <p className="text-muted">The show's title, year and folder and the titles its file names carry are derived again from the metadata as it is now.</p>
            <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1.5">
              <dt className="text-faint">Folder</dt>
              <dd className="font-mono text-xs wrap-anywhere">
                <Change from={show.folder_name} to={show.current_folder_name} />
              </dd>
              {show.seasons.map((s) => (
                <div key={s.anime_id} className="contents">
                  <dt className="text-faint tnum">Season {s.season}</dt>
                  <dd className="wrap-anywhere">
                    <Change from={s.title} to={s.current_title || s.title} />
                  </dd>
                </div>
              ))}
            </dl>
          </>
        ) : null}
        {dialog.kind === "rename" ? (
          <>
            <Field label="Show title" hint={`Stored now: ${show.title}. The metadata gives the folder “${show.current_folder_name}”.`} error={fields.title}>
              {(a) => <Input {...a} value={title} onChange={(e) => setTitle(e.target.value)} data-autofocus="" />}
            </Field>
            <Field label="Year" hint="Four digits, or empty for no year in the folder name." error={fields.year}>
              {(a) => <Input {...a} value={year} onChange={(e) => setYear(e.target.value)} inputMode="numeric" className="max-w-32 tnum" />}
            </Field>
            <p className="text-xs text-muted">
              The show folder is named again from <code>{year.trim() ? `${title.trim()} (${year.trim()})` : title.trim()}</code>; the season titles stay as they are.
            </p>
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
              <p className="text-xs text-muted">It becomes season 1 of a new show named from its own metadata. A show left without seasons is deleted.</p>
            )}
            <Field label="Title in file names" hint={dialog.season.current_title && dialog.season.current_title !== dialog.season.title ? `The metadata gives “${dialog.season.current_title}” now.` : "The stored title its published file names carry."} error={fields.title}>
              {(a) => <Input {...a} value={title} onChange={(e) => setTitle(e.target.value)} />}
            </Field>
          </>
        ) : null}
        {problem ? (
          <p role="alert" className="text-sm text-danger">
            {problem}
          </p>
        ) : null}
        {other ? <ErrorState error={other} title="The layout was not changed" /> : null}
      </div>
    </Dialog>
  );
}

const CONFIRM: Record<ShowDialog["kind"], string> = { renumber: "Renumber", "rename-metadata": "Rename from metadata", rename: "Rename show", place: "Place anime" };
const DONE: Record<ShowDialog["kind"], string> = { renumber: "Seasons renumbered", "rename-metadata": "Names taken from metadata", rename: "Show renamed", place: "Anime placed" };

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
            Show folders, season numbers and the titles in file names are stored when they are first published and then kept, so a media server never sees a show move by itself. Change them here on purpose.
          </p>
        </div>
        <Button variant="primary" onClick={() => setPlanning(true)}>
          Preview plan
        </Button>
      </div>

      {changed ? (
        <p role="status" className="flex flex-wrap items-center gap-3 rounded-md border border-accent/30 bg-accent-soft px-3 py-2 text-sm" data-testid="layout-changed">
          <span className="min-w-0 flex-1 basis-60">The stored layout changed. Nothing moved on disk: preview the plan to see the links a publish would move.</span>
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
            <li key={show.id} className="rounded-lg border border-line bg-surface" data-testid="stored-show" data-out-of-order={show.out_of_order || undefined} data-title-changed={show.title_changed || undefined}>
              <div className="flex flex-wrap items-start justify-between gap-3 border-b border-line p-4">
                <div className="min-w-0">
                  <p className="flex flex-wrap items-center gap-2">
                    <span className="font-semibold wrap-anywhere">{showLabel(show)}</span>
                    {show.out_of_order ? (
                      <Badge tone="warn" title="The season numbers do not follow the order of first airing">
                        seasons out of order
                      </Badge>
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
                  {show.title_changed && show.current_folder_name !== show.folder_name ? (
                    <p className="mt-1 text-xs text-faint wrap-anywhere">
                      Metadata now gives <span className="font-mono text-muted">{show.current_folder_name}</span>
                    </p>
                  ) : null}
                </div>
                <div className="flex flex-wrap gap-2">
                  <Button size="sm" variant={show.out_of_order ? "primary" : "secondary"} disabled={show.seasons.length < 2} onClick={() => setDialog({ kind: "renumber", show })} aria-label={`Renumber ${show.title}`}>
                    Renumber
                  </Button>
                  <Button size="sm" variant={show.title_changed ? "primary" : "secondary"} onClick={() => setDialog({ kind: "rename-metadata", show })} aria-label={`Rename ${show.title} from metadata`}>
                    Rename from metadata
                  </Button>
                  <Button size="sm" onClick={() => setDialog({ kind: "rename", show })} aria-label={`Rename ${show.title}`}>
                    Rename…
                  </Button>
                </div>
              </div>
              <table className="rtable">
                <thead>
                  <tr>
                    <th className="num">Season</th>
                    <th>Title in file names</th>
                    <th>Season title</th>
                    <th>First aired</th>
                    <th className="num">Airing order</th>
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
                          <div className="min-w-0">
                            <span className="wrap-anywhere">{s.title}</span>
                            {s.manual ? <Badge tone="accent" className="ml-2" title="Placed by a person">manual</Badge> : null}
                            {s.current_title && s.current_title !== s.title ? <span className="mt-0.5 block text-xs text-faint wrap-anywhere">metadata now: {s.current_title}</span> : null}
                            <span className="mt-0.5 block text-xs text-faint tnum">{s.aid ? `AniDB ${s.aid}` : "provisional"}</span>
                          </div>
                        </td>
                        <td data-label="Season title" className="text-muted">
                          {s.season_title || "–"}
                        </td>
                        <td data-label="First aired" className="tnum">
                          {s.start_date || <span className="text-faint">unknown</span>}
                        </td>
                        <td data-label="Airing order" className="num">
                          <span className={off ? "font-medium text-warn" : "text-muted"} title={off ? `It aired ${s.chronological_position}. in this show and is stored as season ${s.season}` : undefined}>
                            {s.chronological_position}
                            {off ? " ≠ season" : ""}
                          </span>
                        </td>
                        <td data-label="">
                          <div className="flex justify-end">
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
    </div>
  );
}
