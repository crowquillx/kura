import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { type ReactNode, useState } from "react";
import { api } from "../api/client";
import { acquisitionsQuery, backendsQuery, qk } from "../api/queries";
import type { Acquisition, AcquisitionState, BulkAcquisitionAction, BulkAcquisitionResult, StuckReason } from "../api/types";
import { ACQUISITION_STATES } from "../api/types";
import { bytes, cx, dateTime, episodeText, humanize, num, percent, relative } from "../lib/format";
import { Dialog } from "../ui/Dialog";
import { IconPlus } from "../ui/icons";
import { Pagination } from "../ui/Pagination";
import { Button, buttonClass, Card, Checkbox, EmptyState, ErrorState, Field, Input, Loading, Progress, Select } from "../ui/primitives";
import { toast } from "../ui/Toast";
import { AcquisitionStateBadge, ManualAcquisitionDialog } from "./acquisitions";

/** Why an acquisition is not moving, as a sentence for a person. */
export const STUCK_TEXT: Record<string, string> = {
  not_cached: "The debrid service does not have this release ready. Kura tries the next release it found.",
  backend_auth: "The download client refused Kura's credentials. Check the backend's settings; Kura carries on when it answers again.",
  mount_unavailable: "The storage this file lives on is not reachable right now. This says nothing about the file itself.",
  file_missing: "A file was missing once on reachable storage. Kura checks again before it gives up on it.",
  failed: "Kura gave up on this one. Retry tries the releases again; Remove takes it out of the library.",
  slow_search: "Kura has been looking for a release to use for over an hour.",
  no_progress: "The download client has shown no progress for over an hour. It may have no source for this release.",
  waiting_for_files: "The download client says it is done, but the files have not appeared on the storage yet.",
};

export function stuckText(s: StuckReason): string {
  return STUCK_TEXT[s.code] ?? humanize(s.code);
}

/** "1h 5m", "40s". */
export function etaText(seconds: number): string {
  if (seconds < 60) return `${Math.max(1, Math.round(seconds))}s`;
  const m = Math.round(seconds / 60);
  if (m < 60) return `${m}m`;
  const h = Math.floor(m / 60);
  if (h < 48) return `${h}h ${m % 60}m`;
  return `${Math.round(h / 24)}d`;
}

/** The progress cell: a bar with the share, how much of how much, and the time left when the rate is known. */
export function QueueProgress({ a }: { a: Acquisition }) {
  const p = a.progress;
  if (!p) {
    return <span className="text-xs text-faint">{a.in_flight ? "not polled yet" : "–"}</span>;
  }
  const done = p.backend_state === "complete";
  return (
    <div className="flex min-w-32 flex-col gap-1" data-testid="queue-progress">
      <Progress value={Math.round(p.fraction * 1000)} max={1000} label={`${a.candidate_title || a.title}: downloaded`} tone={done ? "ok" : "accent"} />
      <p className="flex flex-wrap justify-between gap-x-2 text-xs text-muted tnum">
        <span>
          {percent(p.fraction)}
          {p.size > 0 ? ` · ${bytes(p.downloaded)} of ${bytes(p.size)}` : ""}
        </span>
        <span className="text-faint">{done ? "done at the backend" : p.eta_seconds !== null ? `${etaText(p.eta_seconds)} left` : humanize(p.backend_state)}</span>
      </p>
    </div>
  );
}

const ACTION_TEXT: Record<BulkAcquisitionAction, { verb: string; done: string }> = {
  retry: { verb: "Retry", done: "queued again" },
  cancel: { verb: "Cancel", done: "cancelled" },
  blocklist: { verb: "Blocklist", done: "blocklisted" },
  remove: { verb: "Remove", done: "removed" },
};

/** The confirmation of a destructive bulk action: what it does, an optional reason, and for remove whether to block the releases too. */
function ConfirmBulk({ action, count, busy, onCancel, onConfirm }: { action: "remove" | "blocklist"; count: number; busy: boolean; onCancel: () => void; onConfirm: (reason: string, block: boolean) => void }) {
  const [reason, setReason] = useState("");
  const [block, setBlock] = useState(false);
  const what = `${num(count)} acquisition${count === 1 ? "" : "s"}`;
  return (
    <Dialog
      open
      onClose={onCancel}
      size="sm"
      title={action === "remove" ? `Remove ${what}?` : `Blocklist ${what}?`}
      description={
        action === "remove"
          ? "Their files leave the library and the published links to them go. Kura asks the download client to delete only what nothing else uses, and only when removal at the backend is switched on. The episodes become wanted again."
          : "Each release is put on the blocklist for good, so no search takes it again, and the acquisition gives it up."
      }
      footer={
        <>
          <Button variant="ghost" onClick={onCancel}>
            Keep them
          </Button>
          <Button variant="danger" busy={busy} onClick={() => onConfirm(reason.trim(), block)} data-autofocus="">
            {action === "remove" ? "Remove" : "Blocklist"} {what}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3">
        <Field label="Reason (optional)" hint="Kept in each acquisition's history.">
          {(a) => <Input {...a} value={reason} onChange={(e) => setReason(e.target.value)} maxLength={500} />}
        </Field>
        {action === "remove" ? <Checkbox label="Also put each release on the blocklist" checked={block} onChange={(e) => setBlock(e.target.checked)} /> : null}
      </div>
    </Dialog>
  );
}

export type QueueFilter = "queue" | "all" | AcquisitionState;

const PAGE = 50;

/**
 * Activity → Queue: what Kura is getting, with the progress its own polls
 * saw, why something is stuck, and actions on many at once. Kept current by
 * the event stream; while a download is shown the list is also read again
 * every 15 seconds, because progress is not an event.
 */
export function Queue({ filter, onFilter, status }: { filter: QueueFilter; onFilter: (f: QueueFilter) => void; status?: ReactNode }) {
  const client = useQueryClient();
  const navigate = useNavigate();
  const [offset, setOffset] = useState(0);
  const [adding, setAdding] = useState(false);
  const [selected, setSelected] = useState<Set<number>>(new Set());
  const [confirming, setConfirming] = useState<"remove" | "blocklist" | null>(null);
  const state = filter === "queue" || filter === "all" ? undefined : filter;
  const q = useQuery(acquisitionsQuery({ state, queue: filter === "queue" ? true : undefined, limit: PAGE, offset }));
  const backends = useQuery(backendsQuery);
  const backendName = (id: number | null) => (id === null ? "–" : (backends.data?.items.find((b) => b.id === id)?.name ?? `backend ${id}`));
  const by = q.data?.by_state ?? {};
  const shown = q.data?.items ?? [];
  const chosen = shown.filter((a) => selected.has(a.id));
  const allOn = shown.length > 0 && chosen.length === shown.length;

  const bulk = useMutation({
    mutationFn: (v: { action: BulkAcquisitionAction; reason?: string; blocklist?: boolean }) =>
      api.post<BulkAcquisitionResult>("/acquisitions/bulk", { body: { ids: chosen.map((a) => a.id), action: v.action, ...(v.reason ? { reason: v.reason } : {}), ...(v.blocklist ? { blocklist: true } : {}) } }),
    onSuccess: (r) => {
      const t = ACTION_TEXT[r.action];
      const refused = r.results.filter((x) => !x.ok);
      const detail = refused.length > 0 ? refused.map((x) => `${x.id}: ${x.message ?? x.code ?? "refused"}`).join("; ") : undefined;
      if (r.succeeded > 0) toast.ok(`${num(r.succeeded)} ${t.done}`, refused.length > 0 ? `${num(refused.length)} refused. ${detail}` : undefined);
      else toast.error(`None ${t.done}`, detail);
      // What was refused stays selected, so it can be looked at.
      setSelected(new Set(refused.map((x) => x.id)));
      setConfirming(null);
      void client.invalidateQueries({ queryKey: qk.acquisitions });
      void client.invalidateQueries({ queryKey: qk.blocklist });
      void client.invalidateQueries({ queryKey: qk.dashboard });
    },
    onError: (e) => toast.error("The action did not reach the server", e),
  });

  function toggle(id: number, on: boolean) {
    setSelected((s) => {
      const next = new Set(s);
      if (on) next.add(id);
      else next.delete(id);
      return next;
    });
  }

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-3">
        <Select
          aria-label="Show"
          className="w-auto"
          value={filter}
          onChange={(e) => {
            setOffset(0);
            setSelected(new Set());
            onFilter(e.target.value as QueueFilter);
          }}
        >
          <option value="queue">On its way or needs attention</option>
          <option value="all">Every acquisition</option>
          {ACQUISITION_STATES.map((s) => (
            <option key={s} value={s}>
              {humanize(s)}
              {by[s] ? ` (${by[s]})` : ""}
            </option>
          ))}
        </Select>
        {status}
        {q.data ? <span className="text-sm text-muted tnum">{num(q.data.total)} shown</span> : null}
        <div className="ml-auto flex flex-wrap gap-2">
          <Link to="/import" className={buttonClass()}>
            Import a folder
          </Link>
          <Button icon={<IconPlus />} onClick={() => setAdding(true)}>
            Add from a manual directory
          </Button>
        </div>
      </div>
      {chosen.length > 0 ? (
        <div role="toolbar" aria-label="Selected acquisitions" className="sticky top-12 z-10 flex flex-wrap items-center gap-2 rounded-md border border-accent/40 bg-accent-soft px-3 py-2 text-sm lg:top-0" data-testid="queue-toolbar">
          <span className="font-medium tnum">{num(chosen.length)} selected</span>
          <Button size="sm" busy={bulk.isPending && bulk.variables?.action === "retry"} onClick={() => bulk.mutate({ action: "retry" })}>
            Retry
          </Button>
          <Button size="sm" busy={bulk.isPending && bulk.variables?.action === "cancel"} onClick={() => bulk.mutate({ action: "cancel" })}>
            Cancel
          </Button>
          <Button size="sm" variant="danger" onClick={() => setConfirming("blocklist")}>
            Blocklist…
          </Button>
          <Button size="sm" variant="danger" onClick={() => setConfirming("remove")}>
            Remove…
          </Button>
          <Button size="sm" variant="ghost" className="ml-auto" onClick={() => setSelected(new Set())}>
            Clear selection
          </Button>
        </div>
      ) : null}
      {confirming ? (
        <ConfirmBulk
          action={confirming}
          count={chosen.length}
          busy={bulk.isPending}
          onCancel={() => setConfirming(null)}
          onConfirm={(reason, block) => bulk.mutate({ action: confirming, reason, blocklist: confirming === "remove" && block })}
        />
      ) : null}
      {adding ? (
        <ManualAcquisitionDialog
          onClose={() => setAdding(false)}
          onCreated={(id) => {
            setAdding(false);
            void navigate({ to: "/acquisitions/$id", params: { id: String(id) } });
          }}
        />
      ) : null}
      {q.isPending ? (
        <Loading />
      ) : q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      ) : shown.length === 0 ? (
        <Card>
          <EmptyState title={filter === "queue" ? "The queue is empty" : "No acquisitions"}>
            {filter === "queue"
              ? "Nothing is downloading and nothing waits for you. A release Kura grabs, from a monitor, from RSS or from an interactive search, appears here until it is in the library."
              : state
                ? "No acquisition is in this state."
                : "A release Kura grabs appears here with its whole history."}
          </EmptyState>
        </Card>
      ) : (
        <Card className={cx(q.isPlaceholderData && "opacity-60")}>
          <table className="rtable" data-testid="queue-table">
            <thead>
              <tr>
                <th className="w-8">
                  <input
                    type="checkbox"
                    className="size-4 accent-accent"
                    aria-label="Select every acquisition on this page"
                    checked={allOn}
                    onChange={(e) => setSelected(e.target.checked ? new Set(shown.map((a) => a.id)) : new Set())}
                  />
                </th>
                <th>Release</th>
                <th>Anime · episodes</th>
                <th>State</th>
                <th>Progress</th>
                <th>Backend</th>
                <th>Age</th>
              </tr>
            </thead>
            <tbody>
              {shown.map((a) => {
                const title = a.candidate_title || a.title || `acquisition ${a.id}`;
                return (
                  <tr key={a.id} data-testid="queue-row" data-state={a.state} aria-selected={selected.has(a.id)}>
                    <td data-label="">
                      <input type="checkbox" className="size-4 accent-accent" aria-label={`Select ${title}`} checked={selected.has(a.id)} onChange={(e) => toggle(a.id, e.target.checked)} />
                    </td>
                    <td data-label="Release">
                      <div className="min-w-0">
                        <Link to="/acquisitions/$id" params={{ id: String(a.id) }} className="font-mono text-xs text-accent underline decoration-accent/40 underline-offset-2 wrap-anywhere hover:decoration-accent">
                          {title}
                        </Link>
                        {a.size ? <span className="ml-2 text-xs text-faint tnum">{bytes(a.size)}</span> : null}
                        {a.stuck ? (
                          <p className="mt-1 text-xs text-warn wrap-anywhere" data-testid="queue-stuck" data-code={a.stuck.code}>
                            {stuckText(a.stuck)}
                            {a.stuck.detail ? <span className="block text-faint">{a.stuck.detail}</span> : null}
                          </p>
                        ) : null}
                      </div>
                    </td>
                    <td data-label="Anime">
                      <div className="min-w-0">
                        {a.anime_title || `AniDB ${a.aid}`}
                        <span className="block text-xs text-muted tnum">{a.episodes.length > 0 ? `ep ${episodeText(a.episodes)}` : "no episode claimed"}</span>
                      </div>
                    </td>
                    <td data-label="State">
                      <div className="min-w-0">
                        <AcquisitionStateBadge state={a.state} />
                        {a.state_since ? (
                          <span className="mt-0.5 block text-xs text-faint" title={dateTime(a.state_since)}>
                            for {relative(a.state_since).replace(" ago", "")}
                          </span>
                        ) : null}
                        {a.candidates_total > 1 ? (
                          <span className="block text-xs text-faint tnum">
                            release {Math.min(a.candidate_index + 1, a.candidates_total)} of {a.candidates_total}
                          </span>
                        ) : null}
                      </div>
                    </td>
                    <td data-label="Progress">
                      <QueueProgress a={a} />
                    </td>
                    <td data-label="Backend">{backendName(a.backend_id)}</td>
                    <td data-label="Age" title={dateTime(a.created_at)} className="whitespace-nowrap">
                      {relative(a.created_at).replace(" ago", "")}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </Card>
      )}
      {q.data ? (
        <Pagination
          total={q.data.total}
          limit={PAGE}
          offset={offset}
          onChange={(o) => {
            setOffset(o);
            setSelected(new Set());
          }}
          label="Queue pages"
        />
      ) : null}
    </div>
  );
}
