import { useEffect, useRef, useState } from "react";

/**
 * The text of a search box whose query lives in the URL. Typing calls `write`
 * after a pause, so it does not fill the history; a query that changes from
 * elsewhere (a link, the global search, Back) replaces the text.
 */
export function useSearchText(query: string | undefined, write: (query: string | undefined) => void) {
  const writeRef = useRef(write);
  useEffect(() => {
    writeRef.current = write;
  });
  const [text, setText] = useState(query ?? "");
  const [seen, setSeen] = useState(query);
  const [written, setWritten] = useState(query);
  const next = text.trim() || undefined;
  if (query !== seen) {
    setSeen(query);
    setWritten(query);
    // The answer to our own write must not undo what was typed since.
    if (query !== written && query !== next) setText(query ?? "");
  }
  useEffect(() => {
    if (next === query) return;
    const t = setTimeout(() => {
      setWritten(next);
      writeRef.current(next);
    }, 250);
    return () => clearTimeout(t);
  }, [next, query]);
  return [text, setText] as const;
}
