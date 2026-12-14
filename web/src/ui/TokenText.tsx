import type { ParserToken } from "../api/types";
import { cx } from "../lib/format";
import { tokenFamily, tokenSpans } from "../lib/tokens";

export interface TokenTextProps {
  raw: string;
  tokens: readonly ParserToken[] | null | undefined;
  className?: string;
}

/** A release or link name with the parser's tokens highlighted by class. */
export function TokenText({ raw, tokens, className }: TokenTextProps) {
  const spans = tokenSpans(raw, tokens);
  return (
    <p className={cx("font-mono text-sm leading-7 wrap-anywhere", className)} data-testid="token-text">
      {spans.map((s, i) =>
        s.token ? (
          <span
            key={i}
            className="tok"
            data-class={s.token.class}
            data-family={tokenFamily(s.token.class)}
            title={`${s.token.class.replace(/_/g, " ")} (rule: ${s.token.rule})`}
          >
            {s.text}
          </span>
        ) : (
          <span key={i} className="text-faint">
            {s.text}
          </span>
        ),
      )}
    </p>
  );
}

const LEGEND: [family: string, label: string][] = [
  ["title", "title"],
  ["episode", "episode"],
  ["season", "season / part"],
  ["group", "group"],
  ["video", "video"],
  ["audio", "audio / language"],
  ["version", "version / checksum / id"],
  ["year", "year"],
  ["unknown", "unknown"],
];

export function TokenLegend() {
  return (
    <ul className="flex flex-wrap gap-x-2 gap-y-1 text-2xs" aria-label="Token colours">
      {LEGEND.map(([family, label]) => (
        <li key={family}>
          <span className="tok" data-family={family}>
            {label}
          </span>
        </li>
      ))}
    </ul>
  );
}
