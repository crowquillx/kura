import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState } from "react";
import { api } from "../../api/client";
import { assetQuery, candidatesQuery, identificationQuery, qk, reviewQueueQuery } from "../../api/queries";
import type { Candidate, ConfirmBody, ConfirmResult, Dashboard, Evidence, IdentificationListItem } from "../../api/types";
import { basename, bytes, cx, episodeText, num } from "../../lib/format";
import { originName, viaText } from "../../lib/identification";
import { reasonLabel, reasonText } from "../../lib/reasons";
import { ReasonBadge } from "../../ui/Reason";
import { Tooltip } from "../../ui/Tooltip";
import { IconChevronLeft, IconFolder, IconHelp, IconX } from "../../ui/icons";
import { Badge, Button, Card, Checkbox, EmptyState, ErrorState, Loading, Skeleton, StateBadge } from "../../ui/primitives";
import { toast } from "../../ui/Toast";
import { TokenLegend, TokenText } from "../../ui/TokenText";
import { EvidenceTable, evidenceName, ParsedFacts, reasonSentence, sameRefs, splitProvenance, UnreferencedBadge } from "../why";
import { AssignFilesDialog } from "../assignfiles";
import { BulkConfirmDialog, ManualAssignDialog, ShortcutsDialog } from "./dialogs";
import { dashboardWithoutReview, flatten, groupByFolder, keyAction, keyIsTaken, neighbour, type QueueData, queueItems, queueWithoutItem, step } from "./logic";
import { type Reopen, useReopen } from "./undo";

export interface ReviewFolder {
  name: string;
  rootId: number;
}

export interface ReviewWorkspaceProps {
  reason: string | undefined;
  /** The item named by the address. Without one, a wide screen shows the first item. */
  selectedId: number | undefined;
  onSelect: (id: number | undefined) => void;
  onReason: (reason: string | undefined) => void;
  /** Only the files of one release folder. */
  folder?: ReviewFolder | undefined;
  onFolder?: ((folder: ReviewFolder | undefined) => void) | undefined;
}

type Decision =
  | { kind: "confirm"; item: IdentificationListItem; body: ConfirmBody; label: string }
  | { kind: "reject" | "ignore"; item: IdentificationListItem };

interface Snapshot {
  lists: [readonly unknown[], QueueData | undefined][];
  dashboard: Dashboard | undefined;
  selected: number | undefined;
}

const PAST = { confirm: "Confirmed", reject: "Rejected", ignore: "Ignored" } as const;

/**
 * Decisions are optimistic: the item leaves the queue and the next one is
 * selected before the server answers. A refusal puts everything back.
 */
function useDecision(selectedId: number | undefined, visible: IdentificationListItem[], onSelect: (id: number | undefined) => void, undo: (r: Reopen) => void) {
  const client = useQueryClient();
  return useMutation<ConfirmResult, unknown, Decision, Snapshot>({
    mutationFn: (d) => {
      const params = { id: d.item.id };
      if (d.kind === "confirm") return api.post<ConfirmResult>("/identifications/{id}/confirm", { params, body: d.body });
      return api.post<ConfirmResult>(d.kind === "reject" ? "/identifications/{id}/reject" : "/identifications/{id}/ignore", { params, body: {} });
    },
    onMutate: async (d) => {
      const listKey = [...qk.identifications, "queue"];
      await Promise.all([client.cancelQueries({ queryKey: listKey }), client.cancelQueries({ queryKey: qk.dashboard })]);
      const lists = client.getQueriesData<QueueData>({ queryKey: listKey });
      const dashboard = client.getQueryData<Dashboard>(qk.dashboard);
      for (const [key, data] of lists) {
        if (data) client.setQueryData(key, queueWithoutItem(data, d.item.id));
      }
      if (dashboard) client.setQueryData(qk.dashboard, dashboardWithoutReview(dashboard, d.item.reason));
      // With an explicit selection, move it to the neighbour; without one the
      // first remaining item is shown anyway.
      if (selectedId !== undefined) onSelect(neighbour(visible, d.item.id)?.id);
      return { lists: lists as Snapshot["lists"], dashboard, selected: selectedId };
    },
    onError: (err, d, snap) => {
      if (snap) {
        for (const [key, page] of snap.lists) client.setQueryData(key, page);
        if (snap.dashboard) client.setQueryData(qk.dashboard, snap.dashboard);
        onSelect(snap.selected ?? d.item.id);
      }
      toast.error(`Not ${PAST[d.kind].toLowerCase()}: ${basename(d.item.asset.rel_path)}`, err);
    },
    onSuccess: (res, d) => {
      const file = basename(d.item.asset.rel_path);
      const rule =
        res.remembered && typeof res.rerun_job_id === "number"
          ? ` · rule stored, folder re-identified by job ${res.rerun_job_id}`
          : res.remembered
            ? " · rule stored"
            : "";
      // The answer is the asset's new current identification: the one an undo reopens.
      toast.ok(d.kind === "confirm" ? `Confirmed as ${d.label}` : PAST[d.kind], file + rule, typeof res.id === "number" ? { label: "Undo", onClick: () => undo({ id: res.id, file }) } : undefined);
    },
    onSettled: () => {
      for (const key of [qk.identifications, qk.dashboard, qk.anime, qk.assets, qk.findings, qk.rules, qk.jobs]) void client.invalidateQueries({ queryKey: key });
    },
  });
}

function supporting(evidence: Evidence[], c: Candidate): { e: Evidence; via: string; confidence: string | undefined }[] {
  const out: { e: Evidence; via: string; confidence: string | undefined }[] = [];
  for (const e of evidence) {
    const r = e.readings.find((x) => sameRefs(x.refs, c.refs));
    if (r) out.push({ e, via: r.via, confidence: r.mapping_confidence });
  }
  return out;
}

function CandidateCard({
  index,
  candidate,
  titles,
  evidence,
  disabled,
  onConfirm,
}: {
  index: number;
  candidate: Candidate;
  titles: Map<number, string>;
  evidence: Evidence[] | undefined;
  disabled: boolean;
  onConfirm: () => void;
}) {
  const aids = [...new Set(candidate.refs.map((r) => r.aid))];
  const rows = evidence ? supporting(evidence, candidate) : undefined;
  return (
    <li className="flex min-w-0 flex-col rounded-lg border border-line bg-surface" data-testid="candidate">
      <div className="flex items-start gap-3 border-b border-line p-3">
        <kbd className="mt-0.5">{index + 1}</kbd>
        <div className="min-w-0 flex-1">
          <p className="font-semibold wrap-anywhere">
            {aids.map((aid) => titles.get(aid) ?? `AniDB ${aid}`).join(" + ")}
            <span className="ml-2 tnum text-accent">
              {candidate.refs.length === 1 ? "episode " : "episodes "}
              {episodeText(candidate.refs)}
            </span>
          </p>
          <p className="text-xs text-faint tnum">{aids.map((a) => `aid ${a}`).join(", ")}</p>
        </div>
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
              return (
                <li key={e.id} className="text-xs">
                  <p className="flex flex-wrap items-center gap-1.5">
                    <span className="font-medium text-fg">{evidenceName(e.kind)}</span>
                    {origin ? <Badge>{originName(origin)}</Badge> : null}
                    {confidence ? <StateBadge value={confidence} /> : null}
                    <span className="text-faint">by {viaText(via)}</span>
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

function Detail({
  item,
  position,
  total,
  remember,
  setRemember,
  busy,
  decide,
  openManual,
  openBulk,
  openAssign,
  onBack,
}: {
  item: IdentificationListItem;
  position: number;
  total: number;
  remember: boolean;
  setRemember: (v: boolean) => void;
  busy: boolean;
  decide: (d: Decision) => void;
  openManual: () => void;
  openBulk: () => void;
  openAssign: () => void;
  onBack: () => void;
}) {
  const ident = useQuery(identificationQuery(item.id));
  const asset = useQuery(assetQuery(item.asset_id));
  const named = useQuery(candidatesQuery(item.id, ""));
  const titles = useMemo(() => new Map((named.data?.items ?? []).map((a) => [a.aid, a.title])), [named.data]);
  const candidates = ident.data?.candidates ?? item.candidates;
  const release = asset.data?.release;

  return (
    <section aria-label="Selected item" className="flex min-w-0 flex-col gap-4" data-testid="review-detail" data-id={item.id}>
      <div className="flex flex-wrap items-center gap-2">
        <Button size="sm" variant="ghost" icon={<IconChevronLeft />} onClick={onBack} className="lg:hidden">
          Queue
        </Button>
        <ReasonBadge code={item.reason} family="identification" />
        <span className="text-xs text-faint tnum">
          {position} of {total} · {bytes(item.asset.size)} · {item.asset.storage_root}
        </span>
        {item.asset.state !== "available" ? <StateBadge value={item.asset.state} /> : null}
        {asset.data?.unreferenced ? <UnreferencedBadge /> : null}
        {item.tier_label ? (
          <span className="text-xs text-muted" data-testid="review-tier-label">
            {item.tier_label}
          </span>
        ) : null}
      </div>
      {reasonSentence(item.reason) ? (
        <p className="-mt-2 text-sm text-muted" data-testid="review-reason-text">
          {reasonSentence(item.reason)}
        </p>
      ) : null}

      <Card className="flex flex-col gap-4 p-4">
        <div>
          <h3 className="mb-1 text-xs font-medium text-muted">Release name</h3>
          {asset.isPending ? (
            <p className="font-mono text-sm leading-7 wrap-anywhere">{item.asset.rel_path}</p>
          ) : release ? (
            <TokenText raw={release.name} tokens={release.parsed?.tokens} />
          ) : (
            <p className="font-mono text-sm leading-7 wrap-anywhere">{item.asset.rel_path}</p>
          )}
          {release?.parsed ? (
            <div className="mt-2">
              <ParsedFacts parsed={release.parsed} />
            </div>
          ) : null}
        </div>
        <div>
          <h3 className="mb-1 text-xs font-medium text-muted">
            Library link{(asset.data?.sources.length ?? ident.data?.asset?.sources.length ?? 1) === 1 ? "" : "s"} to this file
          </h3>
          {asset.data ? (
            asset.data.sources.length === 0 ? (
              <p className="text-sm text-faint">No library link points at this file.</p>
            ) : (
              <ul className="flex flex-col gap-1">
                {asset.data.sources.map((s) => (
                  <li key={s.id}>
                    <TokenText raw={s.link_path} tokens={s.parsed?.tokens} />
                  </li>
                ))}
              </ul>
            )
          ) : asset.isError ? (
            <ErrorState error={asset.error} retry={() => void asset.refetch()} />
          ) : (
            <Skeleton className="h-7" />
          )}
        </div>
        <TokenLegend />
      </Card>

      <p className="text-sm text-muted wrap-anywhere" data-testid="review-summary">
        {ident.data?.summary ?? item.summary}
      </p>

      <div>
        <h3 className="mb-2 text-sm font-semibold">
          {candidates.length === 0 ? "No candidate" : candidates.length === 1 ? "One candidate" : `${candidates.length} candidates`}
        </h3>
        {candidates.length === 0 ? (
          <Card>
            <p className="p-4 text-sm text-muted">
              The evidence names no episode for this file. Assign it manually (<kbd>m</kbd>), or reject or ignore it.
            </p>
          </Card>
        ) : (
          <ol className={cx("grid gap-3", candidates.length > 1 && "xl:grid-cols-2")} aria-label="Candidates">
            {candidates.map((c, i) => (
              <CandidateCard
                key={c.label}
                index={i}
                candidate={c}
                titles={titles}
                evidence={ident.data?.evidence}
                disabled={busy}
                onConfirm={() => decide({ kind: "confirm", item, body: { episodes: c.refs.map((r) => ({ aid: r.aid, kind: r.kind, number: r.number })), remember }, label: c.label })}
              />
            ))}
          </ol>
        )}
      </div>

      <Card className="flex flex-col gap-3 p-4">
        <Checkbox
          label={
            <>
              Remember for this release folder <kbd className="ml-1">r</kbd>
            </>
          }
          hint={
            item.asset.release_folder
              ? "When confirming, also store a rule that files in this folder belong to the confirmed anime: when this file's name states a season, only the files that state the same season or none. The rest of the folder is identified again at once."
              : "This file has no release folder to scope a rule to."
          }
          checked={remember}
          disabled={!item.asset.release_folder}
          onChange={(e) => setRemember(e.target.checked)}
        />
        <div className="flex flex-wrap gap-2">
          <Button onClick={openManual}>
            Assign manually <kbd>m</kbd>
          </Button>
          <Button onClick={openBulk} disabled={!item.asset.release_folder} icon={<IconFolder />}>
            Confirm whole folder <kbd>b</kbd>
          </Button>
          {item.asset.acquisition_id && (item.asset.acquisition_review_files ?? 0) >= 2 ? (
            <Button onClick={openAssign}>Assign the download&apos;s {num(item.asset.acquisition_review_files ?? 0)} files</Button>
          ) : null}
          <span className="flex-1" />
          <Button onClick={() => decide({ kind: "ignore", item })} disabled={busy}>
            Ignore <kbd>i</kbd>
          </Button>
          <Button variant="danger" onClick={() => decide({ kind: "reject", item })} disabled={busy}>
            Reject <kbd>x</kbd>
          </Button>
        </div>
      </Card>

      <details className="rounded-lg border border-line bg-surface">
        <summary className="px-4 py-2.5 text-sm font-medium">
          All evidence{ident.data ? <span className="ml-2 text-xs font-normal text-faint tnum">{ident.data.evidence.length} rows</span> : null}
        </summary>
        <div className="border-t border-line">
          {ident.isPending ? <Loading /> : ident.isError ? <ErrorState error={ident.error} retry={() => void ident.refetch()} /> : <EvidenceTable evidence={ident.data.evidence} />}
        </div>
      </details>
    </section>
  );
}

export function ReviewWorkspace({ reason, selectedId, onSelect, onReason, folder, onFolder }: ReviewWorkspaceProps) {
  const queue = useInfiniteQuery(reviewQueueQuery({ reason, release_folder: folder?.name, root_id: folder?.rootId }));
  const groups = useMemo(() => groupByFolder(queueItems(queue.data)), [queue.data]);
  const visible = useMemo(() => flatten(groups), [groups]);
  const current = visible.find((it) => it.id === selectedId) ?? visible[0];

  const [remember, setRemember] = useState(false);
  const [dialog, setDialog] = useState<"manual" | "bulk" | "assign" | "help" | null>(null);
  const [dialogItem, setDialogItem] = useState<IdentificationListItem | null>(null);
  const reopen = useReopen();
  const decision = useDecision(selectedId, visible, onSelect, (r) => reopen.mutate(r));
  const listRef = useRef<HTMLDivElement>(null);

  const decide = (d: Decision) => decision.mutate(d);

  function open(kind: "manual" | "bulk" | "assign") {
    if (!current) return;
    setDialogItem(current);
    setDialog(kind);
  }

  // One handler on the window. It reads the latest state through a ref so
  // that the listener is attached once.
  const live = useRef({ current, visible, remember, decide, onSelect, open });
  useEffect(() => {
    live.current = { current, visible, remember, decide, onSelect, open };
  });
  useEffect(() => {
    function onKeyDown(e: KeyboardEvent) {
      const action = keyAction(e);
      if (!action || keyIsTaken(e.target)) return;
      const s = live.current;
      if (action.type === "help") {
        e.preventDefault();
        setDialog("help");
        return;
      }
      const item = s.current;
      if (!item) return;
      e.preventDefault();
      switch (action.type) {
        case "next":
        case "previous": {
          const to = step(s.visible, item.id, action.type === "next" ? 1 : -1);
          if (to) s.onSelect(to.id);
          break;
        }
        case "confirm": {
          const c = item.candidates[action.index];
          if (c) {
            s.decide({
              kind: "confirm",
              item,
              body: { episodes: c.refs.map((r) => ({ aid: r.aid, kind: r.kind, number: r.number })), remember: s.remember && !!item.asset.release_folder },
              label: c.label,
            });
          }
          break;
        }
        case "reject":
          s.decide({ kind: "reject", item });
          break;
        case "ignore":
          s.decide({ kind: "ignore", item });
          break;
        case "manual":
          s.open("manual");
          break;
        case "bulk":
          if (item.asset.release_folder) s.open("bulk");
          break;
        case "remember":
          if (item.asset.release_folder) setRemember((v) => !v);
          break;
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  // Keep the selected row in view when j and k move through a long list.
  useEffect(() => {
    if (!current) return;
    const row = listRef.current?.querySelector<HTMLElement>(`[data-review-id="${current.id}"]`);
    if (row && typeof row.scrollIntoView === "function") row.scrollIntoView({ block: "nearest" });
  }, [current]);

  // The next page is read when the selection reaches the end of what is loaded.
  const { hasNextPage, isFetchingNextPage, fetchNextPage } = queue;
  const atEnd = current !== undefined && visible[visible.length - 1]?.id === current.id;
  useEffect(() => {
    if (atEnd && selectedId !== undefined && hasNextPage && !isFetchingNextPage) void fetchNextPage();
  }, [atEnd, selectedId, hasNextPage, isFetchingNextPage, fetchNextPage]);

  const first = queue.data?.pages[0];
  const reasons = first?.review_reasons ?? [];
  const totalAll = reasons.reduce((n, r) => n + r.count, 0);
  const total = first?.total ?? 0;

  return (
    <div data-testid="review-workspace">
      <header className="mb-4 flex flex-wrap items-end justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">
            Review queue{" "}
            {queue.data ? (
              <span className="ml-1 text-muted tnum" data-testid="review-total">
                {num(total)}
              </span>
            ) : null}
          </h1>
          <p className="mt-1 max-w-[70ch] text-sm text-muted">Files Kura would not decide by itself. Nothing here is published until a person decides.</p>
        </div>
        <Button variant="ghost" size="sm" icon={<IconHelp />} onClick={() => setDialog("help")}>
          Shortcuts <kbd>?</kbd>
        </Button>
      </header>

      <div className="mb-4 flex flex-wrap gap-1.5" role="group" aria-label="Filter by reason">
        <FilterChip pressed={reason === undefined} onClick={() => onReason(undefined)} label="All" count={reason === undefined ? total : totalAll} />
        {reasons.map((r) => (
          <FilterChip key={r.reason} pressed={reason === r.reason} onClick={() => onReason(r.reason)} label={reasonLabel(r.reason, "identification")} help={reasonText(r.reason, "identification")} count={r.count} />
        ))}
        {reason !== undefined && !reasons.some((r) => r.reason === reason) ? <FilterChip pressed onClick={() => onReason(undefined)} label={reasonLabel(reason, "identification")} help={reasonText(reason, "identification")} count={0} /> : null}
      </div>
      {folder ? (
        <p className="mb-4 flex flex-wrap items-center gap-2 rounded-md border border-accent/30 bg-accent-soft px-3 py-2 text-sm" data-testid="review-folder-filter">
          <IconFolder size={14} className="shrink-0" />
          <span className="min-w-0 flex-1 basis-60 wrap-anywhere">
            Only the release folder <span className="font-mono text-xs">{folder.name}</span>
          </span>
          <Button size="sm" icon={<IconX size={14} />} onClick={() => onFolder?.(undefined)}>
            Show every folder
          </Button>
        </p>
      ) : null}

      {queue.isPending ? (
        <div className="grid gap-4 lg:grid-cols-[22rem_minmax(0,1fr)]" aria-busy="true">
          <Skeleton className="h-96" />
          <Skeleton className="hidden h-96 lg:block" />
        </div>
      ) : queue.isError ? (
        <ErrorState error={queue.error} retry={() => void queue.refetch()} />
      ) : visible.length === 0 ? (
        <Card>
          <EmptyState title={folder ? "Nothing of this folder waits" : reason ? "Nothing waits for this reason" : "The queue is empty"}>
            {folder ? "Show every folder to see the rest of the queue." : reason ? "Choose another reason, or all." : "Every file is identified or decided. New files that need a person will appear here."}
          </EmptyState>
        </Card>
      ) : (
        <div className="grid items-start gap-4 lg:grid-cols-[22rem_minmax(0,1fr)]">
          <div
            ref={listRef}
            className={cx("lg:sticky lg:top-4 lg:max-h-[calc(100dvh-2rem)] lg:overflow-y-auto", selectedId !== undefined && "hidden lg:block")}
          >
            <nav aria-label="Review queue" className="flex flex-col gap-3" data-testid="review-list">
              {groups.map((g) => (
                <section key={`${g.rootId}:${g.folder}`} aria-label={g.folder || "No release folder"} className="overflow-hidden rounded-lg border border-line bg-surface">
                  <h2 className="flex items-start gap-2 border-b border-line bg-raised px-3 py-2 text-xs font-medium text-muted">
                    <IconFolder className="mt-px shrink-0" size={14} />
                    <span className="min-w-0 flex-1 wrap-anywhere">{g.folder || "No release folder"}</span>
                    <span className="tnum text-faint">{g.items.length}</span>
                    {g.folder && onFolder && !folder ? (
                      <button type="button" className="shrink-0 rounded-sm text-accent underline underline-offset-2 hover:text-accent-strong" onClick={() => onFolder({ name: g.folder, rootId: g.rootId })} aria-label={`Show only ${g.folder}`}>
                        only this
                      </button>
                    ) : null}
                  </h2>
                  <ul>
                    {g.items.map((it) => {
                      const active = current?.id === it.id;
                      return (
                        <li key={it.id} className="border-b border-line last:border-b-0">
                          <button
                            type="button"
                            data-review-id={it.id}
                            aria-current={active ? "true" : undefined}
                            onClick={() => onSelect(it.id)}
                            className={cx(
                              "flex w-full flex-col gap-1 border-l-2 px-3 py-2 text-left transition-colors",
                              active ? "border-accent bg-accent-soft" : "border-transparent hover:bg-hover",
                            )}
                          >
                            <span className="font-mono text-xs wrap-anywhere">{basename(it.asset.rel_path)}</span>
                            <span className="flex flex-wrap items-center gap-1.5 text-2xs text-faint">
                              <span data-code={it.reason}>{reasonLabel(it.reason, "identification")}</span>
                              <span aria-hidden="true">·</span>
                              <span className="tnum">
                                {it.candidates.length === 0 ? "no candidate" : `${it.candidates.length} candidate${it.candidates.length === 1 ? "" : "s"}`}
                              </span>
                            </span>
                          </button>
                        </li>
                      );
                    })}
                  </ul>
                </section>
              ))}
              {hasNextPage ? (
                <div className="flex flex-wrap items-center gap-3 px-1" data-testid="review-more">
                  <Button size="sm" busy={isFetchingNextPage} onClick={() => void fetchNextPage()}>
                    Load more
                  </Button>
                  <span className="text-xs text-faint tnum">
                    {num(visible.length)} of {num(total)} loaded
                  </span>
                </div>
              ) : null}
            </nav>
          </div>

          <div className={cx("min-w-0", selectedId === undefined && "hidden lg:block")}>
            {current ? (
              <Detail
                key={current.id}
                item={current}
                position={visible.indexOf(current) + 1}
                total={visible.length}
                remember={remember && !!current.asset.release_folder}
                setRemember={setRemember}
                busy={false}
                decide={decide}
                openManual={() => open("manual")}
                openBulk={() => open("bulk")}
                openAssign={() => open("assign")}
                onBack={() => onSelect(undefined)}
              />
            ) : null}
          </div>
        </div>
      )}

      {dialog === "help" ? <ShortcutsDialog onClose={() => setDialog(null)} /> : null}
      {dialog === "manual" && dialogItem ? (
        <ManualAssignDialog
          item={dialogItem}
          busy={decision.isPending}
          onClose={() => setDialog(null)}
          onConfirm={(body, label) => {
            decide({ kind: "confirm", item: dialogItem, body, label });
            setDialog(null);
          }}
        />
      ) : null}
      {dialog === "bulk" && dialogItem ? <BulkConfirmDialog item={dialogItem} onClose={() => setDialog(null)} /> : null}
      {dialog === "assign" && dialogItem?.asset.acquisition_id ? <AssignFilesDialog acquisitionId={dialogItem.asset.acquisition_id} onClose={() => setDialog(null)} /> : null}
    </div>
  );
}

function FilterChip({ pressed, onClick, label, count, help }: { pressed: boolean; onClick: () => void; label: string; count: number; help?: string }) {
  const chip = (
    <button
      type="button"
      aria-pressed={pressed}
      onClick={onClick}
      className={cx(
        "flex h-8 items-center gap-1.5 rounded-full border px-3 text-sm transition-colors",
        pressed ? "border-accent/50 bg-accent-soft text-accent" : "border-line bg-surface text-muted hover:border-line-strong hover:text-fg",
      )}
    >
      {label}
      <span className="text-xs tnum opacity-80">{num(count)}</span>
    </button>
  );
  return help ? <Tooltip text={help}>{chip}</Tooltip> : chip;
}
