import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { type FormEvent, type ReactNode, useState } from "react";
import { api, ApiError } from "../api/client";
import { backendAuditQuery, backendsQuery, qk } from "../api/queries";
import type { Backend, BackendCaps, BackendInput, BackendKind, BackendTest } from "../api/types";
import { dateTime, relative } from "../lib/format";
import { Dialog } from "../ui/Dialog";
import { IconCheck, IconPlus, IconTrash, IconX } from "../ui/icons";
import { Badge, Button, Card, CardHeader, Checkbox, EmptyState, ErrorState, Field, Input, Loading, Select, StateBadge } from "../ui/primitives";
import { toast } from "../ui/Toast";

export const UNCACHED_SENTENCE = "Used only when the cached-only backend says a release is not cached and the profile allows downloading.";

interface KindInfo {
  name: string;
  about: string;
  url: string;
  /** What the write-only secret is for this kind; null when the kind has none. */
  secret: { label: string; hint: string; required: boolean } | null;
  username: boolean;
  dirHint: string;
}

const KIND: Record<BackendKind, KindInfo> = {
  "decypharr-torrent": {
    name: "Decypharr (torrents)",
    about: "Decypharr through its qBittorrent-compatible API. The add is the cache check.",
    url: "http://decypharr.internal:8282",
    secret: { label: "API token", hint: "Decypharr's API token, with use_auth on. Sent as a bearer token; Kura never logs in.", required: true },
    username: false,
    dirHint: "Decypharr's download folder as Kura sees it. Finished jobs appear here as folders of symlinks.",
  },
  "decypharr-usenet": {
    name: "Decypharr (usenet)",
    about: "Decypharr through its SABnzbd-compatible API.",
    url: "http://decypharr.internal:8282",
    secret: { label: "API key", hint: "Decypharr's API token, sent as the SABnzbd API key.", required: true },
    username: false,
    dirHint: "Decypharr's download folder as Kura sees it.",
  },
  sabnzbd: {
    name: "SABnzbd",
    about: "A SABnzbd instance that downloads NZBs.",
    url: "http://sabnzbd.internal:8080",
    secret: { label: "API key", hint: "SABnzbd's API key (Config → General).", required: true },
    username: false,
    dirHint: "SABnzbd's completed-downloads folder as Kura sees it.",
  },
  qbittorrent: {
    name: "qBittorrent",
    about: "A qBittorrent instance that downloads torrents.",
    url: "http://qbittorrent.internal:8080",
    secret: { label: "Password", hint: "The Web UI password. Leave both empty when the Web UI needs no login from Kura's address.", required: false },
    username: true,
    dirHint: "qBittorrent's save path for this category as Kura sees it.",
  },
  manual: {
    name: "Manual directory",
    about: "A directory you fill yourself. Kura reads it and never adds to it or removes from it.",
    url: "",
    secret: null,
    username: false,
    dirHint: "An absolute path. Each release is a folder inside it.",
  },
};

export function backendKindName(kind: string): string {
  return KIND[kind as BackendKind]?.name ?? kind;
}

type Cell = { text: string; good?: boolean | undefined };

const yes = (v: boolean, good = true): Cell => ({ text: v ? "yes" : "no", good: v === good ? true : v ? false : undefined });

const CAP_ROWS: { label: string; hint: string; cell: (c: BackendCaps) => Cell }[] = [
  { label: "Takes", hint: "The protocols it accepts.", cell: (c) => ({ text: (c.protocols ?? []).join(", ") || "nothing" }) },
  { label: "Kura can submit", hint: "No for a backend Kura only reads.", cell: (c) => yes(c.submit) },
  { label: "Cache check", hint: "How it answers “is this cached”.", cell: (c) => ({ text: c.cache_probe === "by_submit" ? "the add is the check" : c.cache_probe === "none" ? "none" : c.cache_probe, good: c.cache_probe === "by_submit" ? true : undefined }) },
  { label: "Repeated add is harmless", hint: "Adding the same release twice is a no-op at the backend.", cell: (c) => yes(c.idempotent_submit) },
  { label: "Lists a job's files", hint: "With exact sizes, which Kura compares with the mount.", cell: (c) => yes(c.manifest_api) },
  { label: "File list has full paths", hint: "No when it has base names only.", cell: (c) => yes(c.manifest_full_paths) },
  { label: "File list may be filtered", hint: "The backend drops files by extension or size.", cell: (c) => ({ text: c.manifest_may_be_filtered ? "yes" : "no", good: c.manifest_may_be_filtered ? false : undefined }) },
  { label: "File selection", hint: "Not used by Kura yet.", cell: (c) => yes(c.file_selection) },
  { label: "Can delete stored content", hint: "Through its API, and only when “remove replaced” is on.", cell: (c) => ({ text: c.remove_content ? "yes" : "no" }) },
  { label: "Symlink folder", hint: "Finished jobs appear as symlinks into a mount, read with readlink.", cell: (c) => yes(c.symlink_tree) },
];

function CapCell({ cell }: { cell: Cell }) {
  if (cell.good === true)
    return (
      <span className="inline-flex items-center gap-1 text-ok">
        <IconCheck size={14} /> {cell.text}
      </span>
    );
  if (cell.good === false)
    return (
      <span className="inline-flex items-center gap-1 text-warn">
        <IconX size={14} /> {cell.text}
      </span>
    );
  return <span className="text-muted">{cell.text}</span>;
}

/** What each backend's adapter can do: capabilities down, backends across. */
export function CapabilityMatrix({ backends }: { backends: { name: string; capabilities?: BackendCaps | undefined }[] }) {
  const cols = backends.filter((b): b is { name: string; capabilities: BackendCaps } => b.capabilities !== undefined);
  if (cols.length === 0) return <p className="p-4 text-sm text-muted">No backend reports its capabilities.</p>;
  return (
    <div className="overflow-x-auto">
      <table className="rtable" data-testid="capability-matrix">
        <thead>
          <tr>
            <th scope="col">Capability</th>
            {cols.map((b) => (
              <th key={b.name} scope="col">
                {b.name}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {CAP_ROWS.map((row) => (
            <tr key={row.label}>
              <th scope="row">
                {row.label}
                <span className="block text-xs font-normal text-faint">{row.hint}</span>
              </th>
              {cols.map((b) => (
                <td key={b.name} data-label={b.name} data-cap={row.label}>
                  <CapCell cell={row.cell(b.capabilities)} />
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export function BackendTestResult({ result }: { result: BackendTest }) {
  return (
    <div role="status" className="rounded-md border border-line bg-raised p-3 text-sm" data-testid="backend-test">
      <p className="flex flex-wrap items-center gap-2 font-medium">
        {result.ok ? <IconCheck className="text-ok" /> : <IconX className="text-danger" />}
        {result.ok ? "The backend answered" : "The test failed"}
        {result.code ? (
          <Badge tone="danger">
            <code>{result.code}</code>
          </Badge>
        ) : null}
        {result.version ? <span className="text-xs font-normal text-faint">{result.version}</span> : null}
      </p>
      {result.detail ? <p className="mt-1 text-muted wrap-anywhere">{result.detail}</p> : null}
      {result.ok ? <p className="mt-1 text-xs text-faint">A pass shows the address and the credential work. It does not show that a download completes.</p> : null}
    </div>
  );
}

export interface BackendFormProps {
  backend?: Backend | undefined;
  kinds?: readonly BackendKind[];
  onSaved?: (b: Backend) => void;
  onCancel?: (() => void) | undefined;
}

export function BackendForm({ backend, kinds = Object.keys(KIND) as BackendKind[], onSaved, onCancel }: BackendFormProps) {
  const client = useQueryClient();
  const [kind, setKind] = useState<BackendKind>(backend?.kind ?? "decypharr-torrent");
  const [name, setName] = useState(backend?.name ?? "");
  const [baseUrl, setBaseUrl] = useState(backend?.base_url ?? "");
  const [username, setUsername] = useState(backend?.username ?? "");
  const [secret, setSecret] = useState("");
  const [category, setCategory] = useState(backend?.category ?? "kura");
  const [dir, setDir] = useState(backend?.download_dir ?? "");
  const [enabled, setEnabled] = useState(backend?.enabled ?? true);
  const [uncached, setUncached] = useState(backend?.uncached ?? false);
  const [priority, setPriority] = useState(String(backend?.priority ?? 0));
  const k = KIND[kind];
  const manual = kind === "manual";

  const save = useMutation({
    mutationFn: () => {
      const body: BackendInput = { name: name.trim(), kind, download_dir: dir.trim(), enabled, priority: Number(priority) || 0, uncached: manual ? false : uncached };
      if (!manual) {
        body.base_url = baseUrl.trim();
        body.category = category.trim();
        if (k.username) body.username = username;
        // The secret is write-only: an empty value keeps the stored one.
        if (secret !== "") body.secret = secret;
      }
      return backend ? api.patch<Backend>("/backends/{id}", { params: { id: backend.id }, body }) : api.post<Backend>("/backends", { body });
    },
    onSuccess: (saved) => {
      toast.ok(backend ? "Backend saved" : "Backend added", saved.name);
      setSecret("");
      void client.invalidateQueries({ queryKey: qk.backends });
      onSaved?.(saved);
    },
  });
  const fields = save.error instanceof ApiError ? save.error.fields : {};
  const known = ["name", "base_url", "uncached", "backend", "kind"];
  const other = save.error && !Object.keys(fields).some((f) => known.includes(f)) ? save.error : null;

  function submit(e: FormEvent) {
    e.preventDefault();
    save.mutate();
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-3" aria-label={backend ? `Edit backend ${backend.name}` : "Add backend"}>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Kind" hint={k.about} error={fields.kind}>
          {(a) => (
            <Select {...a} value={kind} onChange={(e) => setKind(e.target.value as BackendKind)}>
              {kinds.map((v) => (
                <option key={v} value={v}>
                  {KIND[v]?.name ?? v}
                </option>
              ))}
            </Select>
          )}
        </Field>
        <Field label="Name" hint="Letters, digits, space, . _ -" error={fields.name}>
          {(a) => <Input {...a} value={name} onChange={(e) => setName(e.target.value)} required maxLength={64} autoComplete="off" data-autofocus="" />}
        </Field>
      </div>
      {!manual ? (
        <>
          <Field label="Server URL" hint="http or https, without credentials, query or fragment." error={fields.base_url}>
            {(a) => <Input {...a} type="url" value={baseUrl} onChange={(e) => setBaseUrl(e.target.value)} placeholder={k.url} required autoComplete="off" className="font-mono" />}
          </Field>
          <div className="grid gap-3 sm:grid-cols-2">
            {k.username ? (
              <Field label="Username" hint="The Web UI user.">
                {(a) => <Input {...a} value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="off" />}
              </Field>
            ) : null}
            {k.secret ? (
              <Field
                label={k.secret.label}
                hint={
                  <>
                    <span data-testid="secret-state">{backend?.secret_set ? "A secret is set. Leave empty to keep it." : "No secret is set."}</span> {k.secret.hint} It is write-only: Kura never shows it again.
                  </>
                }
                className={k.username ? undefined : "sm:col-span-2"}
              >
                {(a) => <Input {...a} type="password" value={secret} onChange={(e) => setSecret(e.target.value)} autoComplete="off" required={k.secret?.required === true && !backend?.secret_set} placeholder={backend?.secret_set ? "••••••••" : ""} />}
              </Field>
            ) : null}
          </div>
        </>
      ) : null}
      <div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_10rem]">
        <Field label={manual ? "Directory" : "Download folder as Kura sees it"} hint={k.dirHint} error={fields.download_dir}>
          {(a) => <Input {...a} value={dir} onChange={(e) => setDir(e.target.value)} required placeholder={manual ? "/srv/manual" : "/mnt/decypharr/downloads"} className="font-mono" />}
        </Field>
        {!manual ? (
          <Field label="Category" hint="One word. Kura uses this one category for everything it sends." error={fields.category}>
            {(a) => <Input {...a} value={category} onChange={(e) => setCategory(e.target.value)} required className="font-mono" />}
          </Field>
        ) : null}
      </div>
      {fields.backend ? (
        <p role="alert" className="text-sm text-danger wrap-anywhere">
          {fields.backend}
        </p>
      ) : null}
      <div className="grid gap-3 sm:grid-cols-2">
        <Checkbox label="Enabled" hint="Kura sends releases to the first enabled backend that takes their protocol." checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
        <Field label="Priority" hint="Higher is tried first.">
          {(a) => <Input {...a} type="number" step={1} value={priority} onChange={(e) => setPriority(e.target.value)} className="max-w-32 tnum" />}
        </Field>
      </div>
      {!manual ? (
        <div>
          <Checkbox label="This instance downloads uncached releases" hint={UNCACHED_SENTENCE} checked={uncached} onChange={(e) => setUncached(e.target.checked)} />
          {fields.uncached ? <p className="pl-6 text-xs text-danger">{fields.uncached}</p> : null}
        </div>
      ) : null}
      {other ? <ErrorState error={other} title="The backend was not saved" /> : null}
      <div className="flex justify-end gap-2">
        {onCancel ? (
          <Button variant="ghost" onClick={onCancel}>
            Cancel
          </Button>
        ) : null}
        <Button type="submit" variant="primary" busy={save.isPending}>
          {backend ? "Save" : "Add backend"}
        </Button>
      </div>
    </form>
  );
}

export function useBackendTest() {
  return useMutation({
    mutationFn: (id: number) => api.post<BackendTest>("/backends/{id}/test", { params: { id } }),
    onError: (e) => toast.error("The test could not run", e),
  });
}

/** The append-only record of every destructive call Kura made to a backend. Read-only. */
export function BackendAudit() {
  const q = useQuery(backendAuditQuery);
  let body: ReactNode;
  if (q.isPending) body = <Loading />;
  else if (q.isError)
    body = (
      <div className="p-4">
        <ErrorState error={q.error} retry={() => void q.refetch()} />
      </div>
    );
  else if (q.data.items.length === 0) body = <EmptyState title="No destructive call has been made">Cancelling a job, forgetting one, or removing replaced content at a backend is written here before the call and again after it.</EmptyState>;
  else
    body = (
      <table className="rtable" data-testid="backend-audit">
        <thead>
          <tr>
            <th>When</th>
            <th>Backend</th>
            <th>Action</th>
            <th>Outcome</th>
            <th>Acquisition</th>
            <th>Reason</th>
          </tr>
        </thead>
        <tbody>
          {q.data.items.map((a) => (
            <tr key={a.id}>
              <td data-label="When" title={dateTime(a.ts)} className="whitespace-nowrap">
                {relative(a.ts)}
              </td>
              <td data-label="Backend" className="font-medium">
                {a.backend}
              </td>
              <td data-label="Action">
                <Badge tone={a.action === "remove" ? "danger" : "neutral"}>{a.action}</Badge>
              </td>
              <td data-label="Outcome">
                <div className="min-w-0">
                <StateBadge value={a.outcome} />
                {a.error ? <span className="mt-1 block text-xs text-danger wrap-anywhere">{a.error}</span> : null}
                </div>
              </td>
              <td data-label="Acquisition">
                <div className="min-w-0">
                {a.acquisition_id !== null ? (
                  <Link to="/acquisitions/$id" params={{ id: String(a.acquisition_id) }} className="text-accent underline underline-offset-2 tnum">
                    {a.acquisition_id}
                  </Link>
                ) : (
                  "–"
                )}
                {a.info_hash ? <code className="block text-2xs text-faint wrap-anywhere">{a.info_hash}</code> : null}
                </div>
              </td>
              <td data-label="Reason" className="text-muted wrap-anywhere">
                {a.reason || "–"}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    );
  return (
    <Card>
      <CardHeader title="Backend audit log" description="Every call that asked a backend to cancel, forget or remove something. Append-only; newest first, at most 200 rows. Kura never removes anything through the filesystem." />
      {body}
    </Card>
  );
}

/** Settings → Download backends. */
export function BackendManager() {
  const client = useQueryClient();
  const q = useQuery(backendsQuery);
  const [editing, setEditing] = useState<Backend | "new" | null>(null);
  const [removing, setRemoving] = useState<Backend | null>(null);
  const [tests, setTests] = useState<Record<number, BackendTest>>({});
  const test = useBackendTest();
  const remove = useMutation({
    mutationFn: (id: number) => api.delete("/backends/{id}", { params: { id } }),
    onSuccess: () => {
      toast.ok("Backend deleted");
      setRemoving(null);
      void client.invalidateQueries({ queryKey: qk.backends });
    },
    onError: (e) => {
      setRemoving(null);
      toast.error(e instanceof ApiError && e.code === "backend_in_use" ? "Acquisitions refer to this backend. Disable it instead." : "The backend was not deleted", e);
    },
  });

  if (q.isPending) return <Loading />;
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  const items = q.data.items;
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="max-w-[70ch] text-sm text-muted">Where Kura sends a release it decided to take, and where it finds the result.</p>
        <Button icon={<IconPlus />} onClick={() => setEditing("new")}>
          Add backend
        </Button>
      </div>
      {items.length === 0 ? (
        <Card>
          <EmptyState title="No download backends">Add Decypharr, qBittorrent, SABnzbd or a manual directory. Without one a grabbed release has nowhere to go.</EmptyState>
        </Card>
      ) : (
        <ul className="flex flex-col gap-3">
          {items.map((b) => (
            <li key={b.id} className="rounded-lg border border-line bg-surface p-4" data-testid={`backend-${b.name}`}>
              <div className="flex flex-wrap items-start justify-between gap-3">
                <div className="min-w-0">
                  <p className="flex flex-wrap items-center gap-2">
                    <span className="font-semibold">{b.name}</span>
                    <Badge tone="accent">{backendKindName(b.kind)}</Badge>
                    <Badge tone={b.enabled ? "ok" : "neutral"}>{b.enabled ? "enabled" : "disabled"}</Badge>
                    {b.uncached ? (
                      <Badge tone="warn" title={UNCACHED_SENTENCE}>
                        uncached
                      </Badge>
                    ) : null}
                    {KIND[b.kind]?.secret ? <Badge tone={b.secret_set ? "neutral" : "warn"}>{b.secret_set ? "secret set" : "secret not set"}</Badge> : null}
                  </p>
                  {b.base_url ? <p className="mt-1 font-mono text-xs text-muted wrap-anywhere">{b.base_url}</p> : null}
                  <p className="mt-1 text-xs text-faint wrap-anywhere">
                    Folder <code>{b.download_dir}</code>
                    {b.kind !== "manual" ? <> · category <code>{b.category}</code></> : null} · priority <span className="tnum">{b.priority}</span>
                  </p>
                  {b.uncached ? <p className="mt-1 text-xs text-warn">{UNCACHED_SENTENCE}</p> : null}
                </div>
                <div className="flex flex-wrap gap-2">
                  <Button size="sm" busy={test.isPending && test.variables === b.id} onClick={() => test.mutate(b.id, { onSuccess: (res) => setTests((t) => ({ ...t, [b.id]: res })) })}>
                    Test
                  </Button>
                  <Button size="sm" onClick={() => setEditing(b)}>
                    Edit
                  </Button>
                  <Button size="sm" variant="danger" icon={<IconTrash size={14} />} onClick={() => setRemoving(b)}>
                    Delete
                  </Button>
                </div>
              </div>
              {tests[b.id] ? (
                <div className="mt-3">
                  <BackendTestResult result={tests[b.id] as BackendTest} />
                </div>
              ) : null}
            </li>
          ))}
        </ul>
      )}
      {items.length > 0 ? (
        <Card>
          <CardHeader title="Capabilities" description="What each backend's adapter can do. Kura asks this instead of guessing from the kind." />
          <CapabilityMatrix backends={items} />
        </Card>
      ) : null}
      <BackendAudit />
      <Dialog open={editing !== null} onClose={() => setEditing(null)} title={editing === "new" ? "Add backend" : `Edit ${editing?.name ?? ""}`}>
        {editing !== null ? <BackendForm backend={editing === "new" ? undefined : editing} kinds={q.data.kinds} onSaved={() => setEditing(null)} onCancel={() => setEditing(null)} /> : null}
      </Dialog>
      <Dialog
        open={removing !== null}
        onClose={() => setRemoving(null)}
        size="sm"
        title={`Delete ${removing?.name ?? ""}?`}
        description="Only a backend that no acquisition refers to can be deleted. Nothing at the backend is touched."
        footer={
          <>
            <Button variant="ghost" onClick={() => setRemoving(null)}>
              Cancel
            </Button>
            <Button variant="danger" busy={remove.isPending} onClick={() => removing && remove.mutate(removing.id)}>
              Delete backend
            </Button>
          </>
        }
      >
        <p className="font-mono text-sm wrap-anywhere">{removing?.base_url || removing?.download_dir}</p>
      </Dialog>
    </div>
  );
}
