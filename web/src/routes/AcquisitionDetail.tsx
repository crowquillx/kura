import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { useState } from "react";
import { api, ApiError } from "../api/client";
import { acquisitionQuery, backendsQuery, profilesQuery, qk } from "../api/queries";
import type { AcquisitionDetail, AcquisitionRemoved } from "../api/types";
import { AcquisitionStateBadge, CandidatesTried, LastResortBadge, LastResortNote, NZBFileList, NZBSummary, STATE_HELP, Timeline } from "../features/acquisitions";
import { AssignFilesDialog } from "../features/assignfiles";
import { useAnimeByAid } from "../features/library";
import { WhyDrawer } from "../features/why";
import { basename, bytes, dateTime, episodeText, humanize, num, relative } from "../lib/format";
import { Dialog } from "../ui/Dialog";
import { IconChevronLeft, IconHelp } from "../ui/icons";
import { Badge, Button, Card, CardHeader, Checkbox, DefList, ErrorState, Field, Input, Loading, StateBadge } from "../ui/primitives";
import { Term } from "../ui/Term";
import { toast } from "../ui/Toast";

const route = getRouteApi("/app/acquisitions/$id");

type Action = "cancel" | "retry" | "blocklist" | "remove";

const ACTION: Record<Action, { done: string; failed: string }> = {
  cancel: { done: "Acquisition cancelled", failed: "The acquisition was not cancelled" },
  retry: { done: "Acquisition queued again: Kura tries its releases again", failed: "The acquisition was not retried" },
  blocklist: { done: "Release blocklisted", failed: "The release was not blocklisted" },
  remove: { done: "Acquisition removed", failed: "The acquisition was not removed" },
};

const ASK: Record<Exclude<Action, "retry">, { title: string; description: string; confirm: string }> = {
  cancel: {
    title: "Cancel this acquisition?",
    description: "Kura asks the backend to drop the job. The call is written to the backend audit log. Nothing is removed from a mount.",
    confirm: "Cancel acquisition",
  },
  blocklist: {
    title: "Blocklist this release?",
    description: "The current release is never taken again, for any anime, until it is removed from the blocklist. An acquisition under way moves to its next candidate.",
    confirm: "Blocklist release",
  },
  remove: {
    title: "Remove this acquisition?",
    description:
      "It ends for good. Its files leave the library and their links go away or move to another file of the same episode. An unfinished job is cancelled. The backend is asked, through its API, to delete content that nothing else uses; Kura removes nothing from a mount itself. The episodes are searched for again.",
    confirm: "Remove acquisition",
  },
};

function Actions({ a }: { a: AcquisitionDetail }) {
  const client = useQueryClient();
  const [asking, setAsking] = useState<Exclude<Action, "retry"> | null>(null);
  const [reason, setReason] = useState("");
  const [block, setBlock] = useState(true);
  const canBlock = a.candidates.length > 0;
  const act = useMutation({
    mutationFn: async (what: Action) => {
      if (what === "remove") {
        const body = { blocklist: block && canBlock, ...(reason.trim() !== "" ? { reason: reason.trim() } : {}) };
        return (await api.post<AcquisitionRemoved>("/acquisitions/{id}/remove", { params: { id: a.id }, body })).acquisition;
      }
      const opts = { params: { id: a.id }, ...(what !== "retry" && reason.trim() !== "" ? { body: { reason: reason.trim() } } : {}) };
      return api.post<AcquisitionDetail>(what === "cancel" ? "/acquisitions/{id}/cancel" : what === "retry" ? "/acquisitions/{id}/retry" : "/acquisitions/{id}/blocklist", opts);
    },
    onSuccess: (next, what) => {
      toast.ok(ACTION[what].done, next.title);
      client.setQueryData(acquisitionQuery(a.id).queryKey, next);
      void client.invalidateQueries({ queryKey: qk.acquisitions });
      void client.invalidateQueries({ queryKey: qk.blocklist });
      setAsking(null);
      setReason("");
    },
    onError: (e, what) => {
      setAsking(null);
      toast.error(e instanceof ApiError && e.code === "state_conflict" ? `${ACTION[what].failed}: its state does not allow it` : ACTION[what].failed, e);
    },
  });
  return (
    <>
      {a.in_flight ? (
        <Button variant="danger" onClick={() => setAsking("cancel")}>
          Cancel
        </Button>
      ) : null}
      {a.state === "failed" ? (
        <Button variant="primary" busy={act.isPending && act.variables === "retry"} onClick={() => act.mutate("retry")}>
          Retry
        </Button>
      ) : null}
      {a.candidates.length > 0 ? <Button onClick={() => setAsking("blocklist")}>Blocklist release</Button> : null}
      {a.state !== "retired" ? (
        <Button variant="danger" onClick={() => setAsking("remove")}>
          Remove
        </Button>
      ) : null}
      <Dialog
        open={asking !== null}
        onClose={() => setAsking(null)}
        size="sm"
        title={asking ? ASK[asking].title : ""}
        description={asking ? ASK[asking].description : ""}
        footer={
          <>
            <Button variant="ghost" onClick={() => setAsking(null)}>
              Keep it
            </Button>
            <Button variant="danger" busy={act.isPending} onClick={() => asking && act.mutate(asking)}>
              {asking ? ASK[asking].confirm : ""}
            </Button>
          </>
        }
      >
        <div className="flex flex-col gap-3">
          <p className="font-mono text-xs wrap-anywhere">{a.title}</p>
          <Field label="Reason" hint="Optional. Kept with the history.">
            {(f) => <Input {...f} value={reason} onChange={(e) => setReason(e.target.value)} maxLength={500} data-autofocus="" />}
          </Field>
          {asking === "remove" && canBlock ? (
            <Checkbox
              label="Blocklist this release"
              hint="Without it the next search may take the same release again."
              checked={block}
              onChange={(e) => setBlock(e.target.checked)}
            />
          ) : null}
        </div>
      </Dialog>
    </>
  );
}

export function AcquisitionDetailPage() {
  const { id: raw } = route.useParams();
  const id = Number(raw);
  const valid = Number.isInteger(id) && id > 0;
  const q = useQuery({ ...acquisitionQuery(id), enabled: valid });
  const backends = useQuery(backendsQuery);
  const profiles = useQuery(profilesQuery);
  const anime = useAnimeByAid(q.data?.aid);
  const [why, setWhy] = useState<number | null>(null);
  const [assigning, setAssigning] = useState(false);

  const back = (
    <Link to="/activity" search={{}} className="mb-4 inline-flex items-center gap-1 rounded-sm text-sm text-muted hover:text-fg">
      <IconChevronLeft /> Acquisitions
    </Link>
  );
  if (!valid) return <ErrorState error={new Error("This is not an acquisition ID.")} />;
  if (q.isPending)
    return (
      <>
        {back}
        <Loading />
      </>
    );
  if (q.isError)
    return (
      <>
        {back}
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      </>
    );

  const a = q.data;
  const backend = a.backend_id === null ? null : backends.data?.items.find((b) => b.id === a.backend_id);
  const profile = a.profile_id === null ? null : profiles.data?.items.find((p) => p.id === a.profile_id);
  return (
    <div data-testid="acquisition-detail">
      {back}
      <header className="mb-5 flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0 flex-1 basis-80">
          <p className="mb-1 flex flex-wrap items-center gap-2 text-sm">
            <span className="text-faint tnum">Acquisition {a.id}</span>
            <AcquisitionStateBadge state={a.state} />
            {a.in_flight ? <Badge tone="accent">in flight</Badge> : null}
            <Badge help={a.ownership === "managed" ? "Kura submitted it, and may remove it at the backend when nothing uses it any more." : "Kura found it and only reads it; it never removes it."}>{a.ownership}</Badge>
            <LastResortBadge acquisition={a} />
          </p>
          <h1 className="font-mono text-base font-semibold wrap-anywhere">{a.title || `Acquisition ${a.id}`}</h1>
          <p className="mt-1 text-sm text-muted">{STATE_HELP[a.state] ?? ""}</p>
          <LastResortNote acquisition={a} />
          {a.last_error ? (
            <p role="alert" className="mt-2 text-sm text-danger wrap-anywhere">
              {a.last_error}
            </p>
          ) : null}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Actions a={a} />
        </div>
      </header>

      <div className="grid items-start gap-4 xl:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]">
        <div className="flex min-w-0 flex-col gap-4">
          <Card>
            <CardHeader title="Facts" />
            <div className="p-4">
              <DefList
                items={[
                  [
                    "Anime",
                    anime ? (
                      <Link key="a" to="/anime/$id" params={{ id: String(anime.id) }} className="text-accent underline underline-offset-2">
                        {a.anime_title || anime.title}
                      </Link>
                    ) : (
                      <span key="a">
                        {a.anime_title || "unknown title"} <span className="text-faint">· AniDB {a.aid}, not in the library</span>
                      </span>
                    ),
                  ],
                  ["Episodes", a.episodes.length > 0 ? <span key="e" className="tnum">{episodeText(a.episodes)} <span className="text-faint">in <Term term="anidb_numbering" /></span></span> : <span key="e" className="text-faint">none claimed</span>],
                  ["Wanted as", a.action ? humanize(a.action) : "–"],
                  ["Backend", backend ? backend.name : a.backend_id === null ? <span key="b" className="text-faint">none yet</span> : `backend ${a.backend_id}`],
                  ["Profile", profile ? profile.name : a.profile_id === null ? "–" : `profile ${a.profile_id}`],
                  ["Protocol", a.protocol || "–"],
                  ...((a.nzb_files ?? []).length > 0 ? ([["NZB", <NZBSummary key="n" acquisition={a} />]] as [string, React.ReactNode][]) : []),
                  ["Score", <span key="s" className="tnum">{num(a.score)}</span>],
                  ["Import", a.import_step ? humanize(a.import_step) : <span key="i" className="text-faint">not imported</span>],
                  ...(a.resume_state ? ([["Resumes as", <StateBadge key="r" value={a.resume_state} />]] as [string, React.ReactNode][]) : []),
                  ...(a.info_hash ? ([["Info hash", <code key="h" className="text-xs">{a.info_hash}</code>]] as [string, React.ReactNode][]) : []),
                  ...(a.content_path ? ([["Content", <code key="c" className="text-xs">{a.content_path}</code>]] as [string, React.ReactNode][]) : []),
                  ["Created", `${dateTime(a.created_at)} · ${relative(a.created_at)}`],
                  ["Changed", relative(a.updated_at)],
                ]}
              />
            </div>
          </Card>
          <Card>
            <CardHeader
              title="Files"
              description="What the acquisition brought into the library. Each file is identified like any other."
              actions={
                a.assets.filter((f) => f.state !== "retired").length >= 2 ? (
                  <Button size="sm" onClick={() => setAssigning(true)}>
                    Assign files
                  </Button>
                ) : null
              }
            />
            {a.assets.length === 0 ? (
              <p className="p-4 text-sm text-muted">{a.state === "available" ? "No file was imported." : "Nothing is imported yet."}</p>
            ) : (
              <ul className="divide-y divide-line" data-testid="acquisition-assets">
                {a.assets.map((f) => (
                  <li key={f.asset_id} className="flex flex-wrap items-center gap-x-2 gap-y-1 px-4 py-2.5">
                    <span className="min-w-0 flex-1 basis-56 font-mono text-xs wrap-anywhere" title={f.rel_path}>
                      {basename(f.rel_path)}
                    </span>
                    <span className="text-xs text-muted tnum">{bytes(f.size)}</span>
                    {f.quality_score !== null ? <span className="text-xs text-faint tnum">score {num(f.quality_score)}</span> : null}
                    <StateBadge value={f.state} />
                    <Button size="sm" variant="ghost" icon={<IconHelp size={14} />} onClick={() => setWhy(f.asset_id)} aria-label={`Identification of ${basename(f.rel_path)}`}>
                      Identification
                    </Button>
                  </li>
                ))}
              </ul>
            )}
          </Card>
          {(a.nzb_files ?? []).length > 0 ? (
            <Card>
              <CardHeader
                title="NZB files"
                description="The files the NZB names, in the NZB's order: usually the order they were posted in. Assign files suggests episodes in this order."
              />
              <NZBFileList files={a.nzb_files ?? []} />
            </Card>
          ) : null}
        </div>
        <div className="flex min-w-0 flex-col gap-4">
          <Card>
            <CardHeader title="History" description="Every state change, in order. The history is append-only: nothing in it is ever edited or removed." />
            <Timeline history={a.history} />
          </Card>
          <Card>
            <CardHeader
              title="Candidates"
              description={a.candidates.length > 1 ? "The releases that cover these episodes, best first. When one cannot be had, the next is tried." : "The release this acquisition is for."}
            />
            <CandidatesTried acquisition={a} />
          </Card>
        </div>
      </div>
      <WhyDrawer assetId={why} onClose={() => setWhy(null)} />
      {assigning ? <AssignFilesDialog acquisitionId={a.id} onClose={() => setAssigning(false)} /> : null}
    </div>
  );
}
