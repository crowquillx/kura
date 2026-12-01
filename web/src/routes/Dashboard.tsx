import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useEventStream } from "../api/events";
import { dashboardQuery } from "../api/queries";
import type { Dashboard } from "../api/types";
import { SecretsLockedNote } from "../features/backups";
import { EventList, mergeEvents } from "../features/EventList";
import { bytes, humanize, num, relative } from "../lib/format";
import { IconChevronRight } from "../ui/icons";
import { Badge, buttonClass, Card, CardHeader, ErrorState, PageHeader, Skeleton, Stat, StateBadge } from "../ui/primitives";
import { ConnectionState } from "./AppShell";

function ReviewCard({ d }: { d: Dashboard }) {
  const n = d.review.count;
  const findings = d.source_findings?.open ?? 0;
  return (
    <Card className={n > 0 ? "border-warn/40 bg-warn-soft" : undefined} data-testid="review-card">
      <div className="flex flex-wrap items-center justify-between gap-4 p-4">
        <div className="min-w-0">
          <p className="text-xs font-medium text-muted">Waiting for review</p>
          <p className="mt-1 flex items-baseline gap-3">
            <span className={`text-3xl font-semibold tracking-tight tnum ${n > 0 ? "text-warn" : ""}`} data-testid="stat-review">
              {num(n)}
            </span>
            <span className="text-sm text-muted">
              {n === 0 ? "Nothing needs a decision." : n === 1 ? "file Kura would not decide by itself" : "files Kura would not decide by itself"}
            </span>
          </p>
          {d.review.by_reason.length > 0 ? (
            <ul className="mt-3 flex flex-wrap gap-1.5" aria-label="Review reasons">
              {d.review.by_reason.map((r) => (
                <li key={r.reason}>
                  <Link to="/review" search={{ reason: r.reason }} className="rounded-sm">
                    <Badge tone="warn">
                      {r.reason.replace(/_/g, " ")} · {num(r.count)}
                    </Badge>
                  </Link>
                </li>
              ))}
            </ul>
          ) : null}
          {findings > 0 ? (
            <p className="mt-3 text-sm text-muted">
              <Link to="/review" search={{ view: "findings" }} className="underline decoration-line-strong underline-offset-2 hover:text-fg" data-testid="stat-findings">
                <span className="tnum">{num(findings)}</span> library {findings === 1 ? "link points" : "links point"} at a file under the wrong episode
              </Link>
              . The files themselves are identified.
            </p>
          ) : null}
        </div>
        <Link to="/review" className={buttonClass(n > 0 ? "primary" : "secondary")}>
          Open the review queue <IconChevronRight />
        </Link>
      </div>
    </Card>
  );
}

/** Acquisition counts, as GET /dashboard reports them. */
export function AcquisitionsCard({ d }: { d: Pick<Dashboard, "acquisitions" | "pending_upgrades"> }) {
  const { in_flight: inFlight, failed, not_cached_24h: missed } = d.acquisitions;
  const replacing = d.pending_upgrades;
  const link = "underline decoration-line-strong underline-offset-2 hover:text-fg";
  return (
    <Card data-testid="acquisitions-card">
      <CardHeader
        title="Acquisitions"
        actions={
          <Link to="/activity" search={{ tab: "acquisitions" }} className={buttonClass("ghost", "sm")}>
            All acquisitions
          </Link>
        }
      />
      <div className="grid grid-cols-2 gap-x-4 gap-y-5 p-4 sm:grid-cols-4">
        <Stat label="In flight" value={<span data-testid="stat-acq-in-flight">{num(inFlight)}</span>} hint={inFlight > 0 ? "pending, searching, submitted, processing or not cached" : "nothing is on its way"} />
        <Stat
          label="Failed"
          value={<span data-testid="stat-acq-failed">{num(failed)}</span>}
          tone={failed > 0 ? "danger" : undefined}
          hint={
            failed > 0 ? (
              <Link to="/activity" search={{ tab: "acquisitions", state: "failed" }} className={link}>
                can be retried
              </Link>
            ) : (
              "none gave up"
            )
          }
        />
        <Stat label="Not cached, last 24 h" value={<span data-testid="stat-acq-not-cached">{num(missed)}</span>} tone={missed > 0 ? "warn" : undefined} hint="cache misses, from the acquisition history" />
        <Stat
          label="Upgrades under way"
          value={<span data-testid="stat-acq-upgrades">{num(replacing)}</span>}
          hint={
            replacing > 0 ? (
              <Link to="/activity" search={{ tab: "acquisitions", state: "replacement_pending" }} className={link}>
                releases being replaced by a better one
              </Link>
            ) : (
              "no release is being replaced"
            )
          }
        />
      </div>
      <p className="border-t border-line px-4 py-2.5 text-xs text-faint">
        “Upgrades under way” counts releases being replaced; upgrades that are wanted and not yet found are on the{" "}
        <Link to="/wanted" className={link}>
          Wanted
        </Link>{" "}
        page.
      </p>
    </Card>
  );
}

/** Library anime that a reference library already holds. Links to the list. */
export function OwnershipCard({ count }: { count: number }) {
  return (
    <Card className={count > 0 ? "border-info/40 bg-info-soft" : undefined} data-testid="ownership-card">
      <div className="flex flex-wrap items-center justify-between gap-4 p-4">
        <div className="min-w-0">
          <p className="text-xs font-medium text-muted">Ownership conflicts</p>
          <p className="mt-1 flex flex-wrap items-baseline gap-x-3 gap-y-1">
            <span className={`text-2xl font-semibold tracking-tight tnum ${count > 0 ? "text-info" : ""}`} data-testid="stat-ownership-conflicts">
              {num(count)}
            </span>
            <span className="text-sm text-muted">
              {count === 0 ? "Nothing in the library is also held by a reference library." : count === 1 ? "anime that a reference library already holds, itself or through its franchise" : "anime that a reference library already holds, themselves or through their franchise"}
            </span>
          </p>
        </div>
        <Link to="/ownership" className={buttonClass("secondary")}>
          Open the list <IconChevronRight />
        </Link>
      </div>
    </Card>
  );
}

function RemoteIo({ io }: { io: Dashboard["io"] }) {
  return (
    <Card data-testid="remote-io">
      <CardHeader title="Remote I/O" description="Filesystem calls Kura made against your storage roots since they were added." />
      <div className="grid grid-cols-3 gap-4 p-4">
        <Stat label="Metadata calls" value={<span data-testid="stat-metadata-calls">{num(io.metadata_calls)}</span>} />
        <Stat label="Content opens" value={<span data-testid="stat-content-opens">{num(io.content_opens)}</span>} tone={io.content_opens === 0 ? "ok" : "danger"} />
        <Stat label="Content bytes read" value={<span data-testid="stat-content-bytes">{bytes(io.content_bytes_read)}</span>} tone={io.content_bytes_read === 0 ? "ok" : "danger"} />
      </div>
      {io.roots.length > 0 ? (
        <div className="border-t border-line">
          <table className="rtable">
            <thead>
              <tr>
                <th>Root</th>
                <th className="num">readdir</th>
                <th className="num">stat</th>
                <th className="num">lstat</th>
                <th className="num">readlink</th>
                <th className="num">Errors</th>
                <th className="num">Timeouts</th>
              </tr>
            </thead>
            <tbody>
              {io.roots.map((r) => (
                <tr key={r.root}>
                  <td data-label="Root" className="font-medium">
                    {r.root}
                  </td>
                  <td data-label="readdir" className="num">{num(r.readdir_calls)}</td>
                  <td data-label="stat" className="num">{num(r.stat_calls)}</td>
                  <td data-label="lstat" className="num">{num(r.lstat_calls)}</td>
                  <td data-label="readlink" className="num">{num(r.readlink_calls)}</td>
                  <td data-label="Errors" className="num">{num(r.errors)}</td>
                  <td data-label="Timeouts" className="num">{num(r.timeouts)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}
      <p className="border-t border-line px-4 py-3 text-xs text-muted">
        The two content counters show that Kura itself opened no media file and read none of its bytes: it works from
        names, sizes and link targets only. They say nothing about your media server, which probes and plays files on
        its own, outside Kura.
      </p>
    </Card>
  );
}

export function DashboardPage() {
  const q = useQuery(dashboardQuery);
  const stream = useEventStream();

  if (q.isPending) {
    return (
      <>
        <PageHeader title="Dashboard" />
        <div className="grid gap-4" aria-busy="true">
          <Skeleton className="h-28" />
          <Skeleton className="h-24" />
          <Skeleton className="h-64" />
        </div>
      </>
    );
  }
  if (q.isError) {
    return (
      <>
        <PageHeader title="Dashboard" />
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      </>
    );
  }
  const d = q.data;
  const available = d.assets.by_state.available ?? 0;
  const notAvailable = d.assets.total - available;
  const events = mergeEvents(stream.recent, d.recent_events, 12);
  const jobsActive = d.jobs.by_kind_state.filter((j) => j.state === "queued" || j.state === "running").reduce((n, j) => n + j.count, 0);

  return (
    <>
      <PageHeader title="Dashboard" />
      <div className="flex flex-col gap-4">
        {d.storage_roots.length === 0 ? (
          <Card className="flex flex-wrap items-center justify-between gap-3 border-accent/40 bg-accent-soft p-4">
            <p className="text-sm">
              <strong>Nothing is connected yet.</strong> Add a storage root and run a first scan to fill the library.
            </p>
            <Link to="/welcome" className={buttonClass("primary")}>
              Continue setup
            </Link>
          </Card>
        ) : null}

        {d.secrets === "locked" ? <SecretsLockedNote /> : null}

        <ReviewCard d={d} />

        <Card>
          <div className="grid grid-cols-2 gap-x-4 gap-y-5 p-4 sm:grid-cols-3 xl:grid-cols-6">
            <Stat label="Anime" value={<span data-testid="stat-anime">{num(d.anime)}</span>} />
            <Stat label="Episodes in library" value={<span data-testid="stat-episodes">{num(d.episodes)}</span>} />
            <Stat
              label="Files"
              value={<span data-testid="stat-assets">{num(d.assets.total)}</span>}
              hint={notAvailable > 0 ? `${num(notAvailable)} not available` : "all available"}
              tone={notAvailable > 0 ? "warn" : undefined}
            />
            <Stat
              label="Missing episodes"
              value={
                d.missing_episodes.datasets_loaded ? <span data-testid="stat-missing">{num(d.missing_episodes.missing_episodes)}</span> : "–"
              }
              hint={
                d.missing_episodes.datasets_loaded ? (
                  <Link to="/library" search={{ incomplete: true }} className="underline decoration-line-strong underline-offset-2 hover:text-fg">
                    {num(d.missing_episodes.incomplete_anime)} incomplete anime
                  </Link>
                ) : (
                  "datasets not loaded"
                )
              }
            />
            <Stat
              label="Failed jobs"
              value={<span data-testid="stat-failed-jobs">{num(d.jobs.failed)}</span>}
              tone={d.jobs.failed > 0 ? "danger" : undefined}
              hint={
                <Link to="/activity" search={d.jobs.failed > 0 ? { state: "failed" } : {}} className="underline decoration-line-strong underline-offset-2 hover:text-fg">
                  {jobsActive > 0 ? `${num(jobsActive)} queued or running` : "open activity"}
                </Link>
              }
            />
            <Stat
              label="Datasets"
              value={d.datasets.loaded ? <span className="text-lg">loaded</span> : <span className="text-lg text-warn">not loaded</span>}
              hint={d.datasets.loaded ? `${(d.datasets.sources ?? []).join(", ")} · ${relative(d.datasets.loaded_at)}` : <Link to="/settings/$section" params={{ section: "datasets" }} className="underline">update datasets</Link>}
            />
          </div>
          <p className="border-t border-line px-4 py-2.5 text-xs text-faint">
            Missing episodes count regular episodes only, for the {num(d.missing_episodes.anime_with_known_count)} anime whose episode count the datasets know.
          </p>
        </Card>

        <div className="grid gap-4 xl:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
          <div className="flex min-w-0 flex-col gap-4">
            <AcquisitionsCard d={d} />
            <OwnershipCard count={d.ownership_conflicts} />
            <Card data-testid="storage-health">
              <CardHeader
                title="Storage roots"
                actions={
                  <Link to="/settings/$section" params={{ section: "storage" }} className={buttonClass("ghost", "sm")}>
                    Manage
                  </Link>
                }
              />
              {d.storage_roots.length === 0 ? (
                <p className="p-4 text-sm text-muted">No storage root is defined.</p>
              ) : (
                <ul className="divide-y divide-line">
                  {d.storage_roots.map((r) => (
                    <li key={r.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-2.5">
                      <span className="font-medium">{r.name}</span>
                      <Badge>{r.kind}</Badge>
                      <StateBadge value={r.health} />
                      <span className="min-w-0 flex-1 basis-40 truncate font-mono text-xs text-muted" title={r.path}>
                        {r.path}
                      </span>
                      {r.reason ? <span className="basis-full text-xs text-warn wrap-anywhere">{r.reason}</span> : null}
                      {r.kind === "library" ? <span className="text-xs text-faint">scanned {relative(r.last_scan_at)}</span> : null}
                    </li>
                  ))}
                </ul>
              )}
            </Card>

            <RemoteIo io={d.io} />

            {d.jobs.recent_failed.length > 0 ? (
              <Card>
                <CardHeader title="Recently failed jobs" />
                <ul className="divide-y divide-line text-sm">
                  {d.jobs.recent_failed.map((j) => (
                    <li key={j.id} className="px-4 py-2.5">
                      <p className="flex flex-wrap items-center gap-2">
                        <span className="font-medium">{humanize(j.kind)}</span>
                        <span className="text-xs text-faint tnum">job {j.id}</span>
                        <span className="text-xs text-faint">{relative(j.finished_at ?? j.updated_at)}</span>
                      </p>
                      <p className="mt-0.5 text-xs text-danger wrap-anywhere">{j.last_error}</p>
                    </li>
                  ))}
                </ul>
              </Card>
            ) : null}
          </div>

          <Card className="min-w-0 self-start" data-testid="recent-activity">
            <CardHeader
              title="Recent activity"
              actions={
                <>
                  <ConnectionState />
                  <Link to="/activity" search={{ tab: "events" }} className={buttonClass("ghost", "sm")}>
                    All events
                  </Link>
                </>
              }
            />
            {events.length === 0 ? <p className="p-4 text-sm text-muted">Nothing has happened yet.</p> : <EventList events={events} label="Recent events" />}
          </Card>
        </div>
      </div>
    </>
  );
}
