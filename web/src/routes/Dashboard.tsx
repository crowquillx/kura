import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { type ReactNode, useState } from "react";
import { useEventStream } from "../api/events";
import { calendarQuery, dashboardQuery, healthQuery, wantedAllQuery } from "../api/queries";
import type { CalendarStatus, Dashboard, Health } from "../api/types";
import { addDays, todayISO, weekdayShort } from "../lib/dates";
import { readPref, writePref } from "../lib/prefs";
import type { WelcomeStep } from "../router";
import { SecretsLockedNote } from "../features/backups";
import { EventList, mergeEvents } from "../features/EventList";
import { dateTime, num } from "../lib/format";
import { IconAlert, IconChevronRight } from "../ui/icons";
import { Badge, Button, buttonClass, Card, CardHeader, ErrorState, PageHeader, Skeleton, Stat, type Tone } from "../ui/primitives";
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
          <Link to="/activity" search={{}} className={buttonClass("ghost", "sm")}>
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
              <Link to="/activity" search={{ state: "failed" }} className={link}>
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
              <Link to="/activity" search={{ state: "replacement_pending" }} className={link}>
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

/* ---------- Setup ---------- */

export const LIBRARY_ONLY_PREF = "kura.dashboard.library-only";

type SetupGap = { step: WelcomeStep; text: string };

/** What is missing for Kura to work, and for it to download by itself. */
export function setupGaps(d: Pick<Dashboard, "storage_roots" | "setup">): { library: SetupGap[]; downloads: SetupGap[] } {
  const library: SetupGap[] = [];
  if (d.storage_roots.length === 0) library.push({ step: "storage", text: "no storage root" });
  const downloads: SetupGap[] = [];
  // A server older than the setup counts says nothing; nothing is claimed then.
  if (d.setup) {
    if (d.setup.indexers === 0) downloads.push({ step: "indexer", text: "no indexer" });
    if (d.setup.backends === 0) downloads.push({ step: "backend", text: "no download backend" });
    if (d.setup.monitors === 0) downloads.push({ step: "monitor", text: "nothing monitored" });
  }
  return { library, downloads };
}

export function SetupPrompt({ d }: { d: Dashboard }) {
  const [libraryOnly, setLibraryOnly] = useState(() => readPref(LIBRARY_ONLY_PREF) === "1");
  const { library, downloads } = setupGaps(d);
  if (library.length > 0) {
    return (
      <Card className="flex flex-wrap items-center justify-between gap-3 border-accent/40 bg-accent-soft p-4" data-testid="setup-prompt">
        <p className="text-sm">
          <strong>Nothing is connected yet.</strong> Add a storage root and run a first scan to fill the library.
        </p>
        <Link to="/welcome" search={{ step: "storage" }} className={buttonClass("primary")}>
          Continue setup
        </Link>
      </Card>
    );
  }
  if (downloads.length === 0 || libraryOnly) return null;
  const first = downloads[0] as SetupGap;
  return (
    <Card className="flex flex-wrap items-center justify-between gap-3 border-accent/40 bg-accent-soft p-4" data-testid="setup-prompt">
      <div className="min-w-0 flex-1 basis-72 text-sm">
        <p>
          <strong>Kura does not download anything by itself yet:</strong> {downloads.map((g) => g.text).join(", ")}.
        </p>
        <p className="mt-1 text-muted">An indexer finds releases, a download backend fetches them, and a monitor says which anime to look for. All three are needed for automatic downloads.</p>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <Button
          variant="ghost"
          onClick={() => {
            writePref(LIBRARY_ONLY_PREF, "1");
            setLibraryOnly(true);
          }}
        >
          I only manage a library
        </Button>
        <Link to="/welcome" search={{ step: first.step }} className={buttonClass("primary")}>
          Set up downloads
        </Link>
      </div>
    </Card>
  );
}

/* ---------- Needs attention ---------- */

interface Problem {
  key: string;
  text: ReactNode;
  tone: "danger" | "warn";
}

export function problemsOf(d: Dashboard, h: Health | undefined): Problem[] {
  const out: Problem[] = [];
  if (!d.datasets.loaded)
    out.push({
      key: "datasets",
      tone: "danger",
      text: (
        <>
          The mapping datasets are not loaded, so nothing can be identified or searched.{" "}
          <Link to="/settings/$section" params={{ section: "datasets" }} className="underline">
            Update datasets
          </Link>
        </>
      ),
    });
  for (const r of d.storage_roots) {
    if (r.healthy || r.health === "unknown") continue;
    out.push({ key: `root-${r.id}`, tone: "danger", text: <>Storage root <strong>{r.name}</strong> is {r.health}{r.reason ? `: ${r.reason}` : "."} Nothing that depends on it is removed while it is.</> });
  }
  if (d.acquisitions.failed > 0)
    out.push({
      key: "acq-failed",
      tone: "warn",
      text: (
        <>
          {num(d.acquisitions.failed)} {d.acquisitions.failed === 1 ? "download gave up" : "downloads gave up"}.{" "}
          <Link to="/activity" search={{ state: "failed" }} className="underline">
            See and retry
          </Link>
        </>
      ),
    });
  if (d.jobs.failed > 0)
    out.push({
      key: "jobs-failed",
      tone: "warn",
      text: (
        <>
          {num(d.jobs.failed)} {d.jobs.failed === 1 ? "background job failed" : "background jobs failed"}.{" "}
          <Link to="/activity" search={{ tab: "jobs", state: "failed" }} className="underline">
            Open jobs
          </Link>
        </>
      ),
    });
  if (h?.anidb?.banned) out.push({ key: "anidb", tone: "danger", text: "AniDB refused Kura's requests (a ban). Kura waits 24 hours before asking again." });
  else if (h?.anidb?.state === "backoff") out.push({ key: "anidb", tone: "warn", text: `AniDB asked Kura to slow down; it waits until ${dateTime(h.anidb.backoff_until)}.` });
  if (h?.arr && h.arr.failing > 0) out.push({ key: "arr", tone: "warn", text: `${num(h.arr.failing)} quality ${h.arr.failing === 1 ? "profile" : "profiles"} could not sync from Sonarr.` });
  return out;
}

function Attention({ d }: { d: Dashboard }) {
  const health = useQuery(healthQuery);
  const problems = problemsOf(d, health.data);
  if (problems.length === 0) return null;
  return (
    <Card className="border-danger/40" data-testid="attention">
      <CardHeader
        title="Needs attention"
        actions={
          <Link to="/system" className={buttonClass("ghost", "sm")}>
            System health
          </Link>
        }
      />
      <ul className="divide-y divide-line text-sm">
        {problems.map((p) => (
          <li key={p.key} className="flex items-start gap-2.5 px-4 py-2.5" data-testid="problem">
            <IconAlert className={p.tone === "danger" ? "mt-0.5 shrink-0 text-danger" : "mt-0.5 shrink-0 text-warn"} />
            <span className="min-w-0 wrap-anywhere">{p.text}</span>
          </li>
        ))}
      </ul>
    </Card>
  );
}

/* ---------- Wanted and upcoming ---------- */

function WantedCard() {
  const q = useQuery(wantedAllQuery({ page_size: 1 }));
  const c = q.data?.counts;
  const link = "underline decoration-line-strong underline-offset-2 hover:text-fg";
  return (
    <Card data-testid="wanted-card">
      <CardHeader
        title="Wanted"
        actions={
          <Link to="/wanted" className={buttonClass("ghost", "sm")}>
            Open Wanted
          </Link>
        }
      />
      {q.isError ? (
        <p className="p-4 text-sm text-muted">The wanted list could not be read.</p>
      ) : (
        <div className="grid grid-cols-3 gap-4 p-4">
          <Stat label="Missing episodes" value={<span data-testid="stat-wanted-missing">{c ? num(c.missing) : "…"}</span>} tone={c && c.missing > 0 ? "warn" : undefined} hint="aired, monitored, not in the library" />
          <Stat label="Upgrades wanted" value={<span data-testid="stat-wanted-upgrades">{c ? num(c.upgrades) : "…"}</span>} hint="a better release would be taken" />
          <Stat
            label="On their way"
            value={<span data-testid="stat-wanted-in-flight">{c ? num(c.in_flight) : "…"}</span>}
            hint={
              <Link to="/activity" search={{}} className={link}>
                the queue
              </Link>
            }
          />
        </div>
      )}
    </Card>
  );
}

const UPCOMING_DAYS = 7;
const UPCOMING_MAX = 8;
const CAL_STATUS: Record<CalendarStatus, { text: string; tone: Tone }> = {
  have: { text: "in the library", tone: "ok" },
  missing: { text: "missing", tone: "warn" },
  in_flight: { text: "on its way", tone: "accent" },
  upgrade_wanted: { text: "upgrade wanted", tone: "info" },
  not_aired: { text: "not aired", tone: "neutral" },
};

function UpcomingCard() {
  const today = todayISO();
  const q = useQuery(calendarQuery(today, addDays(today, UPCOMING_DAYS - 1), false));
  const items = q.data?.items ?? [];
  return (
    <Card data-testid="upcoming-card">
      <CardHeader
        title="Airing this week"
        actions={
          <Link to="/calendar" className={buttonClass("ghost", "sm")}>
            Calendar
          </Link>
        }
      />
      {q.isPending ? (
        <div className="p-4">
          <Skeleton className="h-16" />
        </div>
      ) : q.isError ? (
        <p className="p-4 text-sm text-muted">The calendar could not be read.</p>
      ) : items.length === 0 ? (
        <p className="p-4 text-sm text-muted">No episode of the library or of a monitored anime airs in the next {UPCOMING_DAYS} days, as far as the stored metadata knows.</p>
      ) : (
        <ul className="divide-y divide-line text-sm">
          {items.slice(0, UPCOMING_MAX).map((e) => (
            <li key={`${e.aid}-${e.kind}-${e.number}`} className="flex flex-wrap items-center gap-x-3 gap-y-0.5 px-4 py-2" data-testid="upcoming-episode">
              <span className="w-24 shrink-0 text-xs text-muted">{e.air_date === today ? "Today" : weekdayShort(e.air_date) + " " + e.air_date.slice(8)}</span>
              <span className="min-w-0 flex-1 truncate">
                {e.anime_id !== null ? (
                  <Link to="/anime/$id" params={{ id: String(e.anime_id) }} className="font-medium hover:underline">
                    {e.title}
                  </Link>
                ) : (
                  <span className="font-medium">{e.title}</span>
                )}{" "}
                <span className="text-muted">· {e.label}</span>
              </span>
              <Badge tone={CAL_STATUS[e.status].tone}>{CAL_STATUS[e.status].text}</Badge>
            </li>
          ))}
          {items.length > UPCOMING_MAX ? (
            <li className="px-4 py-2 text-xs text-muted">
              and {num(items.length - UPCOMING_MAX)} more on the{" "}
              <Link to="/calendar" className="underline">
                calendar
              </Link>
            </li>
          ) : null}
        </ul>
      )}
    </Card>
  );
}

/* ---------- Page ---------- */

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

  return (
    <>
      <PageHeader title="Dashboard" />
      <div className="flex flex-col gap-4">
        <SetupPrompt d={d} />

        {d.secrets === "locked" ? <SecretsLockedNote /> : null}

        <Attention d={d} />

        <ReviewCard d={d} />

        <div className="grid gap-4 xl:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
          <div className="flex min-w-0 flex-col gap-4">
            <AcquisitionsCard d={d} />
            <WantedCard />
            <UpcomingCard />
            <Card>
              <CardHeader
                title="Library"
                actions={
                  <Link to="/library" className={buttonClass("ghost", "sm")}>
                    Open the library
                  </Link>
                }
              />
              <div className="grid grid-cols-2 gap-x-4 gap-y-5 p-4 sm:grid-cols-4">
                <Stat label="Anime" value={<span data-testid="stat-anime">{num(d.anime)}</span>} />
                <Stat label="Episodes" value={<span data-testid="stat-episodes">{num(d.episodes)}</span>} />
                <Stat
                  label="Files"
                  value={<span data-testid="stat-assets">{num(d.assets.total)}</span>}
                  hint={notAvailable > 0 ? `${num(notAvailable)} not available` : "all available"}
                  tone={notAvailable > 0 ? "warn" : undefined}
                />
                <Stat
                  label="Incomplete anime"
                  value={d.missing_episodes.datasets_loaded ? <span data-testid="stat-incomplete">{num(d.missing_episodes.incomplete_anime)}</span> : "–"}
                  hint={
                    d.missing_episodes.datasets_loaded ? (
                      <Link to="/library" search={{ incomplete: true }} className="underline decoration-line-strong underline-offset-2 hover:text-fg">
                        {num(d.missing_episodes.missing_episodes)} regular episodes missing
                      </Link>
                    ) : (
                      "datasets not loaded"
                    )
                  }
                />
              </div>
              <p className="border-t border-line px-4 py-2.5 text-xs text-faint">
                Counted for the {num(d.missing_episodes.anime_with_known_count)} anime whose episode count the datasets know, monitored or not; Wanted counts what monitors want.
              </p>
            </Card>
            <OwnershipCard count={d.ownership_conflicts} />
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
