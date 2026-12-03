import { useQuery } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { type KeyboardEvent, type Ref, useId, useState } from "react";
import { animeListQuery, catalogSearchQuery } from "../api/queries";
import { cx } from "../lib/format";
import { useDebounced } from "../lib/useDebounced";
import { Cover } from "../ui/Cover";
import { IconPlus, IconSearch } from "../ui/icons";

/** One choice of the result list. */
type Option =
  | { kind: "anime"; key: string; id: number; aid: number | null; title: string; poster: string | null; note: string }
  | { kind: "add"; key: string; aid: number; title: string; poster: string | null; note: string }
  | { kind: "library"; key: string; q: string }
  | { kind: "catalogue"; key: string; q: string };

const LIBRARY_MAX = 6;
const CATALOGUE_MAX = 4;

/**
 * Finds an anime from anywhere: the library first (Kura's own list, so a
 * provisional anime is found too), then the catalogue of every AniDB title
 * the datasets know, for anime the library does not hold. Nothing is asked
 * of AniList here; the Add page does that on request.
 *
 * The pattern is the ARIA combobox with a list box: arrows move, Enter
 * opens, Escape clears.
 */
export function GlobalSearch({ inputRef, onDone, autoFocus }: { inputRef?: Ref<HTMLInputElement>; onDone?: () => void; autoFocus?: boolean }) {
  const navigate = useNavigate();
  const id = useId();
  const [text, setText] = useState("");
  const [active, setActive] = useState(0);
  const [open, setOpen] = useState(false);
  const q = useDebounced(text.trim(), 200);
  const searching = q.length >= 2;
  const library = useQuery({ ...animeListQuery({ q, limit: LIBRARY_MAX, offset: 0 }), enabled: searching });
  const catalogue = useQuery(catalogSearchQuery(q, false));

  const options: Option[] = [];
  if (searching) {
    const inLibrary = new Set<number>();
    for (const a of library.data?.items ?? []) {
      inLibrary.add(a.id);
      options.push({ kind: "anime", key: `a${a.id}`, id: a.id, aid: a.aid, title: a.title, poster: a.poster_url ?? null, note: a.aid ? `In the library · AniDB ${a.aid}` : "In the library" });
    }
    let added = 0;
    for (const c of catalogue.data?.items ?? []) {
      if (added >= CATALOGUE_MAX) break;
      if (c.anime_id !== null) {
        if (inLibrary.has(c.anime_id) || options.length >= LIBRARY_MAX + CATALOGUE_MAX) continue;
        inLibrary.add(c.anime_id);
        options.push({ kind: "anime", key: `a${c.anime_id}`, id: c.anime_id, aid: c.aid, title: c.title, poster: c.poster_url ?? null, note: `In the library · AniDB ${c.aid}` });
        continue;
      }
      added++;
      options.push({ kind: "add", key: `c${c.aid}`, aid: c.aid, title: c.title, poster: c.poster_url ?? null, note: [c.type, c.year ? String(c.year) : "", "not in the library"].filter(Boolean).join(" · ") });
    }
    options.push({ kind: "library", key: "library", q }, { kind: "catalogue", key: "catalogue", q });
  }
  const shown = open && searching;
  const current = Math.min(active, Math.max(options.length - 1, 0));
  const loading = searching && (library.isFetching || catalogue.isFetching) && options.length <= 2;

  function choose(o: Option) {
    setOpen(false);
    setText("");
    onDone?.();
    if (o.kind === "anime") void navigate({ to: "/anime/$id", params: { id: String(o.id) } });
    else if (o.kind === "add") void navigate({ to: "/add", search: { q: o.title } });
    else if (o.kind === "library") void navigate({ to: "/library", search: { q: o.q } });
    else void navigate({ to: "/add", search: { q: o.q } });
  }

  function onKeyDown(e: KeyboardEvent<HTMLInputElement>) {
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      if (!searching) return;
      e.preventDefault();
      setOpen(true);
      const n = options.length;
      if (n > 0) setActive((current + (e.key === "ArrowDown" ? 1 : n - 1)) % n);
    } else if (e.key === "Enter") {
      const o = options[current];
      if (shown && o) {
        e.preventDefault();
        choose(o);
      }
    } else if (e.key === "Escape") {
      if (text !== "") {
        // The field is cleared first; a dialog around it closes on the next Escape.
        e.stopPropagation();
        setText("");
        setOpen(false);
      }
    }
  }

  const listId = `${id}-list`;
  const optionId = (i: number) => `${id}-opt-${i}`;
  return (
    <div className="relative" data-testid="global-search">
      <label htmlFor={`${id}-input`} className="sr-only">
        Search anime
      </label>
      <span aria-hidden="true" className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-faint">
        <IconSearch size={15} />
      </span>
      <input
        id={`${id}-input`}
        ref={inputRef}
        type="search"
        role="combobox"
        aria-expanded={shown}
        aria-controls={listId}
        aria-autocomplete="list"
        aria-activedescendant={shown && options.length > 0 ? optionId(current) : undefined}
        autoFocus={autoFocus}
        data-autofocus={autoFocus ? "" : undefined}
        placeholder="Search anime"
        autoComplete="off"
        spellCheck={false}
        value={text}
        onChange={(e) => {
          setText(e.target.value);
          setActive(0);
          setOpen(true);
        }}
        onFocus={() => setOpen(true)}
        onBlur={() => setOpen(false)}
        onKeyDown={onKeyDown}
        className="h-8.5 w-full rounded-md border border-line bg-raised pl-8 pr-8 text-sm text-fg placeholder:text-faint focus:border-accent focus:outline-none"
      />
      {/* The browser's own clear button takes this place once there is text. */}
      {text === "" ? (
        <kbd aria-hidden="true" className="pointer-events-none absolute right-2 top-1/2 -translate-y-1/2 rounded border border-line px-1 text-2xs text-faint">
          /
        </kbd>
      ) : null}
      <ul
        id={listId}
        role="listbox"
        aria-label="Search results"
        hidden={!shown}
        className="absolute inset-x-0 top-full z-40 mt-1 max-h-[70vh] overflow-y-auto rounded-md border border-line bg-surface py-1 shadow-pop"
      >
        {loading ? (
          <li role="presentation" className="px-3 py-2 text-xs text-muted">
            Searching…
          </li>
        ) : null}
        {options.map((o, i) => (
          // Options are chosen with the pointer here and with the keyboard on the field (aria-activedescendant).
          <li
            key={o.key}
            id={optionId(i)}
            role="option"
            aria-selected={i === current}
            // mousedown, not click: the field's blur would close the list first.
            onMouseDown={(e) => {
              e.preventDefault();
              choose(o);
            }}
            onMouseMove={() => setActive(i)}
            className={cx("flex cursor-pointer items-center gap-2.5 px-3 py-1.5 text-sm", i === current ? "bg-hover" : undefined, o.kind === "library" ? "mt-1 border-t border-line pt-2" : undefined)}
          >
            {o.kind === "anime" || o.kind === "add" ? (
              <>
                <span className="w-7 shrink-0">
                  <Cover aid={o.aid} id={o.kind === "anime" ? o.id : o.aid} title={o.title} src={o.poster} />
                </span>
                <span className="min-w-0 flex-1">
                  <span className="block truncate font-medium">{o.title}</span>
                  <span className="block truncate text-2xs text-muted">{o.note}</span>
                </span>
                {o.kind === "add" ? <IconPlus size={14} className="shrink-0 text-faint" /> : null}
              </>
            ) : o.kind === "library" ? (
              <span className="text-muted">
                All library results for “<span className="text-fg">{o.q}</span>”
              </span>
            ) : (
              <span className="text-muted">
                Add an anime: search every title for “<span className="text-fg">{o.q}</span>”
              </span>
            )}
          </li>
        ))}
      </ul>
    </div>
  );
}
