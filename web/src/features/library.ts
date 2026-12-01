import { useQueries, useQuery } from "@tanstack/react-query";
import { animeByAidQuery } from "../api/queries";

export interface LibraryAnime {
  id: number;
  title: string;
}

/**
 * The library anime with an AniDB ID. Monitors, searches and acquisitions
 * name an anime by its AniDB ID, the library pages by Kura's own ID;
 * `GET /anime/by-aid/{aid}` is the lookup from one to the other. Undefined
 * while it is being read and when the library does not hold the anime (the
 * server answers 404, which is not retried).
 */
export function useAnimeByAid(aid: number | null | undefined): LibraryAnime | undefined {
  const q = useQuery(animeByAidQuery(aid ?? 0));
  return q.data ? { id: q.data.id, title: q.data.title } : undefined;
}

/** The same lookup for a list of AniDB IDs: one cached request per ID, and only the IDs given. */
export function useAnimeByAids(aids: readonly number[]): Map<number, LibraryAnime> {
  const unique = [...new Set(aids)];
  const results = useQueries({ queries: unique.map((aid) => animeByAidQuery(aid)) });
  const map = new Map<number, LibraryAnime>();
  unique.forEach((aid, i) => {
    const d = results[i]?.data;
    if (d) map.set(aid, { id: d.id, title: d.title });
  });
  return map;
}
