import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { eventKindsQuery } from "../api/queries";
import type { EventRow } from "../api/types";
import { clock, humanize, num } from "../lib/format";
import { Button, Input, Select } from "../ui/primitives";

export function payloadText(p: EventRow["payload"]): string {
  if (!p) return "";
  return Object.entries(p)
    .slice(0, 4)
    .map(([k, v]) => `${k.replace(/_/g, " ")} ${typeof v === "object" && v !== null ? JSON.stringify(v) : String(v)}`)
    .join(" · ");
}

export function EventList({ events, label, compact = false }: { events: EventRow[]; label: string; compact?: boolean }) {
  return (
    <ol aria-label={label} className="divide-y divide-line text-sm" data-testid="event-list">
      {events.map((e) => compact ? (
        <li key={e.id} data-kind={e.kind} className="flex items-center gap-3 px-4 py-3">
          <span className="size-1.5 shrink-0 rounded-full bg-accent" aria-hidden="true" />
          <span className="min-w-0 flex-1 wrap-anywhere">{humanize(e.kind)}</span>
          <time dateTime={e.ts} className="text-xs text-faint tnum" title={e.ts}>{clock(e.ts)}</time>
        </li>
      ) : (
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

/**
 * The filter of the event log. The kinds come from `GET /events/kinds`: every
 * kind this server writes, with its sentence and the number of rows the log
 * holds, and any other kind the log holds (not known to this build). A kind
 * that is not listed can still be typed.
 */
export function EventKindFilter({ kind, onChoose }: { kind: string | undefined; onChoose: (kind: string) => void }) {
  const q = useQuery(eventKindsQuery);
  const [typed, setTyped] = useState("");
  const kinds = q.data?.items ?? [];
  const current = kinds.find((k) => k.kind === kind);
  return (
    <div className="flex min-w-0 flex-col gap-1" data-testid="event-kind-filter">
      <form
        className="flex flex-wrap items-center gap-2"
        role="search"
        aria-label="Filter events"
        onSubmit={(e) => {
          e.preventDefault();
          if (typed.trim() !== "") onChoose(typed);
        }}
      >
        <Select aria-label="Event kind" className="w-72 max-w-full font-mono" value={kind ?? ""} onChange={(e) => onChoose(e.target.value)}>
          <option value="">All kinds</option>
          {/* A kind from the address that the server does not list stays selectable. */}
          {kind && !current ? <option value={kind}>{kind}</option> : null}
          {kinds.map((k) => (
            <option key={k.kind} value={k.kind} title={k.known ? k.description : "Not a kind this build writes; the log holds rows of it."} data-known={k.known}>
              {k.kind} ({num(k.count)}){k.known ? "" : " · unknown kind"}
            </option>
          ))}
        </Select>
        <Input aria-label="Another kind" value={typed} placeholder="Another kind, then Enter" className="w-56 font-mono" autoComplete="off" spellCheck={false} onChange={(e) => setTyped(e.target.value)} />
        {kind ? (
          <Button size="sm" variant="ghost" onClick={() => onChoose("")}>
            Clear
          </Button>
        ) : null}
      </form>
      {q.isError ? <p className="text-xs text-faint">The list of kinds could not be loaded; a kind can still be typed.</p> : null}
      {kind ? (
        <p className="max-w-[80ch] text-xs text-muted" data-testid="event-kind-description">
          {current ? (current.known ? current.description : "This build does not write this kind; the rows come from another version.") : q.isSuccess ? "The server lists no such kind." : ""}
        </p>
      ) : null}
    </div>
  );
}
