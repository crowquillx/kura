import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useState } from "react";
import { api, ApiError } from "../api/client";
import { qk, rootHealthQuery, storageRootsQuery } from "../api/queries";
import type { Enqueued, RootKind, RootTest, StorageRoot, StorageRootInput } from "../api/types";
import { num, relative } from "../lib/format";
import { Dialog } from "../ui/Dialog";
import { IconCheck, IconPlay, IconPlus, IconTrash, IconX } from "../ui/icons";
import { Badge, Button, Checkbox, DefList, EmptyState, ErrorState, Field, Input, Loading, Select, StateBadge } from "../ui/primitives";
import { toast } from "../ui/Toast";

/** What a mount probe saw: metadata calls only. */
export function ProbeResult({ result }: { result: RootTest }) {
  const saw = result.saw ?? {};
  const flag = (v: boolean | undefined) =>
    v === undefined ? (
      <span className="text-faint">not checked</span>
    ) : v ? (
      <span className="inline-flex items-center gap-1 text-ok">
        <IconCheck size={14} /> yes
      </span>
    ) : (
      <span className="inline-flex items-center gap-1 text-danger">
        <IconX size={14} /> no
      </span>
    );
  return (
    <div
      className="rounded-md border border-line bg-raised p-3"
      role="status"
      aria-label={`Probe result for ${result.name}`}
      data-testid="probe-result"
    >
      <div className="mb-2 flex flex-wrap items-center gap-2">
        <StateBadge value={result.health} />
        <span className="text-sm font-medium">{result.healthy ? "The root answered" : "The root is not usable"}</span>
        <span className="ml-auto text-xs text-faint">{relative(result.checked_at)}</span>
      </div>
      {result.reason ? <p className="mb-2 text-sm text-warn wrap-anywhere">{result.reason}</p> : null}
      <DefList
        items={[
          ["Path exists", flag(saw.exists)],
          ["Is a directory", flag(saw.is_directory)],
          ...(result.kind === "mount"
            ? ([
                ["Is a mountpoint", flag(saw.is_mountpoint)],
                ["Sentinel present", result.sentinel ? flag(saw.sentinel_present) : <span className="text-faint">no sentinel set</span>],
              ] as [string, React.ReactNode][])
            : []),
          ["Entries seen", <span key="n" className="tnum">{num(saw.entries)}</span>],
          [
            "Sample",
            saw.sample && saw.sample.length > 0 ? (
              <ul className="flex flex-wrap gap-1">
                {saw.sample.map((s) => (
                  <li key={s.name}>
                    <code className="rounded-sm bg-surface px-1">
                      {s.name}
                      {s.type === "dir" ? "/" : ""}
                    </code>
                  </li>
                ))}
              </ul>
            ) : (
              <span className="text-faint">nothing listed</span>
            ),
          ],
        ]}
      />
      <p className="mt-2 text-xs text-faint">The probe uses stat and readdir only. It never opens a file.</p>
    </div>
  );
}

export function useRootTest() {
  return useMutation({
    mutationFn: (id: number) => api.post<RootTest>("/storage/roots/{id}/test", { params: { id } }),
    onError: (e) => toast.error("The probe could not run", e),
  });
}

export function useRootScan() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api.post<Enqueued>("/storage/roots/{id}/scan", { params: { id } }),
    onSuccess: (r) => {
      toast.ok(r.created ? "Scan queued" : "A scan of this root is already queued", `Job ${r.job_id}`);
      void client.invalidateQueries({ queryKey: qk.jobs });
    },
    onError: (e) => toast.error("The scan could not be queued", e),
  });
}

/** What each kind of root is, in one sentence. */
export const KIND_HELP: Record<RootKind, string> = {
  library: "A tree of links Kura scans and imports.",
  mount: "The remote mount that link targets point into.",
  reference: "A library another tool owns: Kura lists its folders to learn which anime it already holds, and never reads its links or writes to it.",
};

const KIND_TONE = { library: "accent", mount: "info", reference: "neutral" } as const;

export interface RootFormProps {
  /** Present when editing. The kind of an existing root cannot change. */
  root?: StorageRoot | undefined;
  defaultKind?: RootKind;
  onSaved?: (root: StorageRoot) => void;
  onCancel?: () => void;
}

export function RootForm({ root, defaultKind = "library", onSaved, onCancel }: RootFormProps) {
  const client = useQueryClient();
  const [name, setName] = useState(root?.name ?? "");
  const [kind, setKind] = useState<RootKind>(root?.kind ?? defaultKind);
  const [path, setPath] = useState(root?.path ?? "");
  const [mediaPath, setMediaPath] = useState(root && root.media_path !== root.path ? root.media_path : "");
  const [sentinel, setSentinel] = useState(root?.sentinel ?? "");
  const [sameDevice, setSameDevice] = useState(root?.allow_same_device ?? false);

  const save = useMutation({
    mutationFn: () => {
      const body: StorageRootInput = { name: name.trim(), path: path.trim(), media_path: (kind === "reference" ? "" : mediaPath.trim()) || path.trim() };
      if (kind === "mount") {
        body.sentinel = sentinel.trim();
        body.allow_same_device = sameDevice;
      }
      if (root) return api.patch<StorageRoot>("/storage/roots/{id}", { params: { id: root.id }, body });
      return api.post<StorageRoot>("/storage/roots", { body: { ...body, kind } });
    },
    onSuccess: (saved) => {
      toast.ok(root ? "Storage root saved" : "Storage root added", saved.name);
      void client.invalidateQueries({ queryKey: qk.storage });
      void client.invalidateQueries({ queryKey: qk.dashboard });
      onSaved?.(saved);
    },
  });
  const fields = save.error instanceof ApiError ? save.error.fields : {};
  const other = save.error && Object.keys(fields).length === 0 ? save.error : null;

  function submit(e: FormEvent) {
    e.preventDefault();
    save.mutate();
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-3" aria-label={root ? `Edit storage root ${root.name}` : "Add storage root"}>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Name" error={fields.name}>
          {(a) => <Input {...a} value={name} onChange={(e) => setName(e.target.value)} required autoComplete="off" data-autofocus="" />}
        </Field>
        <Field
          label="Kind"
          hint={KIND_HELP[kind]}
          error={fields.kind}
        >
          {(a) => (
            <Select {...a} value={kind} disabled={!!root} onChange={(e) => setKind(e.target.value === "mount" || e.target.value === "reference" ? e.target.value : "library")}>
              <option value="library">Library</option>
              <option value="mount">Mount</option>
              <option value="reference">Reference</option>
            </Select>
          )}
        </Field>
      </div>
      <Field label="Path as Kura sees it" hint="Absolute, and an existing directory on the server." error={fields.path}>
        {(a) => <Input {...a} value={path} onChange={(e) => setPath(e.target.value)} required placeholder="/mnt/remote/library" className="font-mono" />}
      </Field>
      {kind !== "reference" ? (
        <Field label="Path as the media server sees it" hint="Leave empty when it is the same path." error={fields.media_path}>
          {(a) => <Input {...a} value={mediaPath} onChange={(e) => setMediaPath(e.target.value)} placeholder={path || "/media/library"} className="font-mono" />}
        </Field>
      ) : null}
      {kind === "mount" ? (
        <>
          <Field
            label="Sentinel"
            hint="A relative path that exists while the mount is up, for example __all__. Without it an empty mountpoint looks healthy."
            error={fields.sentinel}
          >
            {(a) => <Input {...a} value={sentinel} onChange={(e) => setSentinel(e.target.value)} className="font-mono" />}
          </Field>
          <Checkbox
            label="This is a plain directory, not a mountpoint"
            hint="Skips the device-ID test. Only for a mount root that lives on the same filesystem."
            checked={sameDevice}
            onChange={(e) => setSameDevice(e.target.checked)}
          />
        </>
      ) : null}
      {other ? <ErrorState error={other} title="The root was not saved" /> : null}
      <div className="flex justify-end gap-2">
        {onCancel ? (
          <Button variant="ghost" onClick={onCancel}>
            Cancel
          </Button>
        ) : null}
        <Button type="submit" variant="primary" busy={save.isPending}>
          {root ? "Save" : "Add root"}
        </Button>
      </div>
    </form>
  );
}

function RootHealthLine({ id }: { id: number }) {
  const q = useQuery(rootHealthQuery(id));
  if (q.isPending) return <span className="text-xs text-faint">probing…</span>;
  if (q.isError) return <Badge tone="danger">probe failed</Badge>;
  const states = Object.entries(q.data.assets_by_state);
  return (
    <span className="flex flex-wrap items-center gap-1.5">
      <StateBadge value={q.data.health} />
      {q.data.reason ? <span className="text-xs text-warn wrap-anywhere">{q.data.reason}</span> : null}
      {states.map(([s, n]) => (
        <span key={s} className="text-xs text-muted tnum">
          {num(n)} {s.replace(/_/g, " ")}
        </span>
      ))}
      {q.data.reference_entries !== undefined ? (
        <span className="text-xs text-muted tnum" data-testid="reference-entries">
          {q.data.reference_entries === 0 ? "nothing listed yet: scan it" : `${num(q.data.reference_entries)} anime entries listed`}
        </span>
      ) : null}
    </span>
  );
}

/** Storage roots with create, edit, delete, test, scan and health. */
export function RootManager() {
  const client = useQueryClient();
  const q = useQuery(storageRootsQuery);
  const [editing, setEditing] = useState<StorageRoot | "new" | null>(null);
  const [removing, setRemoving] = useState<StorageRoot | null>(null);
  const [tests, setTests] = useState<Record<number, RootTest>>({});
  const test = useRootTest();
  const scan = useRootScan();
  const remove = useMutation({
    mutationFn: (id: number) => api.delete("/storage/roots/{id}", { params: { id } }),
    onSuccess: () => {
      toast.ok("Storage root deleted");
      setRemoving(null);
      void client.invalidateQueries({ queryKey: qk.storage });
      void client.invalidateQueries({ queryKey: qk.dashboard });
    },
    onError: (e) => toast.error("The root was not deleted", e),
  });

  if (q.isPending) return <Loading />;
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  const roots = q.data.items;
  return (
    <div className="flex flex-col gap-3">
      <div className="flex justify-end">
        <Button icon={<IconPlus />} onClick={() => setEditing("new")}>
          Add storage root
        </Button>
      </div>
      {roots.length === 0 ? (
        <EmptyState title="No storage roots">
          Add the library root that holds your links, and the mount root that the links point into. A reference root is optional: {KIND_HELP.reference}
        </EmptyState>
      ) : (
        <ul className="flex flex-col gap-3">
          {roots.map((r) => (
            <li key={r.id} className="rounded-lg border border-line bg-surface p-4" data-testid={`root-${r.name}`}>
              <div className="flex flex-wrap items-start justify-between gap-3">
                <div className="min-w-0">
                  <p className="flex flex-wrap items-center gap-2">
                    <span className="font-semibold">{r.name}</span>
                    <Badge tone={KIND_TONE[r.kind]} title={KIND_HELP[r.kind]}>
                      {r.kind}
                    </Badge>
                    <RootHealthLine id={r.id} />
                  </p>
                  <p className="mt-1 font-mono text-xs text-muted wrap-anywhere">{r.path}</p>
                  <p className="mt-1 text-xs text-faint">
                    {r.media_path !== r.path ? <>Media server path <code>{r.media_path}</code> · </> : null}
                    {r.kind === "mount" ? <>Sentinel {r.sentinel ? <code>{r.sentinel}</code> : "not set"} · </> : null}
                    {r.kind === "mount" ? <>{r.allow_same_device ? "plain directory" : "must be a mountpoint"}</> : <>Last scan {relative(r.last_scan_at)}</>}
                  </p>
                  {r.kind === "reference" ? (
                    <p className="mt-1 max-w-[70ch] text-xs text-muted" data-testid="reference-help">
                      {KIND_HELP.reference}
                    </p>
                  ) : null}
                </div>
                <div className="flex flex-wrap gap-2">
                  <Button
                    size="sm"
                    busy={test.isPending && test.variables === r.id}
                    onClick={() => test.mutate(r.id, { onSuccess: (res) => setTests((t) => ({ ...t, [r.id]: res })) })}
                  >
                    Test
                  </Button>
                  {r.kind !== "mount" ? (
                    <Button size="sm" icon={<IconPlay size={14} />} busy={scan.isPending && scan.variables === r.id} onClick={() => scan.mutate(r.id)}>
                      Scan
                    </Button>
                  ) : null}
                  <Button size="sm" onClick={() => setEditing(r)}>
                    Edit
                  </Button>
                  <Button size="sm" variant="danger" icon={<IconTrash size={14} />} onClick={() => setRemoving(r)}>
                    Delete
                  </Button>
                </div>
              </div>
              {tests[r.id] ? (
                <div className="mt-3">
                  <ProbeResult result={tests[r.id] as RootTest} />
                </div>
              ) : null}
            </li>
          ))}
        </ul>
      )}
      <Dialog
        open={editing !== null}
        onClose={() => setEditing(null)}
        title={editing === "new" ? "Add storage root" : `Edit ${editing?.name ?? ""}`}
      >
        {editing !== null ? (
          <RootForm root={editing === "new" ? undefined : editing} onSaved={() => setEditing(null)} onCancel={() => setEditing(null)} />
        ) : null}
      </Dialog>
      <Dialog
        open={removing !== null}
        onClose={() => setRemoving(null)}
        size="sm"
        title={`Delete ${removing?.name ?? ""}?`}
        description="Only a root that nothing refers to can be deleted. Nothing on disk is touched."
        footer={
          <>
            <Button variant="ghost" onClick={() => setRemoving(null)}>
              Cancel
            </Button>
            <Button variant="danger" busy={remove.isPending} onClick={() => removing && remove.mutate(removing.id)}>
              Delete root
            </Button>
          </>
        }
      >
        <p className="font-mono text-sm wrap-anywhere">{removing?.path}</p>
      </Dialog>
    </div>
  );
}
