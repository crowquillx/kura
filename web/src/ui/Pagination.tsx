import { useEffect } from "react";
import { num } from "../lib/format";
import { IconChevronLeft, IconChevronRight } from "./icons";
import { Button } from "./primitives";

export interface PaginationProps {
  total: number;
  limit: number;
  offset: number;
  /** `replace` is set when an offset past the end is pulled back, which is no step of the user's. */
  onChange: (offset: number, replace?: boolean) => void;
  /** The total is still that of the query before. */
  stale?: boolean;
  label?: string;
}

export function Pagination({ total, limit, offset, onChange, stale = false, label = "Pages" }: PaginationProps) {
  const pastEnd = !stale && offset > 0 && offset >= total;
  useEffect(() => {
    if (pastEnd) onChange(Math.max(0, Math.ceil(total / limit) - 1) * limit, true);
  }, [pastEnd, total, limit, onChange]);
  if (total <= limit && offset === 0) return null;
  const first = total === 0 ? 0 : offset + 1;
  const last = Math.min(total, offset + limit);
  return (
    <nav aria-label={label} className="flex flex-wrap items-center justify-between gap-2 px-1 py-3 text-sm text-muted">
      <p className="tnum" aria-live="polite">
        {num(first)}–{num(last)} of {num(total)}
      </p>
      <div className="flex gap-2">
        <Button size="sm" icon={<IconChevronLeft />} disabled={offset <= 0} onClick={() => onChange(Math.max(0, offset - limit))}>
          Previous
        </Button>
        <Button size="sm" disabled={offset + limit >= total} onClick={() => onChange(offset + limit)}>
          Next <IconChevronRight />
        </Button>
      </div>
    </nav>
  );
}
