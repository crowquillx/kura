import type { ReactNode } from "react";
import { GLOSSARY, GLOSSARY_TITLES, type GlossaryTerm } from "../lib/glossary";
import { Tooltip } from "./Tooltip";

/** Names that keep their capitals in running text. */
const PROPER: Partial<Record<GlossaryTerm, string>> = { anidb_numbering: "AniDB numbering", seadex: "SeaDex" };

function inlineWords(term: GlossaryTerm): string {
  return PROPER[term] ?? GLOSSARY_TITLES[term].toLowerCase();
}

/**
 * A term with its definition from the glossary: dotted underline, and the
 * definition on hover, keyboard focus or a tap. The words shown default to
 * the term's own name in lower case.
 */
export function Term({ term, children }: { term: GlossaryTerm; children?: ReactNode }) {
  return (
    <Tooltip
      toggle
      text={
        <>
          <strong className="font-semibold">{GLOSSARY_TITLES[term]}.</strong> {GLOSSARY[term]}
        </>
      }
    >
      <button
        type="button"
        data-term={term}
        className="cursor-help rounded-sm text-left underline decoration-current/40 decoration-dotted underline-offset-[3px] hover:decoration-current"
      >
        {children ?? inlineWords(term)}
      </button>
    </Tooltip>
  );
}
