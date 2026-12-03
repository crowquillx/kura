import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, ApiError } from "../api/client";
import { profilesQuery, qk } from "../api/queries";
import type { ArrSource, ArrSourceTest, ItemList, SonarrImportInput, SonarrImportPreview, SonarrImportResult, SonarrImportRow, SonarrImportStatus } from "../api/types";
import { Badge, Button, Card, CardHeader, Checkbox, EmptyState, ErrorState, Field, Input, Loading, Select, type Tone } from "../ui/primitives";
import { toast } from "../ui/Toast";

const arrSourcesQuery = {
  queryKey: ["arr-sources"] as const,
  queryFn: ({ signal }: { signal: AbortSignal }) => api.get<ItemList<ArrSource>>("/arr-sources", { signal }),
};

/** What a row's status means, in the words the table shows. */
export const IMPORT_STATUS: Record<SonarrImportStatus, { label: string; tone: Tone }> = {
  new: { label: "new", tone: "ok" },
  already_monitored: { label: "already monitored", tone: "neutral" },
  owned_elsewhere: { label: "in a reference library", tone: "warn" },
  no_profile: { label: "no profile", tone: "warn" },
  unmapped: { label: "unmapped", tone: "danger" },
  ambiguous: { label: "ambiguous", tone: "danger" },
};

function SourceRow({ source }: { source: ArrSource }) {
  const test = useMutation({ mutationFn: () => api.post<ArrSourceTest>("/arr-sources/{id}/test", { params: { id: source.id } }) });
  return (
    <tr data-testid={`arr-source-${source.name}`}>
      <td className="font-medium">{source.name}</td>
      <td className="text-muted">{source.kind}</td>
      <td>{source.api_key_set ? <Badge tone="ok">key set</Badge> : <Badge tone="warn">no key</Badge>}</td>
      <td className="text-muted tnum">{source.linked_profiles ?? 0}</td>
      <td>
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" busy={test.isPending} onClick={() => test.mutate()}>
            Test
          </Button>
          {test.data ? (
            test.data.ok ? (
              <span className="text-xs text-ok" data-testid="arr-test-result">
                {test.data.app_name} {test.data.version} answers
              </span>
            ) : (
              <span className="text-xs text-danger" data-testid="arr-test-result">
                {test.data.detail || test.data.code}
              </span>
            )
          ) : null}
        </div>
      </td>
    </tr>
  );
}

/**
 * Registers a Sonarr instance (POST /arr-sources). The API key is
 * write-only: it is sent once and never shown again. The server checks the
 * address and the name; a connection test runs after the save.
 */
export function ArrSourceForm({ onSaved, onCancel }: { onSaved?: (s: ArrSource) => void; onCancel?: (() => void) | undefined }) {
  const client = useQueryClient();
  const [name, setName] = useState("sonarr");
  const [baseUrl, setBaseUrl] = useState("");
  const [apiKey, setApiKey] = useState("");
  const [profile, setProfile] = useState("");
  const save = useMutation({
    mutationFn: () =>
      api.post<ArrSource>("/arr-sources", {
        body: { name: name.trim(), kind: "sonarr", base_url: baseUrl.trim(), api_key: apiKey, ...(profile.trim() ? { profile: profile.trim() } : {}) },
      }),
    onSuccess: (saved) => {
      toast.ok(`${saved.name} added`);
      setApiKey("");
      void client.invalidateQueries({ queryKey: arrSourcesQuery.queryKey });
      onSaved?.(saved);
    },
  });
  const fields = save.error instanceof ApiError ? save.error.fields : {};
  const other = save.error && Object.keys(fields).length === 0 ? (save.error instanceof Error ? save.error.message : "The instance was not added.") : fields.arr_source;
  return (
    <form
      aria-label="Add Sonarr instance"
      className="grid gap-3 sm:grid-cols-2"
      onSubmit={(e) => {
        e.preventDefault();
        save.mutate();
      }}
    >
      <Field label="Name" hint="How Kura names it; letters, digits, space, . _ -" error={fields.name}>
        {(a) => <Input {...a} value={name} onChange={(e) => setName(e.target.value)} required maxLength={64} autoComplete="off" />}
      </Field>
      <Field label="Address" hint="Sonarr's base address, e.g. http://sonarr:8989" error={fields.base_url}>
        {(a) => <Input {...a} type="url" inputMode="url" value={baseUrl} onChange={(e) => setBaseUrl(e.target.value)} required placeholder="http://sonarr:8989" autoComplete="off" spellCheck={false} className="font-mono" />}
      </Field>
      <Field label="API key" hint="Sonarr → Settings → General. Stored encrypted and never shown again." error={fields.api_key}>
        {(a) => <Input {...a} type="password" value={apiKey} onChange={(e) => setApiKey(e.target.value)} required autoComplete="new-password" spellCheck={false} />}
      </Field>
      <Field label="Profile to sync (optional)" hint="The Sonarr quality profile a sync takes when it names none: its name or its ID." error={fields.profile}>
        {(a) => <Input {...a} value={profile} onChange={(e) => setProfile(e.target.value)} maxLength={256} autoComplete="off" />}
      </Field>
      {other ? (
        <p role="alert" className="text-sm text-danger sm:col-span-2">
          {other}
        </p>
      ) : null}
      <div className="flex flex-wrap items-center gap-2 sm:col-span-2">
        <Button type="submit" variant="primary" busy={save.isPending}>
          Add instance
        </Button>
        {onCancel ? (
          <Button variant="ghost" onClick={onCancel}>
            Cancel
          </Button>
        ) : null}
        <span className="text-xs text-muted">Kura only reads from Sonarr: profiles and series. It never changes anything there.</span>
      </div>
    </form>
  );
}

/** The registered Sonarr instances. The key is write-only and never shown. */
export function ArrSources() {
  const q = useQuery(arrSourcesQuery);
  const [adding, setAdding] = useState(false);
  if (q.isPending) return <Loading />;
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  const items = q.data.items;
  const showForm = adding || items.length === 0;
  return (
    <div className="flex flex-col gap-4">
      <Card>
        <CardHeader
          title="Arr sources"
          description="Sonarr instances Kura reads: quality profiles to score with, and series to import as monitors. Kura never writes to them."
          actions={
            !showForm ? (
              <Button size="sm" onClick={() => setAdding(true)}>
                Add Sonarr instance
              </Button>
            ) : null
          }
        />
        {showForm ? (
          <div className="border-b border-line p-4">
            <h3 className="mb-3 text-sm font-semibold">Add Sonarr instance</h3>
            <ArrSourceForm onSaved={() => setAdding(false)} onCancel={items.length > 0 ? () => setAdding(false) : undefined} />
          </div>
        ) : null}
        {items.length === 0 ? (
          <p className="p-4 text-xs text-muted">
            None yet. The command line can also register one: <code>kura arr add --name sonarr --url … --api-key-file …</code>.
          </p>
        ) : (
          <table className="rtable" data-testid="arr-sources-table">
            <thead>
              <tr>
                <th>Name</th>
                <th>Kind</th>
                <th>API key</th>
                <th>Synced profiles</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {items.map((s) => (
                <SourceRow key={s.id} source={s} />
              ))}
            </tbody>
          </table>
        )}
      </Card>
      {items.length > 0 ? <SonarrImport sources={items} /> : null}
    </div>
  );
}

function rowsSelected(rows: SonarrImportRow[]): Set<string> {
  return new Set(rows.filter((r) => r.suggested).map((r) => r.key));
}

/** The import from Sonarr: a dry run, a table of rows to tick, and an apply that creates only the ticked monitors. */
export function SonarrImport({ sources }: { sources: ArrSource[] }) {
  const client = useQueryClient();
  const profiles = useQuery(profilesQuery);
  const [sourceID, setSourceID] = useState(sources[0]?.id ?? 0);
  const [filter, setFilter] = useState<"anime" | "all">("anime");
  const [tag, setTag] = useState("");
  const [profileID, setProfileID] = useState(0);
  const [mode, setMode] = useState<"all" | "missing">("all");
  const [search, setSearch] = useState(false);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [result, setResult] = useState<SonarrImportResult | null>(null);

  const options = (): SonarrImportInput => ({ filter, mode, ...(tag.trim() ? { tag: tag.trim() } : {}), ...(profileID ? { profile_id: profileID } : {}) });
  const preview = useMutation({
    mutationFn: () => api.post<SonarrImportPreview>("/arr-sources/{id}/import/preview", { params: { id: sourceID }, body: options() }),
    onSuccess: (p) => setSelected(rowsSelected(p.rows)),
    onError: (e) => toast.error("The preview failed", e),
  });
  const apply = useMutation({
    mutationFn: () => api.post<SonarrImportResult>("/arr-sources/{id}/import", { params: { id: sourceID }, body: { ...options(), keys: [...selected], search } }),
    onSuccess: (r) => {
      setResult(r);
      toast.ok(`${r.created} ${r.created === 1 ? "monitor" : "monitors"} created`);
      void client.invalidateQueries({ queryKey: qk.monitors });
      preview.mutate();
    },
    onError: (e) => toast.error("The import failed", e),
  });
  // A changed option makes the shown preview stale.
  const change =
    <V,>(set: (v: V) => void) =>
    (v: V) => {
      set(v);
      preview.reset();
      setResult(null);
    };

  const rows = preview.data?.rows ?? [];
  const toggle = (key: string) =>
    setSelected((s) => {
      const next = new Set(s);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  return (
    <Card>
      <CardHeader
        title="Import from Sonarr"
        description="Maps each Sonarr series and its seasons to AniDB anime through the mapping datasets and proposes one monitor per anime. The preview writes nothing; Apply creates only the ticked rows, and never changes a monitor that exists."
      />
      <form
        aria-label="Sonarr import"
        className="grid gap-3 p-4 sm:grid-cols-2 lg:grid-cols-5"
        onSubmit={(e) => {
          e.preventDefault();
          preview.mutate();
        }}
      >
        <Field label="Source">
          {(a) => (
            <Select {...a} value={sourceID} onChange={(e) => change(setSourceID)(Number(e.target.value))}>
              {sources.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
            </Select>
          )}
        </Field>
        <Field label="Series">
          {(a) => (
            <Select {...a} value={filter} onChange={(e) => change(setFilter)(e.target.value as "anime" | "all")}>
              <option value="anime">Series type anime</option>
              <option value="all">All series</option>
            </Select>
          )}
        </Field>
        <Field label="Sonarr tag" hint="Only series with this tag.">
          {(a) => <Input {...a} value={tag} maxLength={256} placeholder="any" onChange={(e) => change(setTag)(e.target.value)} />}
        </Field>
        <Field label="Kura profile" hint="For series whose Sonarr profile no Kura profile is synced from.">
          {(a) => (
            <Select {...a} value={profileID} onChange={(e) => change(setProfileID)(Number(e.target.value))}>
              <option value={0}>None</option>
              {(profiles.data?.items ?? []).map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </Select>
          )}
        </Field>
        <Field label="Mode" hint="For anime of a monitored season; the others get none.">
          {(a) => (
            <Select {...a} value={mode} onChange={(e) => change(setMode)(e.target.value as "all" | "missing")}>
              <option value="all">all</option>
              <option value="missing">missing</option>
            </Select>
          )}
        </Field>
        <div className="sm:col-span-2 lg:col-span-5">
          <Button type="submit" busy={preview.isPending}>
            Preview
          </Button>
        </div>
      </form>
      {preview.data ? (
        <>
          <p className="border-t border-line px-4 py-2 text-xs text-faint" data-testid="import-summary">
            {preview.data.considered} of {preview.data.series} series considered · {rows.length} rows · {selected.size} ticked
          </p>
          {rows.length === 0 ? (
            <EmptyState title="Nothing to import">No series passed the filter.</EmptyState>
          ) : (
            <div className="overflow-x-auto">
              <table className="rtable" data-testid="import-table">
                <thead>
                  <tr>
                    <th>
                      <span className="sr-only">Import</span>
                    </th>
                    <th>Sonarr series</th>
                    <th>Seasons</th>
                    <th>AniDB anime</th>
                    <th>Mode</th>
                    <th>Profile</th>
                    <th>Status</th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((r) => {
                    const st = IMPORT_STATUS[r.status];
                    const name = r.aid ? `${r.title} → ${r.anime_title || `AniDB ${r.aid}`}` : r.title;
                    return (
                      <tr key={r.key} data-testid={`import-row-${r.key}`}>
                        <td>
                          <Checkbox label={<span className="sr-only">Import {name}</span>} checked={selected.has(r.key)} disabled={r.status !== "new"} onChange={() => toggle(r.key)} />
                        </td>
                        <td>
                          <span className="font-medium">{r.title}</span>
                          <span className="block text-xs text-faint">
                            TVDB {r.tvdb_id} · {r.series_type} · {r.monitored ? "monitored" : "unmonitored"}
                          </span>
                        </td>
                        <td className="tnum text-muted">{r.seasons.length ? r.seasons.join(", ") : "–"}</td>
                        <td>{r.aid ? <span>{r.anime_title || "untitled"} <span className="text-xs text-faint">AniDB {r.aid}</span></span> : "–"}</td>
                        <td>{r.mode}</td>
                        <td className="text-muted">{r.profile_name || "–"}</td>
                        <td>
                          <Badge tone={st.tone} title={r.reason}>
                            {st.label}
                          </Badge>
                          {r.reason && r.status !== "new" ? <span className="block max-w-[40ch] text-xs text-faint">{r.reason}</span> : null}
                          {r.problems.map((p) => (
                            <span key={`${p.season}${p.code}`} className="block max-w-[40ch] text-xs text-warn">
                              Season {p.season}: {p.message}
                            </span>
                          ))}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
          <div className="flex flex-wrap items-center gap-4 border-t border-line p-4">
            <Checkbox label="Search each new monitor" checked={search} onChange={(e) => setSearch(e.target.checked)} />
            <Button variant="primary" busy={apply.isPending} disabled={selected.size === 0} onClick={() => apply.mutate()}>
              Apply {selected.size} {selected.size === 1 ? "row" : "rows"}
            </Button>
            {result && result.skipped.length > 0 ? (
              <span className="text-xs text-warn" data-testid="import-skipped">
                Skipped, no longer new: {result.skipped.join(", ")}
              </span>
            ) : null}
          </div>
        </>
      ) : null}
    </Card>
  );
}
