import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../api/client";
import { datasetsQuery, qk } from "../api/queries";
import type { Enqueued } from "../api/types";
import { bytes, dateTime, num, relative } from "../lib/format";
import { IconRefresh } from "../ui/icons";
import { Badge, Button, DefList, ErrorState, Loading, StateBadge } from "../ui/primitives";
import { toast } from "../ui/Toast";

export function useDatasetsUpdate() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => api.post<Enqueued>("/datasets/update", { body: {} }),
    onSuccess: (r) => {
      toast.ok(r.created ? "Dataset update queued" : "A dataset update is already queued", `Job ${r.job_id}`);
      void client.invalidateQueries({ queryKey: qk.jobs });
    },
    onError: (e) => toast.error("The update could not be queued", e),
  });
}

/** Load state of the mapping datasets, with "update now". */
export function DatasetStatus() {
  const q = useQuery(datasetsQuery);
  const update = useDatasetsUpdate();
  if (q.isPending) return <Loading label="Reading dataset state" />;
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  const { state, stats, known_sources } = q.data;
  const active = new Set(state.sources ?? []);
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-2">
        {state.loaded ? <Badge tone="ok">loaded</Badge> : <Badge tone="warn">not loaded</Badge>}
        {known_sources.map((s) => (
          <Badge key={s} tone={active.has(s) ? "info" : "neutral"}>
            {s}
            {active.has(s) ? "" : " · absent"}
          </Badge>
        ))}
        <Button size="sm" className="ml-auto" icon={<IconRefresh />} busy={update.isPending} onClick={() => update.mutate()}>
          Update now
        </Button>
      </div>
      {state.loaded ? (
        <DefList
          items={[
            ["Index version", <code key="v">{state.version ?? "–"}</code>],
            ["Loaded", relative(state.loaded_at)],
            ["Anime", <span key="a" className="tnum">{num(stats?.anime)}</span>],
            ["Segments", <span key="s" className="tnum">{num(stats?.segments)}</span>],
            ["Conflicts", <span key="c" className="tnum">{num(stats?.conflicts)}</span>],
          ]}
        />
      ) : (
        <p className="text-sm text-muted">
          Kura identifies files against the Animap and Anime-Lists mapping datasets, Animap first. Nothing can be
          identified until they are downloaded. The download needs outbound network access from the server.
        </p>
      )}
    </div>
  );
}

export function DatasetImports() {
  const q = useQuery(datasetsQuery);
  if (q.isPending) return <Loading />;
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  if (q.data.imports.length === 0) return <p className="p-4 text-sm text-muted">No dataset has been imported.</p>;
  return (
    <table className="rtable">
      <thead>
        <tr>
          <th>Source</th>
          <th>Status</th>
          <th>Fetched</th>
          <th className="num">Size</th>
          <th>Rows</th>
          <th>SHA-256</th>
        </tr>
      </thead>
      <tbody>
        {q.data.imports.map((i) => (
          <tr key={i.id}>
            <td data-label="Source" className="font-medium">
              {i.source}
            </td>
            <td data-label="Status">
              <StateBadge value={i.status} />
              {i.reject_reason ? <p className="mt-1 text-xs text-danger">{i.reject_reason}</p> : null}
            </td>
            <td data-label="Fetched">{dateTime(i.fetched_at)}</td>
            <td data-label="Size" className="num">
              {bytes(i.size)}
            </td>
            <td data-label="Rows" className="text-xs text-muted tnum">
              {Object.entries(i.row_counts ?? {})
                .map(([k, v]) => `${k} ${num(v)}`)
                .join(" · ") || "–"}
            </td>
            <td data-label="SHA-256">
              <code title={i.sha256}>{i.sha256.slice(0, 12)}</code>
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
