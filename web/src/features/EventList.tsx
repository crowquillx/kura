import type { EventRow } from "../api/types";
import { clock, humanize } from "../lib/format";

function payloadText(p: EventRow["payload"]): string {
  if (!p) return "";
  return Object.entries(p)
    .slice(0, 4)
    .map(([k, v]) => `${k.replace(/_/g, " ")} ${typeof v === "object" && v !== null ? JSON.stringify(v) : String(v)}`)
    .join(" · ");
}

export function EventList({ events, label }: { events: EventRow[]; label: string }) {
  return (
    <ol aria-label={label} className="divide-y divide-line text-sm" data-testid="event-list">
      {events.map((e) => (
        <li key={e.id} className="grid grid-cols-[4.75rem_minmax(0,1fr)] gap-x-3 px-4 py-2" data-kind={e.kind}>
          <time dateTime={e.ts} className="text-xs leading-5 text-faint tnum" title={e.ts}>
            {clock(e.ts)}
          </time>
          <div className="min-w-0">
            <p className="font-medium">{humanize(e.kind)}</p>
            <p className="truncate text-xs text-muted" title={payloadText(e.payload)}>
              {payloadText(e.payload)}
            </p>
          </div>
        </li>
      ))}
    </ol>
  );
}

/** Live events on top of a fetched page, newest first, without duplicates. */
export function mergeEvents(live: EventRow[], fetched: EventRow[], limit: number, kind?: string): EventRow[] {
  const seen = new Set<number>();
  const out: EventRow[] = [];
  for (const e of [...live, ...fetched]) {
    if (seen.has(e.id) || (kind && e.kind !== kind)) continue;
    seen.add(e.id);
    out.push(e);
  }
  return out.sort((a, b) => b.id - a.id).slice(0, limit);
}
