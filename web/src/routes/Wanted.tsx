import { useQueries, useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { monitorsQuery, profilesQuery, wantedQuery } from "../api/queries";
import type { Monitor } from "../api/types";
import { useAnimeByAids } from "../features/library";
import { MODE, MonitorForm, useCreateDefaultProfile, useMonitorSearch, WantedChips } from "../features/monitor";
import { num, relative } from "../lib/format";
import { Dialog } from "../ui/Dialog";
import { IconPlus, IconSearch } from "../ui/icons";
import { Badge, Button, buttonClass, Card, EmptyState, ErrorState, Field, Input, Loading, PageHeader, Select } from "../ui/primitives";

type Show = "all" | "missing" | "upgrade" | "in_flight";

function AddMonitor({ onClose }: { onClose: () => void }) {
  const profiles = useQuery(profilesQuery);
  const createDefault = useCreateDefaultProfile();
  const [aid, setAid] = useState("");
  const valid = /^[1-9]\d*$/.test(aid);
  const list = profiles.data?.items ?? [];
  return (
    <Dialog open onClose={onClose} title="Monitor an anime" description="For an anime that is not in the library yet. One that is has its monitor on its own page.">
      <div className="flex flex-col gap-3">
        <Field label="AniDB anime ID" hint="The number in the anime's AniDB address. It must be in the loaded datasets.">
          {(a) => <Input {...a} value={aid} onChange={(e) => setAid(e.target.value.trim())} inputMode="numeric" className="max-w-40 tnum" data-autofocus="" />}
        </Field>
        {profiles.isPending ? (
          <Loading />
        ) : list.length === 0 ? (
          <div className="flex flex-wrap items-center gap-3 rounded-md border border-warn/30 bg-warn-soft p-3 text-sm">
            <p className="min-w-0 flex-1 basis-60">A monitor needs a quality profile, and none exists yet.</p>
            <Button busy={createDefault.isPending} onClick={() => createDefault.mutate()}>
              Create the default profile
            </Button>
          </div>
        ) : valid ? (
          <MonitorForm key={aid} aid={Number(aid)} profiles={list} onSaved={onClose} />
        ) : (
          <p className="text-sm text-muted">Enter the AniDB ID to choose what to monitor.</p>
        )}
      </div>
    </Dialog>
  );
}

/** Wanted: every episode a monitor is looking for, across all monitored anime. */
export function WantedPage() {
  const monitors = useQuery(monitorsQuery);
  const search = useMonitorSearch();
  const [show, setShow] = useState<Show>("all");
  const [adding, setAdding] = useState(false);
  const list: Monitor[] = monitors.data?.items ?? [];
  const library = useAnimeByAids(list.map((m) => m.aid));
  const wanted = useQueries({ queries: list.map((m) => wantedQuery(m.id)) });

  const header = (
    <PageHeader
      title="Wanted"
      description="The episodes Kura is looking for, by monitored anime, in AniDB numbering. A monitor is searched on a schedule; “Search now” does it at once."
      actions={
        <>
          <Button variant="ghost" onClick={() => setAdding(true)}>
            By AniDB ID
          </Button>
          <Link to="/add" className={buttonClass("primary")} data-testid="wanted-add">
            <IconPlus size={14} /> Add anime
          </Link>
        </>
      }
    />
  );
  const dialog = adding ? <AddMonitor onClose={() => setAdding(false)} /> : null;

  if (monitors.isPending)
    return (
      <>
        {header}
        <Loading />
      </>
    );
  if (monitors.isError)
    return (
      <>
        {header}
        <ErrorState error={monitors.error} retry={() => void monitors.refetch()} />
      </>
    );
  if (list.length === 0)
    return (
      <>
        {header}
        <Card data-testid="wanted-empty">
          <EmptyState
            title="Nothing is monitored"
            action={
              <Link to="/library" className={buttonClass("secondary")}>
                Open the library
              </Link>
            }
          >
            Use “Add anime” to find one by title, or open an anime in the library and start monitoring it. Its wanted episodes then appear here.
          </EmptyState>
        </Card>
        {dialog}
      </>
    );

  const totals = { total: 0, missing: 0, upgrades: 0, in_flight: 0 };
  for (const w of wanted) {
    if (!w.data) continue;
    totals.total += w.data.total;
    totals.missing += w.data.missing;
    totals.upgrades += w.data.upgrades;
    totals.in_flight += w.data.in_flight;
  }
  const loading = wanted.some((w) => w.isPending);

  return (
    <>
      {header}
      <div className="mb-3 flex flex-wrap items-center gap-3">
        <Select aria-label="Show wanted episodes" className="w-auto" value={show} onChange={(e) => setShow(e.target.value as Show)}>
          <option value="all">All wanted</option>
          <option value="missing">Missing</option>
          <option value="upgrade">Upgrades</option>
          <option value="in_flight">On their way</option>
        </Select>
        <p className="flex flex-wrap items-center gap-2 text-sm text-muted" data-testid="wanted-totals">
          <span className="tnum">
            <strong className="font-semibold text-fg" data-testid="wanted-total">
              {loading ? "…" : num(totals.total)}
            </strong>{" "}
            wanted in {num(list.length)} monitored anime
          </span>
          {totals.missing > 0 ? <Badge tone="warn">{num(totals.missing)} missing</Badge> : null}
          {totals.upgrades > 0 ? <Badge tone="info">{num(totals.upgrades)} to upgrade</Badge> : null}
          {totals.in_flight > 0 ? <Badge tone="accent">{num(totals.in_flight)} on their way</Badge> : null}
        </p>
      </div>
      <ul className="flex flex-col gap-3" data-testid="wanted-monitors">
        {list.map((m, i) => {
          const w = wanted[i];
          const anime = library.get(m.aid);
          const items = (w?.data?.items ?? []).filter((x) => (show === "all" ? true : show === "in_flight" ? x.in_flight : x.reason === show && !x.in_flight));
          const title = m.title || anime?.title || `AniDB ${m.aid}`;
          return (
            <li key={m.id} data-testid="wanted-monitor" data-aid={m.aid}>
              <Card>
                <div className="flex flex-wrap items-center gap-x-3 gap-y-2 border-b border-line px-4 py-3">
                  <div className="min-w-0 flex-1 basis-64">
                    <p className="flex flex-wrap items-center gap-2">
                      {anime ? (
                        <Link to="/anime/$id" params={{ id: String(anime.id) }} className="font-semibold underline decoration-line-strong underline-offset-2 hover:decoration-fg">
                          {title}
                        </Link>
                      ) : (
                        <span className="font-semibold">{title}</span>
                      )}
                      <Badge>{MODE[m.mode]?.name ?? m.mode}</Badge>
                      {!m.enabled ? <Badge tone="warn">disabled</Badge> : null}
                      {!anime ? <Badge title="No file of this anime is in the library yet">not in the library</Badge> : null}
                    </p>
                    <p className="mt-0.5 text-xs text-faint">
                      AniDB <span className="tnum">{m.aid}</span> · {m.last_search_at ? `searched ${relative(m.last_search_at)}` : "not searched yet"}
                      {w?.data ? <> · <span className="tnum">{num(w.data.episodes_in_library)}</span> episodes in the library</> : null}
                    </p>
                  </div>
                  <div className="flex flex-wrap gap-2">
                    <Link to="/search/$aid" params={{ aid: String(m.aid) }} className={buttonClass("secondary", "sm")}>
                      <IconSearch size={14} /> Interactive search
                    </Link>
                    <Button size="sm" variant="primary" disabled={!m.enabled} busy={search.isPending && search.variables === m.id} onClick={() => search.mutate(m.id)} aria-label={`Search now for ${title}`}>
                      Search now
                    </Button>
                  </div>
                </div>
                {!w || w.isPending ? (
                  <Loading label="Working out what is wanted" />
                ) : w.isError ? (
                  <div className="p-4">
                    <ErrorState error={w.error} retry={() => void w.refetch()} title="The wanted episodes could not be worked out" />
                  </div>
                ) : items.length === 0 ? (
                  <p className="px-4 py-3 text-sm text-muted">{w.data.total === 0 ? "Nothing is wanted under this mode." : "No wanted episode matches this filter."}</p>
                ) : (
                  <div className="px-4 py-3">
                    <WantedChips items={items} aid={m.aid} title={title} />
                  </div>
                )}
              </Card>
            </li>
          );
        })}
      </ul>
      {dialog}
    </>
  );
}
