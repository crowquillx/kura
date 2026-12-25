import { useQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { useState } from "react";
import { animeListQuery, backendsQuery, datasetsQuery, indexersQuery, jobQuery, mediaServerQuery, monitorsQuery, presentationsQuery, profilesQuery, storageRootsQuery } from "../api/queries";
import type { Backend, BackendTest, Indexer, IndexerTest, RootTest, StorageRoot } from "../api/types";
import { BackendForm, backendKindName, BackendTestResult, UNCACHED_SENTENCE, useBackendTest } from "../features/backends";
import { DatasetStatus } from "../features/datasets";
import { IndexerForm, IndexerTestResult, useIndexerTest } from "../features/indexers";
import { MediaServerSettings } from "../features/mediaServer";
import { MODE, MonitorForm, useCreateDefaultProfile } from "../features/monitor";
import { PresentationForm } from "../features/presentations";
import { ProbeResult, RootForm, useRootScan, useRootTest } from "../features/storage";
import { cx, relative } from "../lib/format";
import { LIBRARY_ONLY_PREF, readPref, writePref } from "../lib/prefs";
import { WELCOME_STEPS, type WelcomeStep } from "../router";
import { IconCheck, IconPlay } from "../ui/icons";
import { Badge, Button, buttonClass, Card, ErrorState, Field, Loading, Select, StateBadge } from "../ui/primitives";

const route = getRouteApi("/app/welcome");

const TITLES: Record<WelcomeStep, string> = {
  datasets: "Mapping datasets",
  storage: "Storage roots",
  presentation: "Presentation",
  "media-server": "Media server",
  scan: "First scan",
  indexer: "Indexer",
  backend: "Download backend",
  monitor: "First monitor",
};

/**
 * What each step is for. `required`: Kura does nothing useful without it.
 * `downloads`: needed for Kura to find and download new episodes by itself,
 * and only for that. `optional`: a convenience.
 */
export const STEP_KIND: Record<WelcomeStep, "required" | "downloads" | "optional"> = {
  datasets: "required",
  storage: "required",
  indexer: "downloads",
  backend: "downloads",
  presentation: "required",
  scan: "required",
  monitor: "downloads",
  "media-server": "optional",
};

const KIND_BADGE = {
  required: { text: "required", tone: "accent" },
  downloads: { text: "for automatic downloads", tone: "info" },
  optional: { text: "optional", tone: "neutral" },
} as const;

/** The steps a setup goes through: a library-only setup leaves out what only downloads need. */
export function stepsFor(libraryOnly: boolean): WelcomeStep[] {
  return WELCOME_STEPS.filter((s) => !(libraryOnly && STEP_KIND[s] === "downloads"));
}

/**
 * What is done is read from the server on every visit: a dataset is loaded,
 * a root exists, and so on. Nothing about the wizard is kept in the browser,
 * so it can be left and resumed from any device.
 */
function useProgress() {
  const datasets = useQuery(datasetsQuery);
  const roots = useQuery(storageRootsQuery);
  const presentations = useQuery(presentationsQuery);
  const media = useQuery(mediaServerQuery);
  const indexers = useQuery(indexersQuery);
  const backends = useQuery(backendsQuery);
  const monitors = useQuery(monitorsQuery);
  const list = roots.data?.items ?? [];
  const done: Record<WelcomeStep, boolean> = {
    datasets: datasets.data?.state.loaded ?? false,
    storage: list.some((r) => r.kind === "library") && list.some((r) => r.kind === "mount"),
    presentation: (presentations.data?.total ?? 0) > 0,
    "media-server": media.data?.enabled ?? false,
    scan: list.some((r) => r.kind === "library" && r.last_scan_at !== null),
    indexer: (indexers.data?.total ?? 0) > 0,
    backend: (backends.data?.total ?? 0) > 0,
    monitor: (monitors.data?.total ?? 0) > 0,
  };
  const loaded = datasets.isSuccess && roots.isSuccess && presentations.isSuccess && media.isSuccess && indexers.isSuccess && backends.isSuccess && monitors.isSuccess;
  return { done, loaded, roots: list };
}

function RootRow({ root }: { root: StorageRoot }) {
  const test = useRootTest();
  const [result, setResult] = useState<RootTest | null>(null);
  return (
    <li className="rounded-md border border-line p-3">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-medium">{root.name}</span>
        <Badge tone={root.kind === "mount" ? "info" : "accent"}>{root.kind}</Badge>
        <span className="min-w-0 flex-1 font-mono text-xs text-muted wrap-anywhere">{root.path}</span>
        <Button size="sm" busy={test.isPending} onClick={() => test.mutate(root.id, { onSuccess: setResult })}>
          Test connection
        </Button>
      </div>
      {result ? (
        <div className="mt-3">
          <ProbeResult result={result} />
        </div>
      ) : null}
    </li>
  );
}

function StorageStep({ roots }: { roots: StorageRoot[] }) {
  const hasLibrary = roots.some((r) => r.kind === "library");
  const hasMount = roots.some((r) => r.kind === "mount");
  const [adding, setAdding] = useState(false);
  const test = useRootTest();
  const [fresh, setFresh] = useState<RootTest | null>(null);
  const showForm = adding || roots.length === 0;
  return (
    <div className="flex flex-col gap-4">
      <p className="text-sm text-muted">
        Kura needs two roots: the <strong className="text-fg">library</strong> that holds your links, and the{" "}
        <strong className="text-fg">mount</strong> the links point into. Each is tested with metadata calls only.
      </p>
      {roots.length > 0 ? (
        <ul className="flex flex-col gap-2">
          {roots.map((r) => (
            <RootRow key={r.id} root={r} />
          ))}
        </ul>
      ) : null}
      {fresh ? <ProbeResult result={fresh} /> : null}
      {showForm ? (
        <div className="rounded-md border border-line p-3">
          <RootForm
            key={roots.length}
            defaultKind={hasLibrary && !hasMount ? "mount" : "library"}
            onSaved={(saved) => {
              setAdding(false);
              // Show at once what the probe sees of the new root.
              test.mutate(saved.id, { onSuccess: setFresh });
            }}
            onCancel={roots.length > 0 ? () => setAdding(false) : undefined}
          />
        </div>
      ) : (
        <div>
          <Button onClick={() => setAdding(true)}>{hasLibrary && !hasMount ? "Add the mount root" : !hasLibrary ? "Add the library root" : "Add another root"}</Button>
        </div>
      )}
    </div>
  );
}

function ScanStep({ roots }: { roots: StorageRoot[] }) {
  const libraries = roots.filter((r) => r.kind === "library");
  const scan = useRootScan();
  const [jobId, setJobId] = useState<number | null>(null);
  const job = useQuery(jobQuery(jobId));
  if (libraries.length === 0) return <p className="text-sm text-muted">Add a library root first: a scan walks a library root and identifies every file it links to.</p>;
  return (
    <div className="flex flex-col gap-3">
      <p className="text-sm text-muted">A scan reads directory listings and link targets, never file content. Identified files appear in the library; the rest go to the review queue.</p>
      <ul className="flex flex-col gap-2">
        {libraries.map((r) => (
          <li key={r.id} className="flex flex-wrap items-center gap-2 rounded-md border border-line p-3">
            <span className="font-medium">{r.name}</span>
            <span className="min-w-0 flex-1 text-xs text-faint">last scan {relative(r.last_scan_at)}</span>
            <Button variant="primary" icon={<IconPlay size={14} />} busy={scan.isPending && scan.variables === r.id} onClick={() => scan.mutate(r.id, { onSuccess: (res) => setJobId(res.job_id) })}>
              Scan now
            </Button>
          </li>
        ))}
      </ul>
      {job.data ? (
        <p role="status" className="flex flex-wrap items-center gap-2 text-sm" data-testid="scan-job">
          Job {job.data.id} <StateBadge value={job.data.state} />
          {job.data.last_error ? <span className="text-danger wrap-anywhere">{job.data.last_error}</span> : null}
        </p>
      ) : null}
    </div>
  );
}

function IndexerStep() {
  const q = useQuery(indexersQuery);
  const test = useIndexerTest();
  const [adding, setAdding] = useState(false);
  const [results, setResults] = useState<Record<number, IndexerTest>>({});
  const items: Indexer[] = q.data?.items ?? [];
  if (q.isPending) return <Loading />;
  const run = (id: number) => test.mutate(id, { onSuccess: (res) => setResults((r) => ({ ...r, [id]: res })) });
  return (
    <div className="flex flex-col gap-4">
      <p className="text-sm text-muted">
        Needed for automatic downloads. An indexer is where Kura looks for releases: a Prowlarr instance, or one Torznab or Newznab indexer. Without one, Kura still manages the library you have; it just cannot find anything new.
      </p>
      {items.length > 0 ? (
        <ul className="flex flex-col gap-2">
          {items.map((i) => (
            <li key={i.id} className="rounded-md border border-line p-3">
              <div className="flex flex-wrap items-center gap-2">
                <span className="font-medium">{i.name}</span>
                <Badge tone="accent">{i.kind}</Badge>
                <span className="min-w-0 flex-1 font-mono text-xs text-muted wrap-anywhere">{i.base_url}</span>
                <Button size="sm" busy={test.isPending && test.variables === i.id} onClick={() => run(i.id)}>
                  Test connection
                </Button>
              </div>
              {results[i.id] ? (
                <div className="mt-3">
                  <IndexerTestResult result={results[i.id] as IndexerTest} />
                </div>
              ) : null}
            </li>
          ))}
        </ul>
      ) : null}
      {adding || items.length === 0 ? (
        <div className="rounded-md border border-line p-3">
          <IndexerForm
            key={items.length}
            onSaved={(saved) => {
              setAdding(false);
              run(saved.id);
            }}
            onCancel={items.length > 0 ? () => setAdding(false) : undefined}
          />
        </div>
      ) : (
        <div>
          <Button onClick={() => setAdding(true)}>Add another indexer</Button>
        </div>
      )}
    </div>
  );
}

function BackendStep() {
  const q = useQuery(backendsQuery);
  const test = useBackendTest();
  const [adding, setAdding] = useState(false);
  const [results, setResults] = useState<Record<number, BackendTest>>({});
  const items: Backend[] = q.data?.items ?? [];
  if (q.isPending) return <Loading />;
  const run = (id: number) => test.mutate(id, { onSuccess: (res) => setResults((r) => ({ ...r, [id]: res })) });
  return (
    <div className="flex flex-col gap-4">
      <p className="text-sm text-muted">
        Needed for automatic downloads. A download backend is where Kura sends a release it decided to take: Decypharr, qBittorrent, SABnzbd, or a directory you fill by hand. A second instance can be marked “uncached”: {UNCACHED_SENTENCE.charAt(0).toLowerCase() + UNCACHED_SENTENCE.slice(1)}
      </p>
      {items.length > 0 ? (
        <ul className="flex flex-col gap-2">
          {items.map((b) => (
            <li key={b.id} className="rounded-md border border-line p-3">
              <div className="flex flex-wrap items-center gap-2">
                <span className="font-medium">{b.name}</span>
                <Badge tone="accent">{backendKindName(b.kind)}</Badge>
                {b.uncached ? <Badge tone="warn">uncached</Badge> : null}
                <span className="min-w-0 flex-1 font-mono text-xs text-muted wrap-anywhere">{b.base_url || b.download_dir}</span>
                <Button size="sm" busy={test.isPending && test.variables === b.id} onClick={() => run(b.id)}>
                  Test connection
                </Button>
              </div>
              {results[b.id] ? (
                <div className="mt-3">
                  <BackendTestResult result={results[b.id] as BackendTest} />
                </div>
              ) : null}
            </li>
          ))}
        </ul>
      ) : null}
      {adding || items.length === 0 ? (
        <div className="rounded-md border border-line p-3">
          <BackendForm
            key={items.length}
            kinds={q.data?.kinds}
            onSaved={(saved) => {
              setAdding(false);
              run(saved.id);
            }}
            onCancel={items.length > 0 ? () => setAdding(false) : undefined}
          />
        </div>
      ) : (
        <div>
          <Button onClick={() => setAdding(true)}>Add another backend</Button>
        </div>
      )}
    </div>
  );
}

function MonitorStep() {
  const monitors = useQuery(monitorsQuery);
  const profiles = useQuery(profilesQuery);
  const anime = useQuery(animeListQuery({ limit: 500, offset: 0 }));
  const createDefault = useCreateDefaultProfile();
  const [aid, setAid] = useState<number | null>(null);
  if (monitors.isPending || profiles.isPending || anime.isPending) return <Loading />;
  const failed = [monitors, profiles, anime].find((q) => q.isLoadingError);
  if (failed) return <ErrorState error={failed.error} retry={() => void failed.refetch()} />;
  const monitored = new Set((monitors.data?.items ?? []).map((m) => m.aid));
  const choices = (anime.data?.items ?? []).filter((a) => a.aid !== null && !monitored.has(a.aid));
  const list = profiles.data?.items ?? [];
  const chosen = aid ?? choices[0]?.aid ?? null;
  return (
    <div className="flex flex-col gap-4">
      <p className="text-sm text-muted">
        Needed for automatic downloads. A monitor makes Kura look for one anime's episodes by itself, under a quality profile. Start with one here, or{" "}
        <Link to="/add" className="text-accent underline underline-offset-2">
          find any anime by title
        </Link>{" "}
        and monitor it from there; more can be added from each anime's page.
      </p>
      {(monitors.data?.items ?? []).length > 0 ? (
        <ul className="flex flex-col gap-2" data-testid="welcome-monitors">
          {(monitors.data?.items ?? []).map((m) => (
            <li key={m.id} className="flex flex-wrap items-center gap-2 rounded-md border border-line p-3">
              <span className="font-medium">{m.title || `AniDB ${m.aid}`}</span>
              <Badge>{MODE[m.mode]?.name ?? m.mode}</Badge>
              <Link to="/wanted" className="ml-auto text-sm text-accent underline underline-offset-2">
                See what is wanted
              </Link>
            </li>
          ))}
        </ul>
      ) : null}
      {list.length === 0 ? (
        <div className="flex flex-wrap items-center gap-3 rounded-md border border-line p-3 text-sm">
          <p className="min-w-0 flex-1 basis-60">A monitor needs a quality profile, the rules a release is judged by. None exists yet; the default is a reasonable start.</p>
          <Button variant="primary" busy={createDefault.isPending} onClick={() => createDefault.mutate()}>
            Create the default profile
          </Button>
        </div>
      ) : choices.length === 0 || chosen === null ? (
        <p className="text-sm text-muted">{(anime.data?.items ?? []).length === 0 ? "The library holds no anime yet. Run a scan first, or add an anime by its title from the Add page." : "Every anime in the library is monitored."}</p>
      ) : (
        <div className="flex flex-col gap-3 rounded-md border border-line p-3">
          <Field label="Anime" hint="From the library. An anime that is not in it can be monitored from the Wanted page.">
            {(a) => (
              <Select {...a} value={chosen} onChange={(e) => setAid(Number(e.target.value))}>
                {choices.map((c) => (
                  <option key={c.id} value={c.aid ?? 0}>
                    {c.title}
                  </option>
                ))}
              </Select>
            )}
          </Field>
          <MonitorForm key={chosen} aid={chosen} profiles={list} onSaved={() => setAid(null)} />
        </div>
      )}
    </div>
  );
}

/** The two goals a setup can have. The choice is a convenience kept in this browser; the dashboard reads the same one. */
function GoalChoice({ libraryOnly, onChange }: { libraryOnly: boolean; onChange: (v: boolean) => void }) {
  const options: [boolean, string, string][] = [
    [false, "Download new episodes automatically", "Kura finds releases on your indexers, sends them to a download backend and files them, as Sonarr does. Needs an indexer, a backend and a monitor."],
    [true, "Only manage the library I have", "Kura identifies and publishes what is already on your storage. The three download steps are left out; they can be done later."],
  ];
  return (
    <div role="radiogroup" aria-label="What should Kura do?" className="mb-5 grid gap-2 sm:grid-cols-2" data-testid="welcome-goal">
      {options.map(([value, label, hint]) => (
        <button
          key={label}
          type="button"
          role="radio"
          aria-checked={libraryOnly === value}
          onClick={() => onChange(value)}
          className={cx("flex flex-col gap-1 rounded-lg border p-3 text-left transition-colors", libraryOnly === value ? "border-accent bg-accent-soft" : "border-line hover:border-line-strong")}
        >
          <span className="text-sm font-medium">{label}</span>
          <span className="text-xs text-muted">{hint}</span>
        </button>
      ))}
    </div>
  );
}

export function WelcomePage() {
  const search = route.useSearch();
  const navigate = route.useNavigate();
  const { done, loaded, roots } = useProgress();
  const [libraryOnly, setLibraryOnly] = useState(() => readPref(LIBRARY_ONLY_PREF) === "1");
  const steps = stepsFor(libraryOnly);
  const firstOpen = steps.find((s) => !done[s]);
  const step: WelcomeStep = search.step ?? firstOpen ?? (steps[steps.length - 1] as WelcomeStep);
  // A step can be opened by its address even when the goal leaves it out.
  const shown = steps.includes(step) ? steps : WELCOME_STEPS.filter((s) => steps.includes(s) || s === step);
  const index = shown.indexOf(step);
  const next = shown[index + 1];
  const go = (s: WelcomeStep) => void navigate({ search: { step: s } });
  const kind = STEP_KIND[step];

  return (
    <div className="mx-auto max-w-3xl">
      <header className="mb-4">
        <h1 className="text-2xl font-semibold tracking-tight">Welcome to Kura</h1>
        <p className="mt-1 text-sm text-muted">
          Kura needs its mapping datasets and your storage before anything else. An indexer, a download backend and a monitor make it download new episodes by itself; leave those out if you only want it to manage the library you have. Each step can be done later under Settings; what is done is read from the server.
        </p>
      </header>

      <GoalChoice
        libraryOnly={libraryOnly}
        onChange={(v) => {
          writePref(LIBRARY_ONLY_PREF, v ? "1" : null);
          setLibraryOnly(v);
          if (v && STEP_KIND[step] === "downloads") {
            const after = stepsFor(true).find((s) => WELCOME_STEPS.indexOf(s) > WELCOME_STEPS.indexOf(step));
            if (after) go(after);
          }
        }}
      />

      <ol className={cx("mb-5 grid grid-cols-4 gap-1.5", shown.length > 5 ? "lg:grid-cols-8" : "lg:grid-cols-5")} aria-label="Setup steps">
        {shown.map((s, i) => (
          <li key={s} className="min-w-0">
            <button
              type="button"
              aria-current={s === step ? "step" : undefined}
              onClick={() => go(s)}
              className={cx(
                "flex w-full flex-col items-start gap-1 rounded-md border px-2 py-1.5 text-left transition-colors",
                s === step ? "border-accent bg-accent-soft" : "border-line hover:border-line-strong",
              )}
            >
              <span className="flex items-center gap-1 text-2xs text-faint tnum">
                {loaded && done[s] ? <IconCheck size={12} className="text-ok" /> : null}
                Step {i + 1}
                <span className="sr-only">{loaded && done[s] ? ", done" : ""}</span>
              </span>
              <span className="w-full truncate text-xs font-medium sm:text-sm">{TITLES[s]}</span>
              <span className={cx("text-2xs", STEP_KIND[s] === "downloads" ? "text-info" : STEP_KIND[s] === "required" ? "text-accent" : "text-faint")}>
                {STEP_KIND[s] === "downloads" ? "downloads" : STEP_KIND[s]}
              </span>
            </button>
          </li>
        ))}
      </ol>

      <Card data-testid={`welcome-${step}`}>
        <div className="flex flex-wrap items-center gap-2 border-b border-line px-4 py-3">
          <h2 className="text-lg font-semibold">{TITLES[step]}</h2>
          <Badge tone={KIND_BADGE[kind].tone}>{libraryOnly && kind === "downloads" ? "not needed for a library-only setup" : KIND_BADGE[kind].text}</Badge>
          {loaded && done[step] ? <Badge tone="ok">done</Badge> : null}
        </div>
        <div className="p-4">
          {step === "datasets" ? (
            <DatasetStatus />
          ) : step === "storage" ? (
            <StorageStep roots={roots} />
          ) : step === "presentation" ? (
            <div className="flex flex-col gap-3">
              <p className="text-sm text-muted">A presentation is the tree of links Kura publishes for your media server, laid out in AniDB order. Publishing is a separate, previewed action.</p>
              {done.presentation ? (
                <p className="text-sm">
                  A presentation exists. Manage it under{" "}
                  <Link to="/settings/$section" params={{ section: "presentations" }} className="text-accent underline">
                    Settings
                  </Link>
                  .
                </p>
              ) : (
                <PresentationForm />
              )}
            </div>
          ) : step === "media-server" ? (
            <MediaServerSettings />
          ) : step === "scan" ? (
            <ScanStep roots={roots} />
          ) : step === "indexer" ? (
            <IndexerStep />
          ) : step === "backend" ? (
            <BackendStep />
          ) : (
            <MonitorStep />
          )}
        </div>
        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line px-4 py-3">
          <Button variant="ghost" disabled={index === 0} onClick={() => { const prev = shown[index - 1]; if (prev) go(prev); }}>
            Back
          </Button>
          {next ? (
            <Button variant={done[step] ? "primary" : "secondary"} onClick={() => go(next)}>
              {done[step] ? "Continue" : kind === "required" ? "Skip for now" : "Skip"}
            </Button>
          ) : (
            <Link to="/" className={buttonClass("primary")}>
              Go to the dashboard
            </Link>
          )}
        </div>
      </Card>
    </div>
  );
}
