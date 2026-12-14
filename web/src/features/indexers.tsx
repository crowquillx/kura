import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useState } from "react";
import { api, ApiError } from "../api/client";
import { indexerCapsQuery, indexersQuery, qk } from "../api/queries";
import type { Indexer, IndexerCaps, IndexerInput, IndexerKind, IndexerTest } from "../api/types";
import { num, relative } from "../lib/format";
import { Dialog } from "../ui/Dialog";
import { IconCheck, IconPlus, IconTrash, IconX } from "../ui/icons";
import { Badge, Button, Checkbox, DefList, EmptyState, ErrorState, Field, Input, Loading, Select } from "../ui/primitives";
import { toast } from "../ui/Toast";

const KIND: Record<IndexerKind, { name: string; url: string; urlHint: string; keyHint: string; keyRequired: boolean }> = {
  prowlarr: {
    name: "Prowlarr",
    url: "http://prowlarr.internal:9696",
    urlHint: "The address of the Prowlarr instance. Kura searches every indexer it manages.",
    keyHint: "Prowlarr's API key (Settings → General). Required.",
    keyRequired: true,
  },
  torznab: {
    name: "Torznab",
    url: "https://indexer.example/api",
    urlHint: "The Torznab endpoint of one torrent indexer, without the query string.",
    keyHint: "The indexer's API key, if it asks for one.",
    keyRequired: false,
  },
  newznab: {
    name: "Newznab",
    url: "https://indexer.example/api",
    urlHint: "The Newznab endpoint of one usenet indexer, without the query string.",
    keyHint: "The indexer's API key, if it asks for one.",
    keyRequired: false,
  },
};

/** "5070, 5000" → [5070, 5000]; null when a part is not a positive number. */
export function parseCategories(text: string): number[] | null {
  const parts = text
    .split(/[\s,]+/)
    .map((s) => s.trim())
    .filter(Boolean);
  const out: number[] = [];
  for (const p of parts) {
    if (!/^[1-9]\d*$/.test(p)) return null;
    out.push(Number(p));
  }
  return out;
}

/** What an indexer says it can do. */
export function CapabilitiesView({ caps }: { caps: IndexerCaps }) {
  const upstream = caps.indexers ?? [];
  return (
    <div className="flex flex-col gap-3" data-testid="indexer-capabilities">
      <DefList
        items={[
          ["Search", caps.search_available ? "available" : "not available"],
          ["TV search parameters", (caps.tv_search_params ?? []).length > 0 ? <code key="p">{(caps.tv_search_params ?? []).join(", ")}</code> : <span className="text-faint">none</span>],
          ["Results per request", <span key="l" className="tnum">{`${num(caps.limit_default)} by default, ${num(caps.limit_max)} at most`}</span>],
          ["RSS feed", caps.rss ? "yes" : "no"],
          [
            "Categories",
            (caps.categories ?? []).length > 0 ? (
              <span key="c" className="tnum wrap-anywhere">
                {(caps.categories ?? []).join(", ")}
              </span>
            ) : (
              <span className="text-faint">none listed</span>
            ),
          ],
        ]}
      />
      {upstream.length > 0 ? (
        <div className="rounded-md border border-line">
          <table className="rtable">
            <thead>
              <tr>
                <th>Indexer behind it</th>
                <th>Protocol</th>
                <th>Privacy</th>
                <th>State</th>
              </tr>
            </thead>
            <tbody>
              {upstream.map((u) => (
                <tr key={u.id}>
                  <td data-label="Indexer" className="font-medium">
                    {u.name}
                  </td>
                  <td data-label="Protocol">{u.protocol}</td>
                  <td data-label="Privacy">{u.privacy || "–"}</td>
                  <td data-label="State">
                    <Badge tone={u.enabled ? "ok" : "neutral"}>{u.enabled ? "enabled" : "disabled"}</Badge>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}
    </div>
  );
}

/** The outcome of a connection test. `ok: false` is a test that ran and failed. */
export function IndexerTestResult({ result }: { result: IndexerTest }) {
  return (
    <div role="status" className="rounded-md border border-line bg-raised p-3 text-sm" data-testid="indexer-test">
      <p className="flex flex-wrap items-center gap-2 font-medium">
        {result.ok ? <IconCheck className="text-ok" /> : <IconX className="text-danger" />}
        {result.ok ? "The indexer answered" : "The test failed"}
        {result.code ? (
          <Badge tone="danger">
            <code>{result.code}</code>
          </Badge>
        ) : null}
      </p>
      {result.detail ? <p className="mt-1 text-muted wrap-anywhere">{result.detail}</p> : null}
      {result.capabilities ? (
        <div className="mt-3">
          <CapabilitiesView caps={result.capabilities} />
        </div>
      ) : null}
      {result.ok ? <p className="mt-2 text-xs text-faint">A pass shows the address and the key work. It does not show that a search finds anything.</p> : null}
    </div>
  );
}

export interface IndexerFormProps {
  indexer?: Indexer | undefined;
  onSaved?: (i: Indexer) => void;
  onCancel?: (() => void) | undefined;
}

export function IndexerForm({ indexer, onSaved, onCancel }: IndexerFormProps) {
  const client = useQueryClient();
  const [kind, setKind] = useState<IndexerKind>(indexer?.kind ?? "prowlarr");
  const [name, setName] = useState(indexer?.name ?? "");
  const [baseUrl, setBaseUrl] = useState(indexer?.base_url ?? "");
  const [apiKey, setApiKey] = useState("");
  const [enabled, setEnabled] = useState(indexer?.enabled ?? true);
  const [rss, setRss] = useState(indexer?.rss ?? true);
  const [priority, setPriority] = useState(String(indexer?.priority ?? 0));
  const [rate, setRate] = useState(String(indexer?.rate_per_minute ?? 30));
  const [categories, setCategories] = useState((indexer?.categories ?? []).join(", "));
  const k = KIND[kind];
  const cats = parseCategories(categories);

  const save = useMutation({
    mutationFn: () => {
      const body: IndexerInput = { name: name.trim(), kind, base_url: baseUrl.trim(), enabled, rss, priority: Number(priority) || 0, rate_per_minute: Number(rate) || 0, categories: cats ?? [] };
      // The key is write-only: an empty value keeps the stored one.
      if (apiKey !== "") body.api_key = apiKey;
      return indexer ? api.patch<Indexer>("/indexers/{id}", { params: { id: indexer.id }, body }) : api.post<Indexer>("/indexers", { body });
    },
    onSuccess: (saved) => {
      toast.ok(indexer ? "Indexer saved" : "Indexer added", saved.name);
      setApiKey("");
      void client.invalidateQueries({ queryKey: qk.indexers });
      void client.invalidateQueries({ queryKey: qk.rss });
      onSaved?.(saved);
    },
  });
  const fields = save.error instanceof ApiError ? save.error.fields : {};
  // The server reports a problem it cannot pin on one field under "indexer".
  const known = ["name", "base_url", "api_key", "rate_per_minute", "categories", "kind", "indexer"];
  const other = save.error && !Object.keys(fields).some((f) => known.includes(f)) ? save.error : null;

  function submit(e: FormEvent) {
    e.preventDefault();
    if (cats !== null) save.mutate();
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-3" aria-label={indexer ? `Edit indexer ${indexer.name}` : "Add indexer"}>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Kind" hint={kind === "prowlarr" ? "One Prowlarr stands for every indexer it manages." : kind === "torznab" ? "One torrent indexer, asked directly." : "One usenet indexer, asked directly."} error={fields.kind}>
          {(a) => (
            <Select {...a} value={kind} onChange={(e) => setKind(e.target.value as IndexerKind)}>
              {(Object.keys(KIND) as IndexerKind[]).map((v) => (
                <option key={v} value={v}>
                  {KIND[v].name}
                </option>
              ))}
            </Select>
          )}
        </Field>
        <Field label="Name" hint="Letters, digits, space, . _ -" error={fields.name}>
          {(a) => <Input {...a} value={name} onChange={(e) => setName(e.target.value)} required maxLength={64} autoComplete="off" data-autofocus="" />}
        </Field>
      </div>
      <Field label={kind === "prowlarr" ? "Prowlarr URL" : `${k.name} URL`} hint={k.urlHint} error={fields.base_url ?? fields.indexer}>
        {(a) => <Input {...a} type="url" value={baseUrl} onChange={(e) => setBaseUrl(e.target.value)} placeholder={k.url} required autoComplete="off" className="font-mono" />}
      </Field>
      <Field
        label="API key"
        hint={
          <>
            <span data-testid="api-key-state">{indexer?.api_key_set ? "A key is set. Leave empty to keep it." : "No key is set."}</span> {k.keyHint} It is write-only: Kura never shows it again.
          </>
        }
        error={fields.api_key}
      >
        {(a) => <Input {...a} type="password" value={apiKey} onChange={(e) => setApiKey(e.target.value)} autoComplete="off" required={k.keyRequired && !indexer?.api_key_set} placeholder={indexer?.api_key_set ? "••••••••" : ""} />}
      </Field>
      <div className="grid gap-3 sm:grid-cols-3">
        <Field label="Categories" hint={kind === "newznab" ? "Newznab category numbers, for example 5070 for anime. Empty asks for all." : "Torznab category numbers, for example 5070 for anime. Empty asks for all."} error={cats === null ? "Positive numbers separated by commas." : fields.categories} className="sm:col-span-1">
          {(a) => <Input {...a} value={categories} onChange={(e) => setCategories(e.target.value)} inputMode="numeric" placeholder="5070" className="tnum" />}
        </Field>
        <Field label="Requests per minute" hint="1 to 600. Kura never asks faster." error={fields.rate_per_minute}>
          {(a) => <Input {...a} type="number" min={1} max={600} step={1} value={rate} onChange={(e) => setRate(e.target.value)} className="tnum" />}
        </Field>
        <Field label="Priority" hint="Higher is asked first.">
          {(a) => <Input {...a} type="number" step={1} value={priority} onChange={(e) => setPriority(e.target.value)} className="tnum" />}
        </Field>
      </div>
      <div className="grid gap-2 sm:grid-cols-2">
        <Checkbox label="Enabled" hint="Used for searches." checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
        <Checkbox label="Read its RSS feed" hint="New releases are judged against every monitor at each RSS sync." checked={rss} onChange={(e) => setRss(e.target.checked)} />
      </div>
      {other ? <ErrorState error={other} title="The indexer was not saved" /> : null}
      <div className="flex justify-end gap-2">
        {onCancel ? (
          <Button variant="ghost" onClick={onCancel}>
            Cancel
          </Button>
        ) : null}
        <Button type="submit" variant="primary" busy={save.isPending}>
          {indexer ? "Save" : "Add indexer"}
        </Button>
      </div>
    </form>
  );
}

export function useIndexerTest() {
  return useMutation({
    mutationFn: (id: number) => api.post<IndexerTest>("/indexers/{id}/test", { params: { id } }),
    onError: (e) => toast.error("The test could not run", e),
  });
}

function CapabilitiesDialog({ indexer, onClose }: { indexer: Indexer; onClose: () => void }) {
  const q = useQuery(indexerCapsQuery(indexer.id));
  return (
    <Dialog open onClose={onClose} title={`Capabilities of ${indexer.name}`} description="Read from the indexer now.">
      {q.isPending ? <Loading /> : q.isError ? <ErrorState error={q.error} retry={() => void q.refetch()} title="The capabilities could not be read" /> : <CapabilitiesView caps={q.data} />}
    </Dialog>
  );
}

/** Settings → Indexers: list, create, edit, delete, test, capabilities. */
export function IndexerManager() {
  const client = useQueryClient();
  const q = useQuery(indexersQuery);
  const [editing, setEditing] = useState<Indexer | "new" | null>(null);
  const [removing, setRemoving] = useState<Indexer | null>(null);
  const [caps, setCaps] = useState<Indexer | null>(null);
  const [tests, setTests] = useState<Record<number, IndexerTest>>({});
  const test = useIndexerTest();
  const remove = useMutation({
    mutationFn: (id: number) => api.delete("/indexers/{id}", { params: { id } }),
    onSuccess: () => {
      toast.ok("Indexer deleted");
      setRemoving(null);
      void client.invalidateQueries({ queryKey: qk.indexers });
      void client.invalidateQueries({ queryKey: qk.rss });
    },
    onError: (e) => toast.error("The indexer was not deleted", e),
  });

  if (q.isPending) return <Loading />;
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  const items = q.data.items;
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="max-w-[70ch] text-sm text-muted">Where Kura looks for releases. Every enabled indexer is asked for every search.</p>
        <Button icon={<IconPlus />} onClick={() => setEditing("new")}>
          Add indexer
        </Button>
      </div>
      {items.length === 0 ? (
        <EmptyState title="No indexers">Add a Prowlarr instance, or a Torznab or Newznab indexer. Without one a search finds nothing.</EmptyState>
      ) : (
        <ul className="flex flex-col gap-3">
          {items.map((i) => (
            <li key={i.id} className="rounded-lg border border-line bg-surface p-4" data-testid={`indexer-${i.name}`}>
              <div className="flex flex-wrap items-start justify-between gap-3">
                <div className="min-w-0">
                  <p className="flex flex-wrap items-center gap-2">
                    <span className="font-semibold">{i.name}</span>
                    <Badge tone="accent">{KIND[i.kind]?.name ?? i.kind}</Badge>
                    <Badge tone={i.enabled ? "ok" : "neutral"}>{i.enabled ? "enabled" : "disabled"}</Badge>
                    {i.rss ? <Badge tone="info">RSS</Badge> : null}
                    <Badge tone={i.api_key_set ? "neutral" : "warn"}>{i.api_key_set ? "API key set" : "API key not set"}</Badge>
                  </p>
                  <p className="mt-1 font-mono text-xs text-muted wrap-anywhere">{i.base_url}</p>
                  <p className="mt-1 text-xs text-faint">
                    <span className="tnum">{i.rate_per_minute}</span> requests a minute · priority <span className="tnum">{i.priority}</span>
                    {(i.categories ?? []).length > 0 ? <> · categories <span className="tnum">{(i.categories ?? []).join(", ")}</span></> : null}
                    {i.rss ? <> · RSS read {relative(i.rss_last_at)}</> : null}
                  </p>
                  {i.rss_last_error ? <p className="mt-1 text-xs text-danger wrap-anywhere">Last RSS error: {i.rss_last_error}</p> : null}
                </div>
                <div className="flex flex-wrap gap-2">
                  <Button size="sm" busy={test.isPending && test.variables === i.id} onClick={() => test.mutate(i.id, { onSuccess: (res) => setTests((t) => ({ ...t, [i.id]: res })) })}>
                    Test
                  </Button>
                  <Button size="sm" onClick={() => setCaps(i)}>
                    Capabilities
                  </Button>
                  <Button size="sm" onClick={() => setEditing(i)}>
                    Edit
                  </Button>
                  <Button size="sm" variant="danger" icon={<IconTrash size={14} />} onClick={() => setRemoving(i)}>
                    Delete
                  </Button>
                </div>
              </div>
              {tests[i.id] ? (
                <div className="mt-3">
                  <IndexerTestResult result={tests[i.id] as IndexerTest} />
                </div>
              ) : null}
            </li>
          ))}
        </ul>
      )}
      <Dialog open={editing !== null} onClose={() => setEditing(null)} title={editing === "new" ? "Add indexer" : `Edit ${editing?.name ?? ""}`}>
        {editing !== null ? <IndexerForm indexer={editing === "new" ? undefined : editing} onSaved={() => setEditing(null)} onCancel={() => setEditing(null)} /> : null}
      </Dialog>
      {caps ? <CapabilitiesDialog indexer={caps} onClose={() => setCaps(null)} /> : null}
      <Dialog
        open={removing !== null}
        onClose={() => setRemoving(null)}
        size="sm"
        title={`Delete ${removing?.name ?? ""}?`}
        description="Kura stops searching it and forgets its key. Acquisitions already made keep their history."
        footer={
          <>
            <Button variant="ghost" onClick={() => setRemoving(null)}>
              Cancel
            </Button>
            <Button variant="danger" busy={remove.isPending} onClick={() => removing && remove.mutate(removing.id)}>
              Delete indexer
            </Button>
          </>
        }
      >
        <p className="font-mono text-sm wrap-anywhere">{removing?.base_url}</p>
      </Dialog>
    </div>
  );
}
