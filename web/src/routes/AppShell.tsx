import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, Outlet, useNavigate } from "@tanstack/react-router";
import { type ComponentType, useEffect } from "react";
import { api } from "../api/client";
import { getEventStream, type StreamState, useEventStream } from "../api/events";
import { dashboardQuery, healthQuery, meQuery } from "../api/queries";
import { cx } from "../lib/format";
import { type ThemeChoice, useTheme } from "../lib/theme";
import { IconActivity, IconCalendar, IconHome, IconLibrary, IconLogout, IconMap, IconMonitor, IconMoon, IconReview, IconSettings, IconSun, IconWanted } from "../ui/icons";
import { IconButton } from "../ui/primitives";
import { toast } from "../ui/Toast";
import { Brand } from "./Auth";

const NAV: { to: "/" | "/library" | "/wanted" | "/calendar" | "/review" | "/mapping" | "/activity" | "/settings"; label: string; short?: string; icon: ComponentType<{ size?: number }>; exact?: boolean }[] = [
  { to: "/", label: "Dashboard", short: "Home", icon: IconHome, exact: true },
  { to: "/library", label: "Library", icon: IconLibrary },
  { to: "/wanted", label: "Wanted", icon: IconWanted },
  { to: "/calendar", label: "Calendar", icon: IconCalendar },
  { to: "/review", label: "Review", icon: IconReview },
  { to: "/mapping", label: "Mapping", icon: IconMap },
  { to: "/activity", label: "Activity", icon: IconActivity },
  { to: "/settings", label: "Settings", icon: IconSettings },
];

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

export function AppShell() {
  const client = useQueryClient();
  const navigate = useNavigate();
  const me = useQuery(meQuery);
  const health = useQuery(healthQuery);

  useEffect(() => {
    const stream = getEventStream(client);
    stream.start();
    return () => stream.stop();
  }, [client]);

  const logout = useMutation({
    mutationFn: () => api.post("/auth/logout"),
    onSettled: async () => {
      getEventStream(client).stop();
      client.clear();
      await navigate({ to: "/login" });
    },
    onError: (e) => toast.error("Sign-out did not reach the server", e),
  });

  return (
    <div className="min-h-dvh lg:grid lg:grid-cols-[13.5rem_minmax(0,1fr)]">
      <a href="#main" className="sr-only focus:not-sr-only focus:fixed focus:left-2 focus:top-2 focus:z-[70] focus:rounded-md focus:bg-accent focus:px-3 focus:py-2 focus:text-accent-fg">
        Skip to content
      </a>

      {/* Desktop sidebar */}
      <aside className="sticky top-0 hidden h-dvh flex-col border-r border-line bg-surface lg:flex">
        <div className="flex h-14 items-center px-4">
          <Link to="/" className="rounded-md">
            <Brand className="text-lg" />
          </Link>
        </div>
        <nav aria-label="Main" className="flex flex-1 flex-col gap-0.5 px-2">
          {NAV.map((n) => (
            <Link
              key={n.to}
              to={n.to}
              activeOptions={{ exact: n.exact ?? false }}
              className="flex h-9 items-center gap-2.5 rounded-md px-2.5 text-sm text-muted transition-colors hover:bg-hover hover:text-fg"
              activeProps={{ className: "bg-raised !text-fg font-medium", "aria-current": "page" }}
            >
              <n.icon />
              <span className="flex-1">{n.label}</span>
              {n.to === "/review" ? <ReviewCount /> : null}
            </Link>
          ))}
        </nav>
        <div className="flex flex-col gap-2 border-t border-line p-3">
          <div className="flex items-center justify-between">
            <ConnectionState />
            <ThemeToggle />
          </div>
          <div className="flex items-center justify-between gap-2">
            <span className="min-w-0 truncate text-sm" title={me.data?.user.username}>
              {me.data?.user.username ?? "…"}
            </span>
            <IconButton label="Sign out" onClick={() => logout.mutate()} disabled={logout.isPending}>
              <IconLogout />
            </IconButton>
          </div>
          <p className="text-2xs text-faint">Kura {health.data?.version ?? ""}</p>
        </div>
      </aside>

      {/* Phone and tablet top bar */}
      <header className="sticky top-0 z-30 flex h-12 items-center justify-between border-b border-line bg-surface px-3 lg:hidden">
        <Link to="/" className="rounded-md">
          <Brand />
        </Link>
        <div className="flex items-center gap-1">
          <ConnectionState compact />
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

      {/* Phone and tablet bottom navigation */}
      <nav aria-label="Main" className="fixed inset-x-0 bottom-0 z-30 grid grid-cols-8 border-t border-line bg-surface pb-[env(safe-area-inset-bottom)] lg:hidden">
        {NAV.map((n) => (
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
        ))}
      </nav>
    </div>
  );
}
