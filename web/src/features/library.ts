import { useQuery } from "@tanstack/react-query";
import { animeListQuery } from "../api/queries";

/**
 * Library anime by AniDB ID. Monitors, searches and acquisitions name an
 * anime by its AniDB ID, the library pages by Kura's own ID, and the API has
 * no lookup from one to the other: this reads the first 500 anime (the most
 * a page holds) and builds the map. An anime that is not in the library has
 * no page and is absent.
 */
export function useLibraryByAid(): Map<number, { id: number; title: string }> {
  const q = useQuery({ ...animeListQuery({ limit: 500, offset: 0 }), staleTime: 60_000 });
  const map = new Map<number, { id: number; title: string }>();
  for (const a of q.data?.items ?? []) if (a.aid !== null) map.set(a.aid, { id: a.id, title: a.title });
  return map;
}
