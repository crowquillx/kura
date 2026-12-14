import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, Outlet, useNavigate, useRouterState } from "@tanstack/react-router";
import { type ComponentType, useEffect, useRef, useState } from "react";
import { api } from "../api/client";
import { getEventStream, type StreamState, useEventStream } from "../api/events";
import { dashboardQuery, healthQuery, meQuery } from "../api/queries";
import { GlobalSearch } from "../features/globalsearch";
import { cx } from "../lib/format";
import { GO_KEYS, useGlobalShortcuts } from "../lib/shortcuts";
import { type ThemeChoice, useTheme } from "../lib/theme";
import { Dialog } from "../ui/Dialog";
import {
  IconActivity,
  IconCalendar,
  IconFolder,
  IconHome,
  IconInfo,
  IconLibrary,
  IconLink,
  IconLogout,
  IconMap,
  IconMenu,
  IconMonitor,
  IconMoon,
  IconPlus,
  IconReview,
  IconSearch,
  IconSettings,
  IconSun,
  IconWanted,
} from "../ui/icons";
import { IconButton } from "../ui/primitives";
import { toast } from "../ui/Toast";
import { Brand } from "./Auth";

type NavPath = "/" | "/library" | "/calendar" | "/wanted" | "/activity" | "/review" | "/settings" | "/add" | "/import" | "/mapping" | "/ownership" | "/system";

export interface NavItem {
  to: NavPath;
  label: string;
  group: "Overview" | "Manage" | "Tools";
  short?: string;
  icon: ComponentType<{ size?: number }>;
  exact?: boolean;
  /** A sentence for the "More" lists, where the label alone may not say enough. */
  hint?: string;
}

/** The pages a person uses every day, in the order an *arr user knows. */
export const PRIMARY_NAV: NavItem[] = [
  { group: "Overview", to: "/", label: "Dashboard", short: "Home", icon: IconHome, exact: true },
  { group: "Overview", to: "/library", label: "Library", icon: IconLibrary },
  { group: "Overview", to: "/calendar", label: "Calendar", icon: IconCalendar, hint: "Episodes airing soon and recently" },
  { group: "Manage", to: "/wanted", label: "Wanted", icon: IconWanted, hint: "Missing episodes and upgrades" },
  { group: "Manage", to: "/activity", label: "Activity", icon: IconActivity, hint: "The download queue, jobs and events" },
  { group: "Manage", to: "/review", label: "Review", icon: IconReview },
  { group: "Tools", to: "/settings", label: "Settings", icon: IconSettings, hint: "Storage, indexers, downloads, metadata" },
];

/** Reachable, but not every day. */
export const MORE_NAV: NavItem[] = [
  { group: "Manage", to: "/add", label: "Add anime", icon: IconPlus, hint: "Find an anime by title and monitor it" },
  { group: "Manage", to: "/import", label: "Import", icon: IconFolder, hint: "Bring in a folder Kura did not download" },
  { group: "Tools", to: "/mapping", label: "Mapping", icon: IconMap, hint: "How AniDB episodes line up with TVDB" },
  { group: "Tools", to: "/ownership", label: "Ownership", icon: IconLink, hint: "Anime a reference library already holds" },
  { group: "Tools", to: "/system", label: "System", icon: IconInfo, hint: "Scheduled tasks, health, version" },
];

/** The phone's bottom bar: four pages and "More", never more than five. */
export const MOBILE_NAV: NavPath[] = ["/", "/library", "/activity", "/review"];
export const MOBILE_MORE: NavItem[] = [...PRIMARY_NAV.filter((n) => !MOBILE_NAV.includes(n.to)), ...MORE_NAV];

function isActive(path: string, n: NavItem): boolean {
  return n.exact ? path === n.to : path === n.to || path.startsWith(`${n.to}/`);
}

const STREAM_TEXT: Record<StreamState, string> = {
  idle: "Live updates off",
  connecting: "Connecting",
  open: "Live",
  reconnecting: "Reconnecting",
};

export function ConnectionState({ compact }: { compact?: boolean }) {
  const { state } = useEventStream();
  return (
    <span
      role="status"
      data-testid="connection-state"
      data-state={state}
      title={state === "open" ? "Connected to the event stream. Changes appear without a reload." : "The event stream is not connected. Data may be out of date."}
      className="inline-flex items-center gap-1.5 text-xs text-muted"
    >
      <span
        aria-hidden="true"
        className={cx("size-2 rounded-full", state === "open" ? "bg-ok" : state === "idle" ? "bg-faint" : "animate-pulse-soft bg-warn")}
      />
      <span className={compact ? "sr-only" : undefined}>{STREAM_TEXT[state]}</span>
    </span>
  );
}

const THEME_NEXT: Record<ThemeChoice, ThemeChoice> = { system: "dark", dark: "light", light: "system" };
const THEME_ICON = { system: IconMonitor, dark: IconMoon, light: IconSun };

export function ThemeToggle() {
  const [theme, setTheme] = useTheme();
  const Icon = THEME_ICON[theme];
  return (
    <IconButton label={`Theme: ${theme}. Switch to ${THEME_NEXT[theme]}`} onClick={() => setTheme(THEME_NEXT[theme])} data-testid="theme-toggle">
      <Icon />
    </IconButton>
  );
}

function ReviewCount() {
  const q = useQuery(dashboardQuery);
  const n = q.data?.review.count ?? 0;
  if (n === 0) return null;
  return (
    <span data-testid="nav-review-count" className="rounded-full bg-warn-soft px-1.5 text-2xs font-semibold text-warn tnum">
      {n}
      <span className="sr-only"> waiting for review</span>
    </span>
  );
}

function SideLink({ n }: { n: NavItem }) {
  return (
    <Link
      to={n.to}
      activeOptions={{ exact: n.exact ?? false }}
      className="flex h-10 items-center gap-3 rounded-md px-3 text-sm text-muted transition-colors hover:bg-hover hover:text-fg"
      activeProps={{ className: "bg-accent-soft !text-accent font-semibold", "aria-current": "page" }}
    >
      <n.icon size={19} />
      <span className="flex-1">{n.label}</span>
      {n.to === "/review" ? <ReviewCount /> : null}
    </Link>
  );
}

/** The list of keyboard shortcuts, opened with `?`. */
export function ShortcutHelp({ open, onClose }: { open: boolean; onClose: () => void }) {
  const row = "flex items-center justify-between gap-4 py-1.5";
  const kbd = "rounded border border-line bg-raised px-1.5 py-0.5 font-mono text-xs";
  return (
    <Dialog open={open} onClose={onClose} size="sm" title="Keyboard shortcuts" description="They do nothing while you type in a field.">
      <dl className="divide-y divide-line text-sm" data-testid="shortcut-list">
        <div className={row}>
          <dt>Search anime</dt>
          <dd>
            <kbd className={kbd}>/</kbd>
          </dd>
        </div>
        {GO_KEYS.map((g) => (
          <div key={g.key} className={row}>
            <dt>Go to {g.label}</dt>
            <dd className="flex items-center gap-1">
              <kbd className={kbd}>g</kbd>
              <span className="text-faint">then</span>
              <kbd className={kbd}>{g.key}</kbd>
            </dd>
          </div>
        ))}
        <div className={row}>
          <dt>Show this list</dt>
          <dd>
            <kbd className={kbd}>?</kbd>
          </dd>
        </div>
      </dl>
      <p className="mt-3 text-xs text-muted">The review queue has keys of its own; press ? there to see them.</p>
    </Dialog>
  );
}

/** The phone's "More" sheet: every page that is not on the bottom bar. */
export function MoreSheet({ open, onClose }: { open: boolean; onClose: () => void }) {
  return (
    <Dialog open={open} onClose={onClose} size="sm" title="More">
      <nav aria-label="More pages">
        <ul className="grid grid-cols-1 gap-1">
          {MOBILE_MORE.map((n) => (
            <li key={n.to}>
              <Link
                to={n.to}
                onClick={onClose}
                className="flex items-center gap-3 rounded-md px-2.5 py-2 text-sm hover:bg-hover"
                activeProps={{ className: "bg-raised font-medium", "aria-current": "page" }}
              >
                <n.icon size={19} />
                <span className="min-w-0 flex-1">
                  <span className="block">{n.label}</span>
                  {n.hint ? <span className="block text-xs text-muted">{n.hint}</span> : null}
                </span>
              </Link>
            </li>
          ))}
        </ul>
      </nav>
    </Dialog>
  );
}

export function AppShell() {
  const client = useQueryClient();
  const navigate = useNavigate();
  const path = useRouterState({ select: (s) => s.location.pathname });
  const me = useQuery(meQuery);
  const health = useQuery(healthQuery);
  const searchRef = useRef<HTMLInputElement>(null);
  const [searchOpen, setSearchOpen] = useState(false);
  const [moreOpen, setMoreOpen] = useState(false);
  const [helpOpen, setHelpOpen] = useState(false);

  useEffect(() => {
    const stream = getEventStream(client);
    stream.start();
    return () => stream.stop();
  }, [client]);

  useGlobalShortcuts({
    onSearch: () => {
      // The sidebar's field on a wide screen; the search dialog on a phone.
      const wide = typeof window.matchMedia === "function" ? window.matchMedia("(min-width: 64rem)").matches : true;
      if (wide && searchRef.current) searchRef.current.focus();
      else setSearchOpen(true);
    },
    onHelp: () => setHelpOpen(true),
  });

  const logout = useMutation({
    mutationFn: () => api.post("/auth/logout"),
    onSettled: async () => {
      getEventStream(client).stop();
      client.clear();
      await navigate({ to: "/login" });
    },
    onError: (e) => toast.error("Sign-out did not reach the server", e),
  });

  const moreActive = MOBILE_MORE.some((n) => isActive(path, n));

  return (
    <div className="min-h-dvh lg:grid lg:grid-cols-[15rem_minmax(0,1fr)]">
      <a href="#main" className="sr-only focus:not-sr-only focus:fixed focus:left-2 focus:top-2 focus:z-[70] focus:rounded-md focus:bg-accent focus:px-3 focus:py-2 focus:text-accent-fg">
        Skip to content
      </a>

      {/* Desktop sidebar */}
      <aside className="sticky top-0 z-20 hidden h-dvh flex-col border-r border-line bg-surface lg:flex">
        <div className="flex h-19 items-center px-5">
          <Link to="/" className="rounded-md">
            <Brand className="text-xl" />
          </Link>
        </div>
        <div className="px-3 pb-4">
          <GlobalSearch inputRef={searchRef} />
        </div>
        <nav aria-label="Main" className="flex min-h-0 flex-1 flex-col gap-1 overflow-y-auto px-3 pb-3">
          {(["Overview", "Manage", "Tools"] as const).map((title) => (
            <div key={title} className="mb-3 space-y-0.5">
              <p className="px-3 py-1.5 text-2xs font-semibold uppercase tracking-widest text-faint">{title}</p>
              {[...PRIMARY_NAV, ...MORE_NAV].filter((n) => n.group === title).map((n) => <SideLink key={n.to} n={n} />)}
            </div>
          ))}
        </nav>
        <div className="flex flex-col gap-2 border-t border-line p-3">
          <div className="flex items-center justify-between">
            <ConnectionState />
            <div className="flex items-center">
              <IconButton label="Keyboard shortcuts" onClick={() => setHelpOpen(true)}>
                <span aria-hidden="true" className="text-sm font-semibold">
                  ?
                </span>
              </IconButton>
              <ThemeToggle />
            </div>
          </div>
          <div className="flex items-center justify-between gap-2">
            <span className="min-w-0 truncate text-sm" title={me.data?.user.username}>
              {me.data?.user.username ?? "…"}
            </span>
            <IconButton label="Sign out" onClick={() => logout.mutate()} disabled={logout.isPending}>
              <IconLogout />
            </IconButton>
          </div>
          <Link to="/system" className="text-2xs text-faint hover:text-muted">
            Kura {health.data?.version ?? ""}
          </Link>
        </div>
      </aside>

      {/* Phone and tablet top bar */}
      <header className="sticky top-0 z-30 flex h-12 items-center justify-between border-b border-line bg-surface px-3 lg:hidden">
        <Link to="/" className="rounded-md">
          <Brand />
        </Link>
        <div className="flex items-center gap-1">
          <ConnectionState compact />
          <IconButton label="Search anime" onClick={() => setSearchOpen(true)} aria-haspopup="dialog">
            <IconSearch />
          </IconButton>
          <ThemeToggle />
          <IconButton label="Sign out" onClick={() => logout.mutate()} disabled={logout.isPending}>
            <IconLogout />
          </IconButton>
        </div>
      </header>

      <main id="main" tabIndex={-1} className="min-w-0 px-4 pb-24 pt-5 outline-none sm:px-6 lg:px-8 lg:pb-10 lg:pt-7">
        <div className="mx-auto w-full max-w-[82rem]">
          <Outlet />
        </div>
      </main>

      {/* Phone and tablet bottom navigation: four pages and More. */}
      <nav aria-label="Main" className="fixed inset-x-0 bottom-0 z-30 grid grid-cols-5 border-t border-line bg-surface pb-[env(safe-area-inset-bottom)] lg:hidden">
        {MOBILE_NAV.map((to) => {
          const n = PRIMARY_NAV.find((x) => x.to === to) as NavItem;
          return (
            <Link
              key={n.to}
              to={n.to}
              activeOptions={{ exact: n.exact ?? false }}
              className="relative flex h-14 min-w-0 flex-col items-center justify-center gap-1 text-2xs text-muted"
              activeProps={{ className: "!text-accent font-medium", "aria-current": "page" }}
            >
              <n.icon size={18} />
              <span className="max-w-full truncate px-0.5" aria-hidden={n.short ? true : undefined}>
                {n.short ?? n.label}
              </span>
              {n.short ? <span className="sr-only">{n.label}</span> : null}
              {n.to === "/review" ? (
                <span className="absolute right-[calc(50%-1.5rem)] top-1.5">
                  <ReviewCount />
                </span>
              ) : null}
            </Link>
          );
        })}
        <button
          type="button"
          onClick={() => setMoreOpen(true)}
          aria-haspopup="dialog"
          data-testid="nav-more"
          className={cx("flex h-14 min-w-0 flex-col items-center justify-center gap-1 text-2xs", moreActive ? "font-medium text-accent" : "text-muted")}
        >
          <IconMenu size={18} />
          <span>More</span>
        </button>
      </nav>

      <MoreSheet open={moreOpen} onClose={() => setMoreOpen(false)} />
      <Dialog open={searchOpen} onClose={() => setSearchOpen(false)} size="md" title="Search anime" description="In the library, or every AniDB title to add one.">
        <div className="min-h-64">
          <GlobalSearch autoFocus onDone={() => setSearchOpen(false)} />
        </div>
      </Dialog>
      <ShortcutHelp open={helpOpen} onClose={() => setHelpOpen(false)} />
    </div>
  );
}
