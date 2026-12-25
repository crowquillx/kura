import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { type FormEvent, useState } from "react";
import { api, ApiError } from "../api/client";
import { monitorsQuery, profileDefaultQuery, profilesQuery, qk, wantedQuery } from "../api/queries";
import type { Enqueued, EpisodeKind, EpisodeRef, Monitor, MonitorMode, QualityProfile, Wanted, WantedItem } from "../api/types";
import { MONITOR_MODES } from "../api/types";
import { episodeText, KIND_ORDER, num, relative } from "../lib/format";
import { Dialog } from "../ui/Dialog";
import { IconSearch, IconTrash } from "../ui/icons";
import { Badge, Button, Checkbox, ErrorState, Field, Input, Loading, Select } from "../ui/primitives";
import { toast } from "../ui/Toast";

export const MODE: Record<MonitorMode, { name: string; hint: string }> = {
  all: { name: "All episodes", hint: "Every regular and special episode, and better releases of what the library has." },
  future: { name: "Future episodes", hint: "Only episodes numbered above what existed when the monitor was made." },
  missing: { name: "Missing episodes", hint: "Regular episodes the library lacks. No upgrades." },
  existing_upgrades: { name: "Upgrades only", hint: "Only better releases of what the library has." },
  selected: { name: "Selected episodes", hint: "The episodes listed below." },
  specials: { name: "Specials", hint: "Special episodes only." },
  none: { name: "Nothing", hint: "The monitor exists and wants nothing." },
};

/** "1-3, 5, S1" → episode references of one anime; null when a part is not understood. */
export function parseEpisodes(text: string, aid: number): EpisodeRef[] | null {
  const out: EpisodeRef[] = [];
  const kinds: readonly string[] = KIND_ORDER;
  for (const part of text.split(/[,\s]+/).filter(Boolean)) {
    const m = /^([A-Za-z])?(\d+)(?:[-–]([A-Za-z])?(\d+))?$/.exec(part);
    if (!m) return null;
    const kind = (m[1] ?? "R").toUpperCase();
    const endKind = (m[3] ?? kind).toUpperCase();
    const from = Number(m[2]);
    const to = m[4] === undefined ? from : Number(m[4]);
    if (!kinds.includes(kind) || endKind !== kind || from < 1 || to < from || to - from > 2000) return null;
    for (let n = from; n <= to; n++) out.push({ aid, kind: kind as EpisodeKind, number: n });
  }
  return out;
}

export function useMonitorSearch() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.post<Enqueued>("/monitors/{id}/search", { params: { id } }),
    onSuccess: (r) => {
      toast.ok(r.created ? "Search queued" : "A search for this anime is already queued", `Job ${r.job_id}`);
      void client.invalidateQueries({ queryKey: qk.jobs });
    },
    onError: (e) => toast.error("The search could not be queued", e),
  });
}

/** Creates the server's default profile under the name "Default", for a first monitor. */
export function useCreateDefaultProfile() {
  const client = useQueryClient();
  const def = useQuery(profileDefaultQuery);
  return useMutation({
    mutationFn: async () => {
      const d = def.data ?? (await client.fetchQuery(profileDefaultQuery));
      return api.post<QualityProfile>("/quality-profiles", { body: { name: "Default", document: d.document } });
    },
    onSuccess: (p) => {
      toast.ok("Profile created", p.name);
      void client.invalidateQueries({ queryKey: qk.profiles });
    },
    onError: (e) => toast.error("The profile was not created", e),
  });
}

export interface MonitorFormProps {
  aid: number;
  /** Present when the anime is monitored already. */
  monitor?: Monitor | undefined;
  profiles: QualityProfile[];
  onSaved?: (m: Monitor) => void;
}

/** Mode and profile of one anime's monitor. Creates it, or changes it. */
export function MonitorForm({ aid, monitor, profiles, onSaved }: MonitorFormProps) {
  const client = useQueryClient();
  const [mode, setMode] = useState<MonitorMode>(monitor?.mode ?? "all");
  const [profileId, setProfileId] = useState<number>(monitor?.profile_id ?? profiles[0]?.id ?? 0);
  const [enabled, setEnabled] = useState(monitor?.enabled ?? true);
  const [episodes, setEpisodes] = useState(() => episodeText(monitor?.episodes ?? []).replace(/–/g, "-"));
  const selected = mode === "selected" ? parseEpisodes(episodes, aid) : [];
  const dirty = !monitor || mode !== monitor.mode || profileId !== monitor.profile_id || enabled !== monitor.enabled || (mode === "selected" && JSON.stringify(selected) !== JSON.stringify(monitor.episodes ?? []));

  const save = useMutation({
    mutationFn: () => {
      const body = { mode, profile_id: profileId, enabled, ...(mode === "selected" ? { episodes: selected ?? [] } : {}) };
      return monitor ? api.patch<Monitor>("/monitors/{id}", { params: { id: monitor.id }, body }) : api.post<Monitor>("/monitors", { body: { aid, ...body } });
    },
    onSuccess: (m) => {
      toast.ok(monitor ? "Monitor saved" : "Monitoring started", m.title || `AniDB ${m.aid}`);
      onSaved?.(m);
      return client.invalidateQueries({ queryKey: qk.monitors });
    },
  });
  const fields = save.error instanceof ApiError ? save.error.fields : {};
  // The form has no field for the anime itself: a problem with it is shown as a whole.
  const known = ["mode", "profile_id", "episodes"];
  const other = save.error && !Object.keys(fields).some((f) => known.includes(f)) ? save.error : null;

  function submit(e: FormEvent) {
    e.preventDefault();
    if (selected !== null) save.mutate();
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-3" aria-label={monitor ? "Monitor" : "Start monitoring"} data-testid="monitor-form" inert={save.isPending}>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Monitor" hint={MODE[mode].hint} error={fields.mode}>
          {(a) => (
            <Select {...a} value={mode} onChange={(e) => setMode(e.target.value as MonitorMode)}>
              {MONITOR_MODES.map((m) => (
                <option key={m} value={m}>
                  {MODE[m].name}
                </option>
              ))}
            </Select>
          )}
        </Field>
        <Field label="Quality profile" hint="The rules a release is judged by." error={fields.profile_id}>
          {(a) => (
            <Select {...a} value={profileId} onChange={(e) => setProfileId(Number(e.target.value))}>
              {profiles.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </Select>
          )}
        </Field>
      </div>
      {mode === "selected" ? (
        <Field label="Episodes" hint="AniDB numbers: 1-3, 5, S1. A letter names the kind (S special, C credit, T trailer, P parody, O other)." error={selected === null ? "Not understood. Write numbers and ranges such as 1-3, 5, S1." : fields.episodes}>
          {(a) => <Input {...a} value={episodes} onChange={(e) => setEpisodes(e.target.value)} className="font-mono" />}
        </Field>
      ) : null}
      {monitor ? <Checkbox label="Enabled" hint="A disabled monitor is not searched and takes nothing from RSS." checked={enabled} onChange={(e) => setEnabled(e.target.checked)} /> : null}
      {other ? <ErrorState error={other} title={other instanceof ApiError && other.code === "already_monitored" ? "This anime is monitored already" : "The monitor was not saved"} /> : null}
      <div>
        <Button type="submit" variant={monitor ? "secondary" : "primary"} busy={save.isPending} disabled={!dirty || profileId === 0 || selected === null}>
          {monitor ? "Save monitor" : "Start monitoring"}
        </Button>
      </div>
    </form>
  );
}

const CHIPS = 30;

/**
 * Wanted episodes as chips, each a link to the interactive search for that
 * episode. A long-running show can want hundreds: the first few are shown,
 * with the whole set as ranges above them and the rest behind a button.
 */
export function WantedChips({ items, aid, title }: { items: WantedItem[]; aid: number; title: string }) {
  const [all, setAll] = useState(false);
  const shown = all ? items : items.slice(0, CHIPS);
  const groups: [string, WantedItem[]][] = [
    ["missing", items.filter((w) => !w.in_flight && w.reason === "missing")],
    ["to upgrade", items.filter((w) => !w.in_flight && w.reason === "upgrade")],
    ["on their way", items.filter((w) => w.in_flight)],
  ];
  return (
    <div className="flex flex-col gap-2">
      {items.length > CHIPS ? (
        <p className="text-sm text-muted" data-testid="wanted-ranges">
          {groups
            .filter(([, list]) => list.length > 0)
            .map(([name, list], i) => (
              <span key={name}>
                {i > 0 ? " · " : ""}
                <span className="tnum text-fg">{episodeText(list)}</span> {name}
              </span>
            ))}
        </p>
      ) : null}
      <ul className="flex flex-wrap gap-1.5" aria-label={`Wanted episodes of ${title}`}>
        {shown.map((w) => (
          <li key={`${w.kind}:${w.number}`} data-testid="wanted-episode" data-reason={w.reason}>
            {w.in_flight ? (
              <Badge tone="accent">{w.label} · on its way</Badge>
            ) : (
              <Link to="/search/$aid" params={{ aid: String(aid) }} search={{ kind: w.kind, number: w.number }} className="rounded-sm" title={w.air_date ? `Aired ${w.air_date}. Search for this episode` : "Search for this episode"} aria-label={`Search for episode ${w.label} of ${title}`}>
                <Badge tone={w.reason === "upgrade" ? "info" : "warn"}>
                  {w.label} · {w.reason === "upgrade" ? "upgrade" : "missing"}
                </Badge>
              </Link>
            )}
          </li>
        ))}
      </ul>
      {items.length > CHIPS ? (
        <div>
          <Button size="sm" variant="ghost" aria-expanded={all} onClick={() => setAll(!all)}>
            {all ? `Show the first ${CHIPS}` : `Show all ${num(items.length)}`}
          </Button>
        </div>
      ) : null}
    </div>
  );
}

/** The wanted episodes of one monitor: the counts, then the episodes. */
export function WantedSummary({ wanted, title }: { wanted: Wanted; title: string }) {
  if (wanted.total === 0) return <p className="text-sm text-muted">Nothing is wanted: under this mode the library has everything, at or above the cutoff.</p>;
  return (
    <div className="flex flex-col gap-2" data-testid="wanted-list">
      <p className="flex flex-wrap items-center gap-2 text-sm">
        <span className="font-medium tnum">{num(wanted.total)} wanted</span>
        {wanted.missing > 0 ? <Badge tone="warn">{num(wanted.missing)} missing</Badge> : null}
        {wanted.upgrades > 0 ? <Badge tone="info">{num(wanted.upgrades)} to upgrade</Badge> : null}
        {wanted.in_flight > 0 ? <Badge tone="accent">{num(wanted.in_flight)} on their way</Badge> : null}
        <span className="text-xs text-faint tnum">{num(wanted.episodes_in_library)} episodes in the library</span>
      </p>
      <WantedChips items={wanted.items} aid={wanted.aid} title={title} />
    </div>
  );
}

export interface MonitorControlProps {
  aid: number;
  title: string;
  /** Opens the interactive search for the whole anime. */
  onSearch: () => void;
}

/** The monitor of one anime on its detail page: mode, profile, wanted episodes, search. */
export function MonitorControl({ aid, title, onSearch }: MonitorControlProps) {
  const client = useQueryClient();
  const monitors = useQuery(monitorsQuery);
  const profiles = useQuery(profilesQuery);
  const monitor = monitors.data?.items.find((m) => m.aid === aid);
  const wanted = useQuery({ ...wantedQuery(monitor?.id ?? 0), enabled: monitor !== undefined });
  const search = useMonitorSearch();
  const createDefault = useCreateDefaultProfile();
  const [removing, setRemoving] = useState(false);
  const remove = useMutation({
    mutationFn: (id: number) => api.delete("/monitors/{id}", { params: { id } }),
    onSuccess: () => {
      toast.ok("Monitoring stopped", title);
      setRemoving(false);
      void client.invalidateQueries({ queryKey: qk.monitors });
    },
    onError: (e) => toast.error("The monitor was not removed", e),
  });

  if (monitors.isPending || profiles.isPending) return <Loading label="Loading the monitor" />;
  if (monitors.isError) return <ErrorState error={monitors.error} retry={() => void monitors.refetch()} />;
  if (profiles.isError) return <ErrorState error={profiles.error} retry={() => void profiles.refetch()} />;
  const list = profiles.data.items;
  const last = monitor?.last_search;

  return (
    <div className="flex flex-col gap-4" data-testid="monitor-control">
      <div className="flex flex-wrap items-center gap-2">
        {monitor ? <Badge tone={monitor.enabled ? "ok" : "neutral"}>{monitor.enabled ? "monitored" : "monitor disabled"}</Badge> : <Badge>not monitored</Badge>}
        <span className="min-w-0 flex-1 basis-60 text-sm text-muted">
          {monitor ? <>Kura looks for the wanted episodes on a schedule and in each RSS sync.</> : <>A monitor makes Kura look for this anime's episodes by itself.</>}
        </span>
        <Button icon={<IconSearch size={14} />} onClick={() => onSearch()} disabled={list.length === 0}>
          Interactive search
        </Button>
      </div>
      {list.length === 0 ? (
        <div className="flex flex-wrap items-center gap-3 rounded-md border border-warn/30 bg-warn-soft p-3 text-sm">
          <p className="min-w-0 flex-1 basis-60">A monitor and a search need a quality profile, and none exists yet.</p>
          <Button busy={createDefault.isPending} onClick={() => createDefault.mutate()}>
            Create the default profile
          </Button>
          <Link to="/settings/$section" params={{ section: "quality" }} search={{ profile: "new" }} className="text-accent underline underline-offset-2">
            Write one
          </Link>
        </div>
      ) : (
        <MonitorForm key={monitor ? `${monitor.id}:${monitor.updated_at}` : "new"} aid={aid} monitor={monitor} profiles={list} />
      )}
      {monitor ? (
        <>
          <div className="flex flex-col gap-2 border-t border-line pt-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h3 className="text-sm font-semibold">Wanted episodes</h3>
              <div className="flex flex-wrap gap-2">
                <Button size="sm" busy={search.isPending} disabled={!monitor.enabled} onClick={() => search.mutate(monitor.id)}>
                  Search now
                </Button>
                <Button size="sm" variant="danger" icon={<IconTrash size={14} />} onClick={() => setRemoving(true)}>
                  Stop monitoring
                </Button>
              </div>
            </div>
            {wanted.isPending ? (
              <Loading label="Working out what is wanted" />
            ) : wanted.isError ? (
              <ErrorState error={wanted.error} retry={() => void wanted.refetch()} title="The wanted episodes could not be worked out" />
            ) : (
              <WantedSummary wanted={wanted.data} title={title} />
            )}
            <p className="text-xs text-faint">
              {monitor.last_search_at ? (
                <>
                  Last search {relative(monitor.last_search_at)}
                  {last?.skipped ? <>: skipped, {last.skipped}</> : last && last.candidates !== undefined ? <>: {num(last.candidates)} releases found, {num(last.accepted)} accepted, {num(last.grabbed?.length ?? 0)} grabbed</> : null}
                  {last?.failures && last.failures.length > 0 ? <span className="text-warn"> · {last.failures.length} indexer {last.failures.length === 1 ? "failure" : "failures"}</span> : null}
                </>
              ) : (
                "Not searched yet."
              )}
            </p>
          </div>
          <Dialog
            open={removing}
            onClose={() => setRemoving(false)}
            size="sm"
            title={`Stop monitoring ${title}?`}
            description="Kura stops looking for its episodes. Files in the library and acquisitions under way are not touched."
            footer={
              <>
                <Button variant="ghost" onClick={() => setRemoving(false)}>
                  Cancel
                </Button>
                <Button variant="danger" busy={remove.isPending} onClick={() => remove.mutate(monitor.id)}>
                  Stop monitoring
                </Button>
              </>
            }
          >
            <p className="text-sm text-muted">The monitor can be created again at any time.</p>
          </Dialog>
        </>
      ) : null}
    </div>
  );
}
