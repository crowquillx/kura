import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { type ReactNode, useState } from "react";
import { API_PREFIX, api } from "../api/client";
import { calendarQuery, qk } from "../api/queries";
import type { ApiKeyCreated, CalendarEntry, CalendarStatus } from "../api/types";
import { addDays, addMonths, longDay, monthGrid, monthName, shortDate, startOfMonth, startOfWeek, todayISO, weekdayShort } from "../lib/dates";
import { cx, num } from "../lib/format";
import type { CalendarSearch, CalendarView } from "../router";
import { CopyButton } from "../ui/CopyButton";
import { Cover } from "../ui/Cover";
import { Dialog } from "../ui/Dialog";
import { IconCalendar, IconChevronLeft, IconChevronRight } from "../ui/icons";
import { Badge, Button, Card, Checkbox, EmptyState, ErrorState, Input, Loading, PageHeader, type Tone } from "../ui/primitives";
import { toast } from "../ui/Toast";

export const STATUS: Record<CalendarStatus, { text: string; tone: Tone; bar: string }> = {
  have: { text: "In the library", tone: "ok", bar: "border-l-ok" },
  missing: { text: "Missing", tone: "warn", bar: "border-l-warn" },
  in_flight: { text: "On its way", tone: "accent", bar: "border-l-accent" },
  upgrade_wanted: { text: "Upgrade wanted", tone: "info", bar: "border-l-info" },
  not_aired: { text: "Not aired yet", tone: "neutral", bar: "border-l-line-strong" },
};

const VIEW_LABEL: Record<CalendarView, string> = { agenda: "Agenda", week: "Week", month: "Month" };
const AGENDA_DAYS = 28;

/** Phones open on the agenda; wider screens on the month. */
function defaultView(): CalendarView {
  return typeof window !== "undefined" && window.matchMedia?.("(max-width: 639px)").matches ? "agenda" : "month";
}

/** The first and last date a view shows around a date. */
export function rangeOf(view: CalendarView, date: string): { start: string; end: string; days: string[] } {
  if (view === "month") {
    const days = monthGrid(date);
    return { start: days[0] as string, end: days[days.length - 1] as string, days };
  }
  const start = view === "week" ? startOfWeek(date) : date;
  const n = view === "week" ? 7 : AGENDA_DAYS;
  const days = Array.from({ length: n }, (_, i) => addDays(start, i));
  return { start, end: days[n - 1] as string, days };
}

function step(view: CalendarView, date: string, dir: 1 | -1): string {
  if (view === "month") return addMonths(date, dir);
  return addDays(view === "week" ? startOfWeek(date) : date, dir * (view === "week" ? 7 : AGENDA_DAYS));
}

function periodLabel(view: CalendarView, date: string, start: string, end: string): string {
  if (view === "month") return monthName(startOfMonth(date));
  return `${shortDate(start)} – ${shortDate(end)}`;
}

/** Where an entry leads: the anime's page, or a search when the library does not hold it. */
function EntryLink({ e, className, children }: { e: CalendarEntry; className?: string; children: ReactNode }) {
  const name = `${e.title}, episode ${e.label}${e.episode_title ? `, ${e.episode_title}` : ""}: ${STATUS[e.status].text}`;
  return e.anime_id !== null ? (
    <Link to="/anime/$id" params={{ id: String(e.anime_id) }} className={className} aria-label={name} title={name}>
      {children}
    </Link>
  ) : (
    <Link to="/search/$aid" params={{ aid: String(e.aid) }} search={{ kind: e.kind, number: e.number }} className={className} aria-label={name} title={name}>
      {children}
    </Link>
  );
}

/** A compact entry for the week and month grids. */
function Chip({ e }: { e: CalendarEntry }) {
  return (
    <li data-testid="calendar-entry" data-status={e.status}>
      <EntryLink e={e} className={cx("block rounded-sm border-l-2 bg-raised px-1.5 py-0.5 text-xs leading-snug hover:bg-hover", STATUS[e.status].bar)}>
        <span className="line-clamp-1 font-medium">{e.title}</span>
        <span className="text-muted tnum">{e.label}</span>
      </EntryLink>
    </li>
  );
}

function Agenda({ days, byDay, today }: { days: string[]; byDay: Map<string, CalendarEntry[]>; today: string }) {
  const shown = days.filter((d) => byDay.has(d));
  if (shown.length === 0)
    return (
      <Card>
        <EmptyState title="No episodes in these four weeks">Only episodes with an air date in the stored metadata appear. Refresh an anime's metadata to fetch its dates.</EmptyState>
      </Card>
    );
  return (
    <ol className="flex flex-col gap-4" aria-label="Episodes by day">
      {shown.map((d) => (
        <li key={d} data-testid="agenda-day" data-date={d}>
          <h2 className={cx("mb-1.5 text-sm font-semibold", d === today && "text-accent")}>
            {longDay(d)}
            {d === today ? <span className="ml-2 font-normal">· today</span> : null}
          </h2>
          <Card>
            <ul className="divide-y divide-line">
              {(byDay.get(d) ?? []).map((e) => (
                <li key={`${e.aid}:${e.kind}:${e.number}`} data-testid="calendar-entry" data-status={e.status}>
                  <EntryLink e={e} className="flex items-center gap-3 px-3 py-2 hover:bg-hover">
                    <span className="w-9 shrink-0">
                      <Cover aid={e.aid} id={e.anime_id ?? e.aid} title={e.title} src={e.poster_url} />
                    </span>
                    <span className="min-w-0 flex-1">
                      <span className="block truncate text-sm font-medium">{e.title}</span>
                      <span className="block truncate text-xs text-muted">
                        Episode <span className="tnum">{e.label}</span>
                        {e.episode_title ? ` · ${e.episode_title}` : ""}
                      </span>
                    </span>
                    <Badge tone={STATUS[e.status].tone}>{STATUS[e.status].text}</Badge>
                  </EntryLink>
                </li>
              ))}
            </ul>
          </Card>
        </li>
      ))}
    </ol>
  );
}

const MONTH_CELL_MAX = 3;

function Grid({ view, days, byDay, today, month }: { view: "week" | "month"; days: string[]; byDay: Map<string, CalendarEntry[]>; today: string; month: string }) {
  const [opened, setOpened] = useState<string | null>(null);
  return (
    <Card className="overflow-hidden">
      <div className="hidden grid-cols-7 border-b border-line text-xs text-faint sm:grid" aria-hidden="true">
        {days.slice(0, 7).map((d) => (
          <div key={d} className="px-2 py-1.5">
            {weekdayShort(d)}
          </div>
        ))}
      </div>
      <ol className={cx("grid grid-cols-1 sm:grid-cols-7", view === "month" && "sm:auto-rows-[minmax(6.5rem,auto)]")} aria-label={view === "week" ? "Days of the week" : "Days of the month"}>
        {days.map((d) => {
          const list = byDay.get(d) ?? [];
          const outside = view === "month" && d.slice(0, 7) !== month.slice(0, 7);
          const all = view === "week" || opened === d;
          // A phone shows only the days with something on them.
          return (
            <li
              key={d}
              data-testid="calendar-day"
              data-date={d}
              className={cx("min-w-0 border-line p-1.5 sm:border-b sm:border-r sm:[&:nth-child(7n)]:border-r-0", list.length === 0 && "max-sm:hidden", outside && "bg-bg/60")}
            >
              <p className={cx("mb-1 text-xs tnum", d === today ? "font-semibold text-accent" : outside ? "text-faint" : "text-muted")}>
                <span className="sm:hidden">{longDay(d)}</span>
                <span className="max-sm:hidden" aria-label={longDay(d)}>
                  {Number(d.slice(8))}
                </span>
                {d === today ? <span className="ml-1">· today</span> : null}
              </p>
              {list.length > 0 ? (
                <ul className="flex flex-col gap-1">
                  {(all ? list : list.slice(0, MONTH_CELL_MAX)).map((e) => (
                    <Chip key={`${e.aid}:${e.kind}:${e.number}`} e={e} />
                  ))}
                </ul>
              ) : null}
              {!all && list.length > MONTH_CELL_MAX ? (
                <button type="button" className="mt-1 text-xs text-accent underline underline-offset-2" onClick={() => setOpened(d)}>
                  {num(list.length - MONTH_CELL_MAX)} more
                </button>
              ) : null}
            </li>
          );
        })}
      </ol>
    </Card>
  );
}

/**
 * Subscribe: makes a key limited to read:calendar and shows the iCal
 * address with it once. Any other key is refused in an address.
 */
function Subscribe({ monitoredOnly, onClose }: { monitoredOnly: boolean; onClose: () => void }) {
  const client = useQueryClient();
  const [only, setOnly] = useState(monitoredOnly);
  const create = useMutation({
    mutationFn: () => api.post<ApiKeyCreated>("/auth/api-keys", { body: { name: "Calendar", scopes: ["read:calendar"] } }),
    onSuccess: () => void client.invalidateQueries({ queryKey: qk.apiKeys }),
    onError: (e) => toast.error("The calendar key was not created", e),
  });
  const address = create.data
    ? `${window.location.origin}${API_PREFIX}/calendar.ics?api_key=${encodeURIComponent(create.data.key)}${only ? "&monitored_only=true" : ""}`
    : null;
  return (
    <Dialog
      open
      onClose={onClose}
      size="md"
      title="Subscribe in a calendar application"
      description="A calendar application reads an address. Kura makes a key that can read the calendar and nothing else, and puts it in the address. Anyone with the address can read your calendar; revoke the key under Settings → API keys to stop it."
      footer={
        <Button variant={address ? "primary" : "ghost"} onClick={onClose}>
          {address ? "Done" : "Cancel"}
        </Button>
      }
    >
      <div className="flex flex-col gap-3">
        <Checkbox label="Only monitored anime" checked={only} onChange={(e) => setOnly(e.target.checked)} />
        {address ? (
          <div className="flex flex-col gap-2" data-testid="calendar-address">
            <p className="text-sm">Copy the address now; the key in it is not shown again.</p>
            <div className="flex flex-wrap gap-2">
              <Input readOnly value={address} aria-label="Calendar address" className="min-w-0 flex-1 font-mono text-xs" onFocus={(e) => e.currentTarget.select()} />
              <CopyButton text={address} />
            </div>
            <p className="text-xs text-muted">It covers 30 days back and 120 ahead, as all-day events, and most applications read it again every few hours.</p>
          </div>
        ) : (
          <div>
            <Button variant="primary" busy={create.isPending} onClick={() => create.mutate()}>
              Create a calendar key
            </Button>
          </div>
        )}
      </div>
    </Dialog>
  );
}

/** The calendar itself, driven by its search parameters. */
export function CalendarBody({ search, onSearch }: { search: CalendarSearch; onSearch: (s: CalendarSearch) => void }) {
  const today = todayISO();
  const view = search.view ?? defaultView();
  const date = search.date ?? today;
  const monitoredOnly = search.monitored === true;
  const [subscribing, setSubscribing] = useState(false);
  const { start, end, days } = rangeOf(view, date);
  const q = useQuery(calendarQuery(start, end, monitoredOnly));
  const byDay = new Map<string, CalendarEntry[]>();
  for (const e of q.data?.items ?? []) byDay.set(e.air_date, [...(byDay.get(e.air_date) ?? []), e]);
  const go = (patch: Partial<CalendarSearch>) => onSearch({ ...search, ...patch });
  const counts = new Map<CalendarStatus, number>();
  for (const e of q.data?.items ?? []) counts.set(e.status, (counts.get(e.status) ?? 0) + 1);

  return (
    <>
      <PageHeader
        title="Calendar"
        description="Episodes of the library's and the monitored anime by air date, from the stored metadata, with what the library has of each. Times of day are not known."
        actions={
          <Button onClick={() => setSubscribing(true)} icon={<IconCalendar />}>
            Subscribe
          </Button>
        }
      />
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <div className="flex rounded-md border border-line p-0.5" role="group" aria-label="View">
          {(Object.keys(VIEW_LABEL) as CalendarView[]).map((v) => (
            <button
              key={v}
              type="button"
              aria-pressed={view === v}
              onClick={() => go({ view: v })}
              className={cx("h-7 rounded-sm px-2.5 text-sm", view === v ? "bg-raised text-fg font-medium" : "text-muted hover:text-fg")}
            >
              {VIEW_LABEL[v]}
            </button>
          ))}
        </div>
        <div className="flex items-center gap-1">
          <Button size="sm" variant="ghost" aria-label="Earlier" onClick={() => go({ date: step(view, date, -1) })}>
            <IconChevronLeft />
          </Button>
          <Button size="sm" variant="ghost" onClick={() => go({ date: undefined })} disabled={search.date === undefined}>
            Today
          </Button>
          <Button size="sm" variant="ghost" aria-label="Later" onClick={() => go({ date: step(view, date, 1) })}>
            <IconChevronRight />
          </Button>
        </div>
        <h2 className="text-sm font-semibold" aria-live="polite" data-testid="calendar-period">
          {periodLabel(view, date, start, end)}
        </h2>
        <Checkbox className="ml-auto" label="Only monitored anime" checked={monitoredOnly} onChange={(e) => go({ monitored: e.target.checked ? true : undefined })} />
      </div>
      {q.data && q.data.total > 0 ? (
        <p className="mb-3 flex flex-wrap gap-1.5" data-testid="calendar-counts">
          {(Object.keys(STATUS) as CalendarStatus[])
            .filter((s) => counts.has(s))
            .map((s) => (
              <Badge key={s} tone={STATUS[s].tone}>
                {num(counts.get(s) ?? 0)} {STATUS[s].text.toLowerCase()}
              </Badge>
            ))}
        </p>
      ) : null}
      {q.isPending ? (
        <Loading />
      ) : q.isError ? (
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      ) : view === "agenda" ? (
        <Agenda days={days} byDay={byDay} today={today} />
      ) : (
        <>
          <Grid view={view} days={days} byDay={byDay} today={today} month={date} />
          {q.data.total === 0 ? <p className="mt-3 text-sm text-muted">No episode has an air date in this period. Only dates in the stored metadata appear.</p> : null}
        </>
      )}
      {subscribing ? <Subscribe monitoredOnly={monitoredOnly} onClose={() => setSubscribing(false)} /> : null}
    </>
  );
}

const route = getRouteApi("/app/calendar");

export function CalendarPage() {
  const search = route.useSearch();
  const navigate = route.useNavigate();
  return <CalendarBody search={search} onSearch={(s) => void navigate({ search: s })} />;
}
