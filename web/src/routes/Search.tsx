import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { useState } from "react";
import { api, ApiError } from "../api/client";
import { monitorsQuery, profilesQuery, qk } from "../api/queries";
import type { EpisodeRef, SearchCandidate, SearchResult } from "../api/types";
import { useAnimeByAid } from "../features/library";
import { OwnedNote } from "../features/ownership";
import { type GrabOptions, SearchTable } from "../features/search/SearchTable";
import { epLabel, episodeText, num } from "../lib/format";
import { IconChevronLeft, IconRefresh } from "../ui/icons";
import { Badge, Button, Card, CardHeader, EmptyState, ErrorState, Loading, PageHeader, Select } from "../ui/primitives";
import { HandoffButton } from "../features/handoff";
import { toast } from "../ui/Toast";

const route = getRouteApi("/app/search/$aid");

/** What was asked of the indexers, why, and which of them failed. */
export function SearchReport({ result }: { result: SearchResult }) {
  const queries = result.queries ?? [];
  const failures = result.failures ?? [];
  const explanation = result.plan.explanation ?? [];
  const uncovered = result.plan.uncovered ?? [];
  return (
    <div className="flex flex-col gap-3" data-testid="search-report">
      {failures.length > 0 ? (
        <div role="alert" className="rounded-lg border border-warn/40 bg-warn-soft p-3 text-sm" data-testid="indexer-failures">
          <p className="font-medium text-warn">
            {failures.length} indexer {failures.length === 1 ? "request" : "requests"} failed. The results below are what the others answered.
          </p>
          <ul className="mt-2 flex flex-col gap-1">
            {failures.map((f, i) => (
              <li key={i} className="flex flex-wrap items-center gap-x-2 gap-y-1">
                <span className="font-medium">{f.indexer}</span>
                <Badge tone="warn">
                  <code>{f.code}</code>
                </Badge>
                <span className="min-w-0 text-muted wrap-anywhere">
                  {f.detail}
                  {f.query ? <> · query “{f.query}”</> : null}
                </span>
              </li>
            ))}
          </ul>
        </div>
      ) : null}
      <details className="rounded-lg border border-line bg-surface" data-testid="query-plan">
        <summary className="px-4 py-2.5 text-sm font-medium">
          Query plan <span className="font-normal text-muted">· {num(queries.length)} {queries.length === 1 ? "query" : "queries"} to every enabled indexer</span>
        </summary>
        {queries.length === 0 ? (
          <p className="border-t border-line px-4 py-3 text-sm text-muted">No query was built: nothing is wanted for this anime.</p>
        ) : (
          <div className="border-t border-line">
            <table className="rtable">
              <thead>
                <tr>
                  <th>Query</th>
                  <th>Type</th>
                  <th>Why</th>
                </tr>
              </thead>
              <tbody>
                {queries.map((q, i) => (
                  <tr key={i}>
                    <td data-label="Query" className="font-mono text-xs wrap-anywhere">
                      {q.text}
                      {q.season ? ` S${q.season}` : ""}
                      {q.episode ? ` E${q.episode}` : ""}
                    </td>
                    <td data-label="Type">{q.type}</td>
                    <td data-label="Why" className="text-muted">
                      {q.why}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </details>
      {explanation.length > 0 || uncovered.length > 0 ? (
        <details className="rounded-lg border border-line bg-surface" data-testid="plan-explanation">
          <summary className="px-4 py-2.5 text-sm font-medium">
            What an automatic search would take <span className="font-normal text-muted">· {num((result.plan.chosen ?? []).length)} chosen{uncovered.length > 0 ? `, ${episodeText(uncovered)} not covered` : ""}</span>
          </summary>
          <ul className="flex list-disc flex-col gap-1 border-t border-line py-3 pl-8 pr-4 text-sm text-muted">
            {explanation.map((line, i) => (
              <li key={i} className="wrap-anywhere">
                {line}
              </li>
            ))}
            {uncovered.length > 0 ? <li>No accepted release covers {episodeText(uncovered)}.</li> : null}
          </ul>
        </details>
      ) : null}
    </div>
  );
}

export function SearchPage() {
  const { aid: raw } = route.useParams();
  const search = route.useSearch();
  const navigate = route.useNavigate();
  const client = useQueryClient();
  const aid = Number(raw);
  const valid = Number.isInteger(aid) && aid > 0;
  const inLibrary = useAnimeByAid(valid ? aid : null);
  const monitors = useQuery(monitorsQuery);
  const profiles = useQuery(profilesQuery);
  const [grabbed, setGrabbed] = useState<Record<string, number>>({});

  const episode: EpisodeRef | undefined = search.kind && search.number ? { aid, kind: search.kind, number: search.number } : undefined;
  const q = useQuery({
    queryKey: ["interactive-search", aid, search.kind ?? null, search.number ?? null, search.profile ?? null] as const,
    queryFn: ({ signal }) =>
      api.post<SearchResult>("/search", { body: { aid, ...(episode ? { episodes: [episode] } : {}), ...(search.profile ? { profile_id: search.profile } : {}) }, signal }),
    enabled: valid,
    // A search asks every indexer: it runs when asked for, never behind the person's back.
    staleTime: Infinity,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });

  const grab = useMutation({
    mutationFn: ({ c, options }: { c: SearchCandidate; options: GrabOptions }) =>
      api.post<{ acquisition_id: number }>("/search/grab", { body: { search_id: q.data?.search_id ?? "", key: c.key, ...(options.overrideOwnedElsewhere ? { override_owned_elsewhere: true } : {}) } }),
    onSuccess: (r, { c }) => {
      setGrabbed((g) => ({ ...g, [c.key]: r.acquisition_id }));
      toast.ok("Grabbed", `Acquisition ${r.acquisition_id} · ${c.title}`);
      void client.invalidateQueries({ queryKey: qk.acquisitions });
      void client.invalidateQueries({ queryKey: qk.monitors });
    },
    onError: (e) => {
      if (e instanceof ApiError && e.code === "owned_elsewhere") {
        // The policy became `refuse` after this search was made: search again to be asked for the override.
        toast.error("A reference library already holds this anime", new Error("The ownership policy refuses the grab without an explicit override. Search again, then confirm the override in the grab dialog."));
        return;
      }
      toast.error(e instanceof ApiError && e.code === "search_expired" ? "This search has expired. Search again, then grab." : "The release was not grabbed", e);
    },
  });

  const title = inLibrary?.title ?? monitors.data?.items.find((m) => m.aid === aid)?.title ?? `AniDB ${aid}`;
  const monitor = monitors.data?.items.find((m) => m.aid === aid);
  const back = inLibrary ? (
    <Link to="/anime/$id" params={{ id: String(inLibrary.id) }} className="mb-4 inline-flex items-center gap-1 rounded-sm text-sm text-muted hover:text-fg">
      <IconChevronLeft /> {inLibrary.title}
    </Link>
  ) : (
    <Link to="/wanted" className="mb-4 inline-flex items-center gap-1 rounded-sm text-sm text-muted hover:text-fg">
      <IconChevronLeft /> Wanted
    </Link>
  );
  if (!valid) return <ErrorState error={new Error("This is not an AniDB anime ID.")} />;

  const result = q.data;
  const noProfile = q.error instanceof ApiError && q.error.code === "no_profile";
  return (
    <>
      {back}
      <PageHeader
        title={<>Search: {title}</>}
        description={
          <>
            {episode ? <>Episode {epLabel(episode.kind, episode.number)} only. </> : <>Every wanted episode. </>}
            Nothing is grabbed until you say so, and the profile is advisory here: a rejected release can still be grabbed.
          </>
        }
        actions={
          <>
            <Select
              aria-label="Quality profile"
              className="w-auto"
              value={search.profile ?? ""}
              onChange={(e) => void navigate({ search: (prev) => ({ ...prev, profile: e.target.value ? Number(e.target.value) : undefined }), replace: true })}
            >
              <option value="">{monitor ? "The monitor's profile" : "The first profile"}</option>
              {(profiles.data?.items ?? []).map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </Select>
            <Button icon={<IconRefresh size={14} />} busy={q.isFetching} onClick={() => void q.refetch()}>
              Search again
            </Button>
            <HandoffButton aid={aid} title={title} />
          </>
        }
      />
      {episode ? (
        <p className="mb-3 text-sm">
          <Link to="/search/$aid" params={{ aid: String(aid) }} search={search.profile ? { profile: search.profile } : {}} className="text-accent underline underline-offset-2">
            Search for every wanted episode instead
          </Link>
        </p>
      ) : null}
      {q.isPending ? (
        <Card>
          <Loading label="Asking the indexers" />
        </Card>
      ) : q.isError ? (
        noProfile ? (
          <Card>
            <EmptyState
              title="Create a quality profile first"
              action={
                <Link to="/settings/$section" params={{ section: "quality" }} search={{ profile: "new" }} className="text-accent underline underline-offset-2">
                  New profile from the default
                </Link>
              }
            >
              A search judges every release against a profile, and none exists yet.
            </EmptyState>
          </Card>
        ) : (
          <ErrorState error={q.error} retry={() => void q.refetch()} title="The search failed" />
        )
      ) : result ? (
        <div className="flex flex-col gap-4">
          <p className="flex flex-wrap items-center gap-2 text-sm" data-testid="search-summary">
            <span className="font-medium tnum">
              {num(result.candidates.length)} {result.candidates.length === 1 ? "release" : "releases"}
            </span>
            <span className="text-muted">
              for {(result.wanted ?? []).length > 0 ? <>episodes <span className="tnum">{episodeText(result.wanted ?? [])}</span></> : "no wanted episode"} in AniDB numbering
            </span>
            {result.seadex.used ? <Badge tone={result.seadex.listed ? "ok" : "neutral"}>{result.seadex.listed ? "SeaDex lists this anime" : "SeaDex does not list this anime"}</Badge> : <Badge title="SeaDex is off, or the profile ignores it">SeaDex not asked</Badge>}
            <span className="text-xs text-faint">Grabbing stays possible for {Math.round(result.expires_in_seconds / 60)} minutes after the search.</span>
          </p>
          {result.owned_elsewhere ? <OwnedNote owned={result.owned_elsewhere} policy={result.owned_elsewhere_policy} /> : null}
          <SearchReport result={result} />
          <Card>
            <CardHeader title="Releases" description="Coverage is in AniDB episode numbers. Click a score for its breakdown; click a column to sort." />
            {result.candidates.length === 0 ? (
              <EmptyState title="No release was found">{(result.failures ?? []).length > 0 ? "Some indexers failed; see above." : "The indexers answered with nothing for these queries. The query plan shows what was asked."}</EmptyState>
            ) : (
              <SearchTable
                candidates={result.candidates}
                onGrab={(c, options) => grab.mutate({ c, options })}
                grabbing={grab.isPending ? grab.variables?.c.key : undefined}
                grabbed={grabbed}
                ownedPolicy={result.owned_elsewhere_policy}
                owned={result.owned_elsewhere}
              />
            )}
          </Card>
        </div>
      ) : null}
    </>
  );
}
