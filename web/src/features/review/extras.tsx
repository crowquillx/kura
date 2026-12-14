import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api } from "../../api/client";
import { matchRulesQuery, qk, sourceFindingsQuery } from "../../api/queries";
import type { MatchRule } from "../../api/types";
import { basename, dateTime, humanize, num, relative } from "../../lib/format";
import { Dialog } from "../../ui/Dialog";
import { IconRefresh } from "../../ui/icons";
import { Pagination } from "../../ui/Pagination";
import { Badge, Button, Card, EmptyState, ErrorState, Loading, PageHeader, Select } from "../../ui/primitives";
import { Term } from "../../ui/Term";
import { toast } from "../../ui/Toast";
import { WhyDrawer } from "../why";

const FINDINGS_PAGE = 50;

/**
 * Library links that point at a file under the wrong episode. The file is
 * identified; the link is what is wrong, and only the library's owner can
 * fix it, so this list has no action beyond explaining each case.
 */
export function FindingsPanel() {
  const [filter, setFilter] = useState<"open" | "resolved" | "all">("open");
  const [offset, setOffset] = useState(0);
  const [why, setWhy] = useState<number | null>(null);
  const q = useQuery(sourceFindingsQuery(filter === "all" ? undefined : filter === "resolved", FINDINGS_PAGE, offset));
  return (
    <div data-testid="findings-panel">
      <PageHeader
        title={
          <>
            <Term term="link_findings">Link findings</Term> {q.data ? <span className="ml-1 text-muted tnum">{num(q.data.open)}</span> : null}
          </>
        }
        description="A library link that claims one episode while the release name and another link agree the file is a different one. Kura identifies the file and lists the dissenting link here. Fix or remove the link in your library; the finding resolves at the next scan."
        actions={
          <Select
            aria-label="Show findings"
            className="w-auto"
            value={filter}
            onChange={(e) => {
              setOffset(0);
              setFilter(e.target.value as typeof filter);
            }}
          >
            <option value="open">Open</option>
            <option value="resolved">Resolved</option>
            <option value="all">All</option>
          </Select>
        }
      />
      {q.isPending ? (
        <Loading />
      ) : q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      ) : q.data.items.length === 0 ? (
        <Card>
          <EmptyState title={filter === "open" ? "No open findings" : "No findings"}>Every library link agrees with what its file is.</EmptyState>
        </Card>
      ) : (
        <Card>
          <table className="rtable" data-testid="findings-table">
            <thead>
              <tr>
                <th>Library link</th>
                <th>The link says</th>
                <th>The file is</th>
                <th>Detected</th>
                <th>
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {q.data.items.map((f) => (
                <tr key={f.id}>
                  <td data-label="Library link" className="max-w-[34rem]">
                    <span className="font-mono text-xs wrap-anywhere">{f.link_path}</span>
                    <span className="mt-1 flex flex-wrap items-center gap-1.5 text-xs text-faint">
                      {f.storage_root}
                      {!f.link_present ? <Badge help="The link is no longer in the library. The finding resolves at the next scan.">link gone</Badge> : null}
                      {f.resolved ? <Badge tone="ok">resolved {relative(f.resolved_at)}</Badge> : null}
                    </span>
                  </td>
                  <td data-label="The link says" className="tnum text-warn">
                    {f.claims_label || "nothing readable"}
                  </td>
                  <td data-label="The file is" className="tnum">
                    {f.is_label}
                    <span className="block font-mono text-2xs text-faint wrap-anywhere">{basename(f.asset?.rel_path ?? f.link_target ?? "")}</span>
                  </td>
                  <td data-label="Detected" title={dateTime(f.detected_at)}>
                    {relative(f.detected_at)}
                  </td>
                  <td data-label="">
                    <div className="flex justify-end">
                      <Button size="sm" variant="ghost" onClick={() => setWhy(f.asset_id)}>
                        Why
                      </Button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </Card>
      )}
      {q.data ? <Pagination total={q.data.total} limit={FINDINGS_PAGE} offset={offset} onChange={setOffset} label="Finding pages" /> : null}
      <WhyDrawer assetId={why} onClose={() => setWhy(null)} />
    </div>
  );
}

function ruleText(r: MatchRule): string {
  if (r.action === "assign_anime") return `belongs to AniDB ${r.aid ?? "?"}`;
  if (r.action === "offset") return `episode numbers ${r.episode_offset >= 0 ? "+" : "−"}${Math.abs(r.episode_offset)}`;
  return humanize(r.action);
}

/** Remembered corrections, with delete, and "identify everything again". */
export function RulesPanel() {
  const client = useQueryClient();
  const q = useQuery(matchRulesQuery);
  const [removing, setRemoving] = useState<MatchRule | null>(null);
  const [confirmAll, setConfirmAll] = useState(false);
  const remove = useMutation({
    mutationFn: (id: number) => api.delete("/match-rules/{id}", { params: { id } }),
    onSuccess: () => {
      toast.ok("Rule deleted", "The files it applied to are being identified again.");
      setRemoving(null);
      for (const key of [qk.rules, qk.jobs]) void client.invalidateQueries({ queryKey: key });
    },
    onError: (e) => toast.error("The rule was not deleted", e),
  });
  const rerun = useMutation({
    mutationFn: () => api.post<{ job_id: number; created: boolean }>("/identifications/rerun", { body: { all: true } }),
    onSuccess: (r) => {
      toast.ok(r.created ? "Re-identification queued" : "A re-identification is already queued", `Job ${r.job_id}`);
      setConfirmAll(false);
      void client.invalidateQueries({ queryKey: qk.jobs });
    },
    onError: (e) => toast.error("The re-identification was not queued", e),
  });
  return (
    <div data-testid="rules-panel">
      <PageHeader
        title="Match rules"
        description="Corrections remembered from the review queue. The identifier applies them before its own judgement. Decisions made by a person are never replaced."
        actions={
          <Button icon={<IconRefresh />} onClick={() => setConfirmAll(true)}>
            Identify everything again
          </Button>
        }
      />
      {q.isPending ? (
        <Loading />
      ) : q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      ) : q.data.items.length === 0 ? (
        <Card>
          <EmptyState title="No rules">Tick “Remember for this release folder” when confirming a file to store one.</EmptyState>
        </Card>
      ) : (
        <Card>
          <table className="rtable" data-testid="rules-table">
            <thead>
              <tr>
                <th>Applies to</th>
                <th>Rule</th>
                <th>Note</th>
                <th>Created</th>
                <th>
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {q.data.items.map((r) => (
                <tr key={r.id}>
                  <td data-label="Applies to">
                    <Badge className="mr-1.5">{r.scope_kind.replace(/_/g, " ")}</Badge>
                    <span className="font-mono text-xs wrap-anywhere">{r.scope_value}</span>
                    {r.season != null ? <Badge className="ml-1.5">season {r.season} only</Badge> : null}
                  </td>
                  <td data-label="Rule" className="tnum">
                    {ruleText(r)}
                    {!r.enabled ? <Badge className="ml-1.5">disabled</Badge> : null}
                  </td>
                  <td data-label="Note" className="max-w-xs text-muted wrap-anywhere">
                    {r.note || "–"}
                  </td>
                  <td data-label="Created">{dateTime(r.created_at)}</td>
                  <td data-label="">
                    <div className="flex justify-end">
                      <Button size="sm" variant="danger" onClick={() => setRemoving(r)}>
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
      <Dialog
        open={removing !== null}
        onClose={() => setRemoving(null)}
        size="sm"
        title="Delete this rule?"
        description="Automatic identifications made through the rule are computed again. Manual decisions stay."
        footer={
          <>
            <Button variant="ghost" onClick={() => setRemoving(null)}>
              Cancel
            </Button>
            <Button variant="danger" busy={remove.isPending} onClick={() => removing && remove.mutate(removing.id)}>
              Delete rule
            </Button>
          </>
        }
      >
        <p className="font-mono text-xs wrap-anywhere">{removing?.scope_value}</p>
        <p className="mt-1 text-sm">{removing ? ruleText(removing) : null}</p>
      </Dialog>
      <Dialog
        open={confirmAll}
        onClose={() => setConfirmAll(false)}
        size="sm"
        title="Identify everything again?"
        description="Every file is recomputed from names and datasets. Only results that differ are written, and decisions made by a person are kept."
        footer={
          <>
            <Button variant="ghost" onClick={() => setConfirmAll(false)}>
              Cancel
            </Button>
            <Button variant="primary" busy={rerun.isPending} onClick={() => rerun.mutate()}>
              Queue the job
            </Button>
          </>
        }
      >
        <p className="text-sm text-muted">Follow the job under Activity.</p>
      </Dialog>
    </div>
  );
}
