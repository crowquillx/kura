import { useQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { useState } from "react";
import { datasetsQuery, jobQuery, mediaServerQuery, presentationsQuery, storageRootsQuery } from "../api/queries";
import type { RootTest, StorageRoot } from "../api/types";
import { DatasetStatus } from "../features/datasets";
import { MediaServerSettings } from "../features/mediaServer";
import { PresentationForm } from "../features/presentations";
import { ProbeResult, RootForm, useRootScan, useRootTest } from "../features/storage";
import { cx, relative } from "../lib/format";
import { WELCOME_STEPS, type WelcomeStep } from "../router";
import { IconCheck, IconPlay } from "../ui/icons";
import { Badge, Button, buttonClass, Card, StateBadge } from "../ui/primitives";

const route = getRouteApi("/app/welcome");

const TITLES: Record<WelcomeStep, string> = {
  datasets: "Mapping datasets",
  storage: "Storage roots",
  presentation: "Presentation",
  "media-server": "Media server",
  scan: "First scan",
};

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
  const list = roots.data?.items ?? [];
  const done: Record<WelcomeStep, boolean> = {
    datasets: datasets.data?.state.loaded ?? false,
    storage: list.some((r) => r.kind === "library") && list.some((r) => r.kind === "mount"),
    presentation: (presentations.data?.total ?? 0) > 0,
    "media-server": media.data?.enabled ?? false,
    scan: list.some((r) => r.kind === "library" && r.last_scan_at !== null),
  };
  const loaded = datasets.isSuccess && roots.isSuccess && presentations.isSuccess && media.isSuccess;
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

export function WelcomePage() {
  const search = route.useSearch();
  const navigate = route.useNavigate();
  const { done, loaded, roots } = useProgress();
  const firstOpen = WELCOME_STEPS.find((s) => !done[s]);
  const step: WelcomeStep = search.step ?? firstOpen ?? "scan";
  const index = WELCOME_STEPS.indexOf(step);
  const next = WELCOME_STEPS[index + 1];
  const go = (s: WelcomeStep) => void navigate({ search: { step: s } });

  return (
    <div className="mx-auto max-w-3xl">
      <header className="mb-6">
        <h1 className="text-2xl font-semibold tracking-tight">Welcome to Kura</h1>
        <p className="mt-1 text-sm text-muted">Five short steps. Each can be skipped and done later under Settings; what is done is read from the server.</p>
      </header>

      <ol className="mb-5 grid grid-cols-5 gap-1.5" aria-label="Setup steps">
        {WELCOME_STEPS.map((s, i) => (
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
            </button>
          </li>
        ))}
      </ol>

      <Card data-testid={`welcome-${step}`}>
        <div className="flex flex-wrap items-center gap-2 border-b border-line px-4 py-3">
          <h2 className="text-lg font-semibold">{TITLES[step]}</h2>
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
          ) : (
            <ScanStep roots={roots} />
          )}
        </div>
        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line px-4 py-3">
          <Button variant="ghost" disabled={index === 0} onClick={() => { const prev = WELCOME_STEPS[index - 1]; if (prev) go(prev); }}>
            Back
          </Button>
          {next ? (
            <Button variant={done[step] ? "primary" : "secondary"} onClick={() => go(next)}>
              {done[step] ? "Continue" : "Skip for now"}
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
