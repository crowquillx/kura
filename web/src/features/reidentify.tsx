import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api } from "../api/client";
import { assetQuery, qk } from "../api/queries";
import type { AssetDetail, ConfirmBody, Identification, IdentificationListItem } from "../api/types";
import { basename, epLabel } from "../lib/format";
import { Dialog } from "../ui/Dialog";
import { Button, DefList, ErrorState, Loading } from "../ui/primitives";
import { toast } from "../ui/Toast";
import { ManualAssignDialog } from "./review/dialogs";

/** The review dialog wants an identification list item; an asset's detail has all it reads. */
function asItem(a: AssetDetail, ident: Identification): IdentificationListItem {
  return {
    id: ident.id,
    asset_id: a.id,
    asset: { id: a.id, rel_path: a.rel_path, release_folder: a.release_folder, size: a.size, state: a.state, storage_root: a.storage_root, storage_root_id: a.storage_root_id },
    status: ident.status,
    tier: ident.tier,
    confidence: ident.confidence,
    manual: ident.manual,
    reason: ident.reason,
    summary: ident.summary,
    candidates: ident.candidates,
    created_at: ident.created_at,
    decided_at: ident.decided_at,
  };
}

function episodesText(body: ConfirmBody): string {
  return (body.episodes ?? [])
    .map((e) => `${epLabel(e.kind ?? "R", e.number)}${e.percent_start !== undefined ? ` (${e.percent_start}–${e.percent_end}%)` : ""}`)
    .join(", ");
}

/**
 * What will be recorded, before it is: the episodes, and the evidence a
 * person's decision writes (manual, by the user, confirmed, tier inferred).
 */
export function ConfirmReidentify({ asset, ident, body, label, busy, onBack, onConfirm }: { asset: AssetDetail; ident: Identification; body: ConfirmBody; label: string; busy: boolean; onBack: () => void; onConfirm: () => void }) {
  const now = ident.episodes.map((e) => `${e.title}, episode ${epLabel(e.kind, e.number)}`).join("; ");
  return (
    <Dialog
      open
      onClose={onBack}
      size="md"
      title="Record this identification?"
      description={<span className="font-mono text-xs wrap-anywhere">{basename(asset.rel_path)}</span>}
      footer={
        <>
          <Button variant="ghost" onClick={onBack}>
            Back
          </Button>
          <Button variant="primary" busy={busy} onClick={onConfirm} data-autofocus="">
            Record it
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4 text-sm">
        <DefList
          items={[
            ["Now", now || "no episode"],
            ["Becomes", label],
            ["Episode numbers", episodesText(body) || "–"],
          ]}
        />
        <section aria-label="Evidence to record" className="flex flex-col gap-1.5" data-testid="reidentify-evidence">
          <h3 className="font-semibold">Evidence that will be recorded</h3>
          <ul className="list-disc pl-5 text-muted">
            <li>A manual decision by you (evidence “manual”, provenance “user”), which supports exactly these episodes.</li>
            <li>Status confirmed, tier inferred, confidence 1. Kura checked no file content; it never does.</li>
            {body.note ? <li>Note: “{body.note}”.</li> : null}
            {body.remember ? <li>A rule for the release folder “{asset.release_folder}”: its other files are identified again at once.</li> : null}
            {body.provisional ? <li>A provisional anime “{body.provisional.title}”, not in the datasets.</li> : null}
          </ul>
          <p className="text-xs text-faint">Later scans never replace a decision by a person. Reopening it in Review undoes it. With automatic publishing on, the published link moves in the next publish.</p>
        </section>
      </div>
    </Dialog>
  );
}

/**
 * Re-identify a file: pick the anime and episodes as in Review, see what
 * will be recorded, then confirm through POST /identifications/{id}/confirm.
 */
export function ReidentifyDialog({ assetId, onClose }: { assetId: number; onClose: () => void }) {
  const client = useQueryClient();
  const q = useQuery(assetQuery(assetId));
  const [pending, setPending] = useState<{ body: ConfirmBody; label: string } | null>(null);
  const ident = q.data?.identification ?? null;
  const go = useMutation({
    mutationFn: (body: ConfirmBody) => api.post<Identification>("/identifications/{id}/confirm", { params: { id: ident?.id ?? 0 }, body }),
    onSuccess: () => {
      toast.ok("Identification recorded", pending?.label);
      for (const k of [qk.assets, qk.anime, qk.identifications, qk.dashboard, qk.calendar, qk.monitors]) void client.invalidateQueries({ queryKey: k });
      onClose();
    },
    onError: (e) => toast.error("The identification was not recorded", e),
  });
  if (q.isPending)
    return (
      <Dialog open onClose={onClose} size="sm" title="Re-identify">
        <Loading />
      </Dialog>
    );
  if (q.isError || !q.data || !ident)
    return (
      <Dialog open onClose={onClose} size="sm" title="Re-identify">
        {q.isError ? <ErrorState error={q.error} retry={() => void q.refetch()} /> : <p className="text-sm text-muted">This file has no identification to replace. It is identified by the next scan.</p>}
      </Dialog>
    );
  if (pending)
    return <ConfirmReidentify asset={q.data} ident={ident} body={pending.body} label={pending.label} busy={go.isPending} onBack={() => setPending(null)} onConfirm={() => go.mutate(pending.body)} />;
  return <ManualAssignDialog item={asItem(q.data, ident)} busy={false} onClose={onClose} onConfirm={(body, label) => setPending({ body, label })} />;
}
