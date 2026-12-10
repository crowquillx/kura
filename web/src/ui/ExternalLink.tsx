import type { ReactNode } from "react";
import { cx } from "../lib/format";
import { IconExternal } from "./icons";

export function ExternalLink({ href, children, className }: { href: string; children: ReactNode; className?: string }) {
  return (
    <a href={href} target="_blank" rel="noreferrer noopener" className={cx("inline-flex items-center gap-1 text-accent underline decoration-accent/40 underline-offset-2 hover:decoration-accent", className)}>
      {children}
      <IconExternal size={12} />
      <span className="sr-only">(opens in a new tab)</span>
    </a>
  );
}
