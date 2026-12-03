import type { QueryClient } from "@tanstack/react-query";
import { createRootRouteWithContext, createRoute, createRouter, lazyRouteComponent, Outlet, redirect } from "@tanstack/react-router";
import { ApiError } from "./api/client";
import { meQuery, setupStatusQuery } from "./api/queries";
import { isISODate } from "./lib/dates";
import { AppShell } from "./routes/AppShell";
import { LoginPage, SetupPage } from "./routes/Auth";
import { DashboardPage } from "./routes/Dashboard";
import { ErrorState, Loading } from "./ui/primitives";
import { Toaster } from "./ui/Toast";

interface Ctx {
  queryClient: QueryClient;
}

const str = (v: unknown): string | undefined => (typeof v === "string" && v !== "" ? v : undefined);
const posInt = (v: unknown): number | undefined => {
  const n = typeof v === "number" ? v : typeof v === "string" ? Number(v) : NaN;
  return Number.isInteger(n) && n > 0 ? n : undefined;
};
const flag = (v: unknown): true | undefined => (v === true || v === "true" || v === 1 ? true : undefined);
function oneOf<T extends string>(v: unknown, values: readonly T[]): T | undefined {
  return typeof v === "string" && (values as readonly string[]).includes(v) ? (v as T) : undefined;
}

const rootRoute = createRootRouteWithContext<Ctx>()({
  component: () => (
    <>
      <Outlet />
      <Toaster />
    </>
  ),
  notFoundComponent: () => (
    <main className="mx-auto max-w-md p-8">
      <h1 className="text-xl font-semibold">Not found</h1>
      <p className="mt-2 text-sm text-muted">There is no page at this address.</p>
      <a className="mt-4 inline-block text-accent underline" href="/">
        Go to the dashboard
      </a>
    </main>
  ),
  errorComponent: ({ error, reset }) => (
    <main className="mx-auto max-w-xl p-8">
      <ErrorState error={error} retry={reset} title="Something went wrong" />
    </main>
  ),
});

const setupRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/setup",
  beforeLoad: async ({ context }) => {
    const s = await context.queryClient.fetchQuery(setupStatusQuery);
    if (!s.needs_setup) throw redirect({ to: "/login" });
  },
  component: SetupPage,
});

const loginRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/login",
  validateSearch: (s: Record<string, unknown>): { next?: string } => {
    const next = str(s.next);
    // Only a path on this origin is accepted as the place to return to.
    return next && next.startsWith("/") && !next.startsWith("//") ? { next } : {};
  },
  beforeLoad: async ({ context }) => {
    const s = await context.queryClient.fetchQuery(setupStatusQuery);
    if (s.needs_setup) throw redirect({ to: "/setup" });
  },
  component: LoginPage,
});

const appRoute = createRoute({
  getParentRoute: () => rootRoute,
  id: "app",
  beforeLoad: async ({ context, location }) => {
    try {
      await context.queryClient.ensureQueryData(meQuery);
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        const s = await context.queryClient.fetchQuery(setupStatusQuery);
        if (s.needs_setup) throw redirect({ to: "/setup" });
        throw redirect({ to: "/login", search: location.href === "/" ? {} : { next: location.href } });
      }
      throw err;
    }
  },
  component: AppShell,
});

const dashboardRoute = createRoute({ getParentRoute: () => appRoute, path: "/", component: DashboardPage });

export const SORTS = ["title", "-title", "aid", "-aid", "year", "-year", "missing", "-missing", "review", "-review", "added", "-added"] as const;
export type LibrarySort = (typeof SORTS)[number];
export interface LibrarySearch {
  q?: string;
  sort?: LibrarySort;
  review?: true;
  incomplete?: true;
  /** "yes": an enabled monitor; "no": none, or a disabled one. */
  monitored?: "yes" | "no";
  profile?: number;
  type?: string;
  airing?: "airing" | "finished" | "upcoming" | "unknown";
  page?: number;
}

const libraryRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/library",
  validateSearch: (s: Record<string, unknown>): LibrarySearch => {
    const out: LibrarySearch = {};
    const q = str(s.q);
    if (q) out.q = q;
    const sort = oneOf(s.sort, SORTS);
    if (sort && sort !== "title") out.sort = sort;
    if (flag(s.review)) out.review = true;
    if (flag(s.incomplete)) out.incomplete = true;
    const monitored = oneOf(s.monitored, ["yes", "no"] as const);
    if (monitored) out.monitored = monitored;
    const profile = posInt(s.profile);
    if (profile) out.profile = profile;
    const type = str(s.type);
    if (type) out.type = type;
    const airing = oneOf(s.airing, ["airing", "finished", "upcoming", "unknown"] as const);
    if (airing) out.airing = airing;
    const page = posInt(s.page);
    if (page && page > 1) out.page = page;
    return out;
  },
  component: lazyRouteComponent(() => import("./routes/Library"), "LibraryPage"),
});

const animeRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/anime/$id",
  component: lazyRouteComponent(() => import("./routes/AnimeDetail"), "AnimeDetailPage"),
});

export const REVIEW_VIEWS = ["queue", "decided", "findings", "rules"] as const;
export type ReviewView = (typeof REVIEW_VIEWS)[number];

export interface ReviewSearch {
  view?: ReviewView;
  reason?: string;
  id?: number;
  /** Queue only: one release folder, named with the storage root it is in. */
  folder?: string;
  root?: number;
}

const reviewRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/review",
  validateSearch: (s: Record<string, unknown>): ReviewSearch => {
    const out: ReviewSearch = {};
    const view = oneOf(s.view, REVIEW_VIEWS);
    if (view && view !== "queue") out.view = view;
    const reason = str(s.reason);
    if (reason) out.reason = reason;
    const id = posInt(s.id);
    if (id) out.id = id;
    const folder = str(s.folder);
    const root = posInt(s.root);
    if (folder && root) {
      out.folder = folder;
      out.root = root;
    }
    return out;
  },
  component: lazyRouteComponent(() => import("./routes/Review"), "ReviewPage"),
});

export const MAPPING_TABS = ["lookup", "conflicts", "overrides"] as const;
export type MappingTab = (typeof MAPPING_TABS)[number];

const mappingRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/mapping",
  validateSearch: (s: Record<string, unknown>): { tab?: MappingTab; aid?: number } => {
    const out: { tab?: MappingTab; aid?: number } = {};
    const tab = oneOf(s.tab, MAPPING_TABS);
    if (tab && tab !== "lookup") out.tab = tab;
    const aid = posInt(s.aid);
    if (aid) out.aid = aid;
    return out;
  },
  component: lazyRouteComponent(() => import("./routes/Mapping"), "MappingPage"),
});

export const ACTIVITY_TABS = ["queue", "jobs", "blocklist", "rss", "events"] as const;
export type ActivityTab = (typeof ACTIVITY_TABS)[number];

const activityRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/activity",
  validateSearch: (s: Record<string, unknown>): { tab?: ActivityTab; state?: string; kind?: string } => {
    const out: { tab?: ActivityTab; state?: string; kind?: string } = {};
    // "acquisitions" is the queue's name before 2026-12-03; old links keep working.
    const tab = s.tab === "acquisitions" ? "queue" : oneOf(s.tab, ACTIVITY_TABS);
    if (tab && tab !== "queue") out.tab = tab;
    const state = str(s.state);
    if (state) out.state = state;
    const kind = str(s.kind);
    if (kind) out.kind = kind;
    return out;
  },
  component: lazyRouteComponent(() => import("./routes/Activity"), "ActivityPage"),
});

export const SETTINGS_SECTIONS = ["storage", "presentations", "datasets", "metadata", "anidb", "anilist", "media-server", "indexers", "backends", "arr", "quality", "seadex", "notifications", "backups", "general", "api-keys", "account", "appearance"] as const;
export type SettingsSection = (typeof SETTINGS_SECTIONS)[number];

const settingsIndexRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/settings",
  beforeLoad: () => {
    throw redirect({ to: "/settings/$section", params: { section: "storage" } });
  },
});

export interface SettingsSearch {
  /** Quality profiles only: the profile being edited, or "new". */
  profile?: number | "new";
  view?: "explain";
  /** Presentations only: the presentation whose stored shows are open. */
  shows?: number;
  /** AniList only: the outcome of the OAuth callback, which the server puts into the address it redirects to. */
  anilist?: AniListOutcome;
}

export const ANILIST_OUTCOMES = ["connected", "denied", "bad_state", "refused", "not_configured", "failed"] as const;
export type AniListOutcome = (typeof ANILIST_OUTCOMES)[number];

const settingsRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/settings/$section",
  validateSearch: (s: Record<string, unknown>): SettingsSearch => {
    const out: SettingsSearch = {};
    const profile = s.profile === "new" ? "new" : posInt(s.profile);
    if (profile) out.profile = profile;
    if (profile && profile !== "new" && s.view === "explain") out.view = "explain";
    const shows = posInt(s.shows);
    if (shows) out.shows = shows;
    const anilist = oneOf(s.anilist, ANILIST_OUTCOMES);
    if (anilist) out.anilist = anilist;
    return out;
  },
  component: lazyRouteComponent(() => import("./routes/Settings"), "SettingsPage"),
});

/** Essentials first: what everything needs, then what automatic downloads need, then the optional media server. */
export const WELCOME_STEPS = ["datasets", "storage", "indexer", "backend", "presentation", "scan", "monitor", "media-server"] as const;
export type WelcomeStep = (typeof WELCOME_STEPS)[number];

const welcomeRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/welcome",
  validateSearch: (s: Record<string, unknown>): { step?: WelcomeStep } => {
    const step = oneOf(s.step, WELCOME_STEPS);
    return step ? { step } : {};
  },
  component: lazyRouteComponent(() => import("./routes/Welcome"), "WelcomePage"),
});

const wantedRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/wanted",
  component: lazyRouteComponent(() => import("./routes/Wanted"), "WantedPage"),
});

export const CALENDAR_VIEWS = ["agenda", "week", "month"] as const;
export type CalendarView = (typeof CALENDAR_VIEWS)[number];
export interface CalendarSearch {
  view?: CalendarView;
  /** A date in the period shown, YYYY-MM-DD. Absent: today. */
  date?: string;
  monitored?: true;
}

const calendarRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/calendar",
  validateSearch: (s: Record<string, unknown>): CalendarSearch => {
    const view = oneOf(s.view, CALENDAR_VIEWS);
    return {
      ...(view ? { view } : {}),
      ...(isISODate(s.date) ? { date: s.date } : {}),
      ...(s.monitored === true || s.monitored === "true" ? { monitored: true as const } : {}),
    };
  },
  component: lazyRouteComponent(() => import("./routes/Calendar"), "CalendarPage"),
});

export interface AddSearch {
  q?: string;
  /** Ask AniList as well as Kura's own titles. */
  online?: true;
}

const addRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/add",
  validateSearch: (s: Record<string, unknown>): AddSearch => {
    const out: AddSearch = {};
    const q = str(s.q);
    if (q) out.q = q.slice(0, 200);
    if (q && flag(s.online)) out.online = true;
    return out;
  },
  component: lazyRouteComponent(() => import("./routes/Add"), "AddPage"),
});

const EPISODE_KINDS = ["R", "S", "C", "T", "P", "O"] as const;

export interface InteractiveSearch {
  /** One episode, in AniDB numbering. Absent: every wanted episode. */
  kind?: (typeof EPISODE_KINDS)[number];
  number?: number;
  profile?: number;
}

const searchRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/search/$aid",
  validateSearch: (s: Record<string, unknown>): InteractiveSearch => {
    const out: InteractiveSearch = {};
    const kind = oneOf(s.kind, EPISODE_KINDS);
    const number = posInt(s.number);
    if (kind && number) {
      out.kind = kind;
      out.number = number;
    }
    const profile = posInt(s.profile);
    if (profile) out.profile = profile;
    return out;
  },
  component: lazyRouteComponent(() => import("./routes/Search"), "SearchPage"),
});

const acquisitionRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/acquisitions/$id",
  component: lazyRouteComponent(() => import("./routes/AcquisitionDetail"), "AcquisitionDetailPage"),
});

const ownershipRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/ownership",
  validateSearch: (s: Record<string, unknown>): { relation?: "same" | "franchise"; page?: number } => {
    const out: { relation?: "same" | "franchise"; page?: number } = {};
    const relation = oneOf(s.relation, ["same", "franchise"] as const);
    if (relation) out.relation = relation;
    const page = posInt(s.page);
    if (page && page > 1) out.page = page;
    return out;
  },
  component: lazyRouteComponent(() => import("./routes/Ownership"), "OwnershipPage"),
});

export interface ImportSearch {
  /** The storage root browsed. */
  root?: number;
  /** A folder inside it; absent for the root itself. */
  path?: string;
}

const importRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/import",
  validateSearch: (s: Record<string, unknown>): ImportSearch => {
    const root = posInt(s.root);
    if (!root) return {};
    const p = str(s.path);
    // A relative folder only; the server checks it again.
    return p && p.length <= 4096 && !p.startsWith("/") && !p.split("/").some((x) => x === ".." || x === "." || x === "") ? { root, path: p } : { root };
  },
  component: lazyRouteComponent(() => import("./routes/Import"), "ImportPage"),
});

const systemRoute = createRoute({
  getParentRoute: () => appRoute,
  path: "/system",
  component: lazyRouteComponent(() => import("./routes/System"), "SystemPage"),
});

const routeTree = rootRoute.addChildren([
  setupRoute,
  loginRoute,
  appRoute.addChildren([
    dashboardRoute,
    libraryRoute,
    animeRoute,
    reviewRoute,
    mappingRoute,
    activityRoute,
    wantedRoute,
    calendarRoute,
    addRoute,
    searchRoute,
    acquisitionRoute,
    ownershipRoute,
    importRoute,
    systemRoute,
    settingsIndexRoute,
    settingsRoute,
    welcomeRoute,
  ]),
]);

export function createAppRouter(queryClient: QueryClient) {
  return createRouter({
    routeTree,
    context: { queryClient },
    defaultPreload: "intent",
    defaultPreloadStaleTime: 0,
    defaultPendingComponent: () => <Loading />,
    scrollRestoration: true,
  });
}

declare module "@tanstack/react-router" {
  interface Register {
    router: ReturnType<typeof createAppRouter>;
  }
}
