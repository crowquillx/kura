import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { animeHistoryQuery } from "../api/queries";
import type { AnimeHistoryEntry } from "../api/types";
import { dateTime, humanize, relative } from "../lib/format";
import { Pagination } from "../ui/Pagination";
import { Card, EmptyState, ErrorState, Loading, StateBadge } from "../ui/primitives";
import { payloadText } from "./EventList";

const PAGE = 50;

function Entry({ e }: { e: AnimeHistoryEntry }) {
  return (
    <li className="grid grid-cols-[6.5rem_minmax(0,1fr)] gap-x-3 px-4 py-2.5" data-testid="history-entry" data-source={e.source} data-kind={e.kind}>
      <time dateTime={e.ts} title={dateTime(e.ts)} className="text-xs leading-5 text-faint">
        {relative(e.ts)}
      </time>
      {e.source === "acquisition" ? (
        <div className="min-w-0">
          <p className="flex flex-wrap items-center gap-1.5 text-sm">
            {e.from ? <StateBadge value={e.from} /> : <span className="text-muted">Created</span>}
            <span aria-hidden="true" className="text-faint">
              →
            </span>
            <span className="sr-only">to</span>
            {e.to ? <StateBadge value={e.to} /> : null}
            {e.cause ? <span className="text-xs text-muted">{humanize(e.cause)}</span> : null}
          </p>
          {e.acquisition_id !== null ? (
            <Link to="/acquisitions/$id" params={{ id: String(e.acquisition_id) }} className="block truncate text-xs text-muted underline decoration-line-strong underline-offset-2 hover:text-fg" title={e.acquisition_title ?? undefined}>
              {e.acquisition_title || `Acquisition ${e.acquisition_id}`}
            </Link>
          ) : null}
        </div>
      ) : (
        <div className="min-w-0">
          <p className="text-sm font-medium">{humanize(e.kind)}</p>
          <p className="truncate text-xs text-muted" title={payloadText(e.payload)}>
            {payloadText(e.payload)}
          </p>
        </div>
      )}
    </li>
  );
}

/**
 * An anime's history, newest first: its acquisitions' state changes and
 * the events that name it. Kept current by the event stream.
 */
export function AnimeHistory({ animeId }: { animeId: number }) {
  const [offset, setOffset] = useState(0);
  const q = useQuery(animeHistoryQuery(animeId, PAGE, offset));
  if (q.isPending) return <Loading label="Reading the history" />;
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  if (q.data.total === 0)
    return (
      <Card>
        <EmptyState title="Nothing has happened yet">Downloads, imports, monitor changes and metadata updates of this anime appear here.</EmptyState>
      </Card>
    );
  return (
    <>
      <Card>
        <ol className="divide-y divide-line" aria-label="History, newest first">
          {q.data.items.map((e) => (
            <Entry key={`${e.source}:${e.id}`} e={e} />
          ))}
        </ol>
      </Card>
      <Pagination total={q.data.total} limit={PAGE} offset={offset} onChange={setOffset} label="History pages" />
      <p className="mt-2 text-xs text-faint">Acquisition changes are kept as long as the acquisition; other events as long as the event log keeps them.</p>
    </>
  );
}
