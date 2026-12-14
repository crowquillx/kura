import { num } from "../lib/format";
import { IconChevronLeft, IconChevronRight } from "./icons";
import { Button } from "./primitives";

export interface PaginationProps {
  total: number;
  limit: number;
  offset: number;
  onChange: (offset: number) => void;
  label?: string;
}

export function Pagination({ total, limit, offset, onChange, label = "Pages" }: PaginationProps) {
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
