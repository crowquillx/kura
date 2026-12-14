import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, ApiError } from "../../api/client";
import { decidedQuery, qk } from "../../api/queries";
import type { IdentificationListItem, ReopenResult } from "../../api/types";
import { basename, cx, dateTime, num, relative } from "../../lib/format";
import { IconHelp } from "../../ui/icons";
import { Pagination } from "../../ui/Pagination";
import { Badge, Button, Card, EmptyState, ErrorState, Loading, PageHeader, Select, StateBadge } from "../../ui/primitives";
import { toast } from "../../ui/Toast";
import { WhyDrawer } from "../why";

export interface Reopen {
  /** The identification a person decided: the current one of its asset. */
  id: number;
  file: string;
}

/** Where the file is after an undo, in a sentence. */
export function reopenedText(r: Pick<ReopenResult, "status" | "manual" | "reason">): string {
  if (r.status !== "review") return `It is ${r.status} again by the names alone.`;
  return r.reason === "reopened" ? "Back in the review queue, held for a person." : "Back in the review queue.";
}

/**
 * Undo of a person's decision (POST /identifications/{id}/reopen): the
 * asset's episode links are removed and the decision stays in the history.
 * A match rule the same confirm remembered is not removed by it.
 */
export function useReopen() {
  const client = useQueryClient();
  return useMutation<ReopenResult, unknown, Reopen>({
    mutationFn: (r) => api.post<ReopenResult>("/identifications/{id}/reopen", { params: { id: r.id }, body: {} }),
    onSuccess: (res, r) => toast.ok("Decision undone", `${r.file} · ${reopenedText(res)}`),
    onError: (e, r) =>
      toast.error(
        e instanceof ApiError && e.code === "not_a_decision" ? `Nothing to undo for ${r.file}: it is not a decision by a person any more` : `The decision on ${r.file} was not undone`,
        e instanceof ApiError && e.code === "not_a_decision" ? undefined : e,
      ),
    onSettled: () => {
      for (const key of [qk.identifications, qk.dashboard, qk.anime, qk.assets, qk.findings, qk.jobs]) void client.invalidateQueries({ queryKey: key });
    },
  });
}

const PAGE = 50;
const STATUSES = ["confirmed", "rejected", "ignored"] as const;
type Decided = (typeof STATUSES)[number];

/** Review → Decided: what a person confirmed, rejected or ignored, each with an undo. */
export function DecidedPanel() {
  const [status, setStatus] = useState<Decided>("confirmed");
  const [offset, setOffset] = useState(0);
  const [why, setWhy] = useState<number | null>(null);
  const q = useQuery(decidedQuery(status, PAGE, offset));
  const reopen = useReopen();
  return (
    <div data-testid="decided-panel">
      <PageHeader
        title={
          <>
            Decided {q.data ? <span className="ml-1 text-muted tnum">{num(q.data.total)}</span> : null}
          </>
        }
        description="Files a person decided. Undo takes the decision back: the file's episode links are removed and it is identified from its names again. The decision stays in the history, and a rule it remembered stays under Rules until deleted there."
        actions={
          <Select
            aria-label="Show decisions"
            className="w-auto"
            value={status}
            onChange={(e) => {
              setOffset(0);
              setStatus(STATUSES.find((s) => s === e.target.value) ?? "confirmed");
            }}
          >
            <option value="confirmed">Confirmed</option>
            <option value="rejected">Rejected</option>
            <option value="ignored">Ignored</option>
          </Select>
        }
      />
      {q.isPending ? (
        <Loading />
      ) : q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      ) : q.data.items.length === 0 ? (
        <Card>
          <EmptyState title={`Nothing is ${status}`}>A decision made in the queue appears here and can be undone.</EmptyState>
        </Card>
      ) : (
        <Card className={cx(q.isPlaceholderData && "opacity-60")}>
          <table className="rtable" data-testid="decided-table">
            <thead>
              <tr>
                <th>File</th>
                <th>Decision</th>
                <th>Decided</th>
                <th>
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {q.data.items.map((it: IdentificationListItem) => {
                const file = basename(it.asset.rel_path);
                return (
                  <tr key={it.id} data-testid="decided-row" data-id={it.id}>
                    <td data-label="File">
                      <div className="min-w-0">
                        <span className="font-mono text-xs wrap-anywhere">{file}</span>
                        {it.asset.release_folder ? <span className="mt-0.5 block text-xs text-faint wrap-anywhere">{it.asset.release_folder}</span> : null}
                      </div>
                    </td>
                    <td data-label="Decision">
                      <div className="min-w-0">
                        <span className="flex flex-wrap items-center gap-1.5">
                          <StateBadge value={it.status} />
                          {it.manual ? <Badge tone="accent">by a person</Badge> : <Badge help="Applied by a remembered rule or a bulk confirm, not decided one by one. Only a decision by a person can be undone here.">not by a person</Badge>}
                        </span>
                        <span className="mt-1 block text-xs text-muted wrap-anywhere">{it.summary}</span>
                      </div>
                    </td>
                    <td data-label="Decided" title={dateTime(it.decided_at ?? it.created_at)} className="whitespace-nowrap">
                      {relative(it.decided_at ?? it.created_at)}
                    </td>
                    <td data-label="">
                      <div className="flex flex-wrap justify-end gap-1.5">
                        <Button size="sm" variant="ghost" icon={<IconHelp size={14} />} onClick={() => setWhy(it.asset_id)} aria-label={`Why: ${file}`}>
                          Why
                        </Button>
                        {it.manual ? (
                          <Button size="sm" busy={reopen.isPending && reopen.variables?.id === it.id} onClick={() => reopen.mutate({ id: it.id, file })} aria-label={`Undo the decision on ${file}`}>
                            Undo
                          </Button>
                        ) : (
                          <span className="self-center text-xs text-faint">no undo</span>
                        )}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </Card>
      )}
      {q.data ? <Pagination total={q.data.total} limit={PAGE} offset={offset} onChange={setOffset} label="Decision pages" /> : null}
      <WhyDrawer assetId={why} onClose={() => setWhy(null)} />
    </div>
  );
}
