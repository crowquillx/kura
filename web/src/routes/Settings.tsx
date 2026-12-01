import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { getRouteApi } from "@tanstack/react-router";
import { type FormEvent, useState } from "react";
import { api, ApiError } from "../api/client";
import { apiKeysQuery, qk, settingsQuery } from "../api/queries";
import type { ApiKey, ApiKeyCreated, SettingEntry, Settings } from "../api/types";
import { BackendManager } from "../features/backends";
import { DatasetImports, DatasetStatus } from "../features/datasets";
import { IndexerManager } from "../features/indexers";
import { MediaServerSettings } from "../features/mediaServer";
import { PresentationManager } from "../features/presentations";
import { QualityProfiles } from "../features/quality/profiles";
import { SeaDexSettings } from "../features/seadex";
import { RootManager } from "../features/storage";
import { cx, dateTime, humanize, relative } from "../lib/format";
import { type ThemeChoice, useTheme } from "../lib/theme";
import { SETTINGS_SECTIONS, type SettingsSection } from "../router";
import { Dialog } from "../ui/Dialog";
import { IconCheck, IconCopy, IconMonitor, IconMoon, IconPlus, IconSun, IconTrash } from "../ui/icons";
import { Badge, Button, Card, CardHeader, Checkbox, EmptyState, ErrorState, Field, IconButton, Input, Loading, PageHeader } from "../ui/primitives";
import { Tabs } from "../ui/Tabs";
import { toast } from "../ui/Toast";

const route = getRouteApi("/app/settings/$section");

const LABELS: Record<SettingsSection, string> = {
  storage: "Storage roots",
  presentations: "Presentations",
  datasets: "Datasets",
  "media-server": "Media server",
  indexers: "Indexers",
  backends: "Download backends",
  quality: "Quality profiles",
  general: "General",
  "api-keys": "API keys",
  account: "Account",
  appearance: "Appearance",
};

/* ---------- General: typed settings ---------- */

interface PathPair {
  From: string;
  To: string;
}

function asPairs(v: unknown): PathPair[] {
  if (!Array.isArray(v)) return [];
  return v.map((x) => {
    const o = (x ?? {}) as Record<string, unknown>;
    return { From: String(o.From ?? o.from ?? ""), To: String(o.To ?? o.to ?? "") };
  });
}

function same(a: unknown, b: unknown): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

function SettingControl({ name, entry, value, onChange, error }: { name: string; entry: SettingEntry; value: unknown; onChange: (v: unknown) => void; error: string | undefined }) {
  const title = humanize(name.split(".").slice(1).join(" ") || name);
  const group = name.split(".")[0] ?? "";
  const isDefault = same(value, entry.default);
  const reset = isDefault ? null : (
    <button type="button" className="text-xs text-accent underline underline-offset-2" onClick={() => onChange(entry.default)}>
      Reset to default
    </button>
  );
  if (entry.type === "bool") {
    return (
      <div className="flex flex-col gap-1" data-setting={name}>
        <Checkbox label={<><span className="text-faint">{humanize(group)} · </span>{title}</>} hint={entry.description} checked={value === true} onChange={(e) => onChange(e.target.checked)} />
        {error ? <p className="pl-6 text-xs text-danger">{error}</p> : null}
        <div className="pl-6">{reset}</div>
      </div>
    );
  }
  if (entry.type === "path_map") {
    const pairs = asPairs(value);
    return (
      <fieldset className="flex flex-col gap-2" data-setting={name}>
        <legend className="text-xs font-medium text-muted">
          <span className="text-faint">{humanize(group)} · </span>
          {title}
        </legend>
        <p className="text-xs text-faint">{entry.description}</p>
        {pairs.map((p, i) => (
          <div key={i} className="flex items-center gap-2">
            <Input aria-label={`${title} ${i + 1}: from`} value={p.From} placeholder="/data/media" className="font-mono" onChange={(e) => onChange(pairs.map((x, j) => (j === i ? { ...x, From: e.target.value } : x)))} />
            <span aria-hidden="true" className="text-faint">→</span>
            <Input aria-label={`${title} ${i + 1}: to`} value={p.To} placeholder="/mnt/remote" className="font-mono" onChange={(e) => onChange(pairs.map((x, j) => (j === i ? { ...x, To: e.target.value } : x)))} />
            <IconButton label={`Remove ${title} ${i + 1}`} onClick={() => onChange(pairs.filter((_, j) => j !== i))}>
              <IconTrash />
            </IconButton>
          </div>
        ))}
        {error ? <p className="text-xs text-danger">{error}</p> : null}
        <div className="flex items-center gap-3">
          <Button size="sm" icon={<IconPlus />} onClick={() => onChange([...pairs, { From: "", To: "" }])}>
            Add translation
          </Button>
          {reset}
        </div>
      </fieldset>
    );
  }
  if (entry.type === "url") {
    return (
      <div data-setting={name}>
        <Field label={`${humanize(group)} · ${title}`} hint={<>{entry.description} An http or https address. Default <code>{String(entry.default)}</code>.</>} error={error}>
          {(a) => <Input {...a} type="url" inputMode="url" value={typeof value === "string" ? value : ""} onChange={(e) => onChange(e.target.value.trim())} placeholder={typeof entry.default === "string" ? entry.default : "https://"} autoComplete="off" spellCheck={false} className="max-w-xl font-mono" />}
        </Field>
        <div className="mt-1">{reset}</div>
      </div>
    );
  }
  if (entry.type === "int" || entry.type === "number") {
    return (
      <div data-setting={name}>
        <Field label={`${humanize(group)} · ${title}`} hint={<>{entry.description} Default {String(entry.default)}.</>} error={error}>
          {(a) => (
            <Input
              {...a}
              type="number"
              step={entry.type === "int" ? 1 : "any"}
              value={typeof value === "number" && !Number.isNaN(value) ? value : ""}
              onChange={(e) => onChange(e.target.value === "" ? NaN : Number(e.target.value))}
              className="max-w-40 tnum"
            />
          )}
        </Field>
        <div className="mt-1">{reset}</div>
      </div>
    );
  }
  return (
    <div data-setting={name}>
      <Field label={`${humanize(group)} · ${title}`} hint={entry.description} error={error}>
        {(a) => <Input {...a} value={typeof value === "string" ? value : JSON.stringify(value)} onChange={(e) => onChange(e.target.value)} />}
      </Field>
      <div className="mt-1">{reset}</div>
    </div>
  );
}

function GeneralForm({ data }: { data: Settings }) {
  const client = useQueryClient();
  const [draft, setDraft] = useState<Record<string, unknown>>({});
  const names = Object.keys(data.settings).sort();
  const changed = Object.entries(draft).filter(([k, v]) => !same(v, data.settings[k]?.value));
  const save = useMutation({
    mutationFn: () => api.patch<Settings>("/settings", { body: Object.fromEntries(changed) }),
    onSuccess: (next) => {
      client.setQueryData(qk.settings, next);
      setDraft({});
      toast.ok("Settings saved");
    },
  });
  const fields = save.error instanceof ApiError ? save.error.fields : {};
  const other = save.error && Object.keys(fields).length === 0 ? save.error : null;
  const invalid = changed.some(([, v]) => typeof v === "number" && Number.isNaN(v));
  function submit(e: FormEvent) {
    e.preventDefault();
    save.mutate();
  }
  return (
    <form onSubmit={submit} aria-label="General settings">
      <Card>
        <div className="flex flex-col divide-y divide-line">
          {names.map((name) => {
            const entry = data.settings[name];
            if (!entry) return null;
            return (
              <div key={name} className="p-4">
                <SettingControl name={name} entry={entry} value={name in draft ? draft[name] : entry.value} onChange={(v) => setDraft({ ...draft, [name]: v })} error={fields[name]} />
              </div>
            );
          })}
        </div>
        <div className="flex flex-wrap items-center justify-end gap-3 border-t border-line p-4">
          {other ? <p className="mr-auto text-sm text-danger">{other instanceof Error ? other.message : "The settings were not saved."}</p> : null}
          <span className="text-xs text-faint tnum">{changed.length === 0 ? "No changes" : `${changed.length} unsaved change${changed.length === 1 ? "" : "s"}`}</span>
          <Button variant="ghost" disabled={changed.length === 0} onClick={() => setDraft({})}>
            Discard
          </Button>
          <Button type="submit" variant="primary" disabled={changed.length === 0 || invalid} busy={save.isPending}>
            Save changes
          </Button>
        </div>
      </Card>
    </form>
  );
}

function General() {
  const q = useQuery(settingsQuery);
  if (q.isPending) return <Loading />;
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  return <GeneralForm data={q.data} />;
}

/* ---------- API keys ---------- */

function CopyButton({ text }: { text: string }) {
  const [copied, setCopied] = useState(false);
  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      toast.error("The browser refused to copy", new Error("Select the key and copy it by hand."));
    }
  }
  return (
    <Button icon={copied ? <IconCheck /> : <IconCopy />} onClick={() => void copy()}>
      {copied ? "Copied" : "Copy"}
    </Button>
  );
}

function ApiKeys() {
  const client = useQueryClient();
  const q = useQuery(apiKeysQuery);
  const [name, setName] = useState("");
  const [created, setCreated] = useState<ApiKeyCreated | null>(null);
  const [removing, setRemoving] = useState<ApiKey | null>(null);
  const create = useMutation({
    mutationFn: () => api.post<ApiKeyCreated>("/auth/api-keys", { body: { name: name.trim() } }),
    onSuccess: (k) => {
      setCreated(k);
      setName("");
      void client.invalidateQueries({ queryKey: qk.apiKeys });
    },
  });
  const remove = useMutation({
    mutationFn: (id: number) => api.delete("/auth/api-keys/{id}", { params: { id } }),
    onSuccess: () => {
      toast.ok("API key revoked");
      setRemoving(null);
      void client.invalidateQueries({ queryKey: qk.apiKeys });
    },
    onError: (e) => toast.error("The key was not revoked", e),
  });
  const fields = create.error instanceof ApiError ? create.error.fields : {};
  return (
    <div className="flex flex-col gap-4">
      <Card>
        <CardHeader title="Create an API key" description="For scripts and other programs. A key acts as you and is sent in the X-Api-Key header." />
        <form
          className="flex flex-wrap items-end gap-2 p-4"
          aria-label="Create API key"
          onSubmit={(e) => {
            e.preventDefault();
            create.mutate();
          }}
        >
          <Field label="Name" hint="What will use it." error={fields.name ?? (create.error && !fields.name ? (create.error instanceof Error ? create.error.message : undefined) : undefined)} className="min-w-48 flex-1 sm:max-w-sm">
            {(a) => <Input {...a} value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} autoComplete="off" />}
          </Field>
          <Button type="submit" variant="primary" busy={create.isPending} className="mb-5.5">
            Create key
          </Button>
        </form>
      </Card>

      <Card>
        <CardHeader title="Keys" />
        {q.isPending ? (
          <Loading />
        ) : q.isError ? (
          <div className="p-4">
            <ErrorState error={q.error} retry={() => void q.refetch()} />
          </div>
        ) : q.data.items.length === 0 ? (
          <EmptyState title="No API keys">Create one above when a script needs access.</EmptyState>
        ) : (
          <table className="rtable" data-testid="api-keys-table">
            <thead>
              <tr>
                <th>Name</th>
                <th>Prefix</th>
                <th>Created</th>
                <th>Last used</th>
                <th>
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {q.data.items.map((k) => (
                <tr key={k.id}>
                  <td data-label="Name" className="font-medium">
                    {k.name}
                    {k.revoked_at ? <Badge className="ml-2">revoked</Badge> : null}
                  </td>
                  <td data-label="Prefix">
                    <code>{k.prefix}…</code>
                  </td>
                  <td data-label="Created">{dateTime(k.created_at)}</td>
                  <td data-label="Last used">{relative(k.last_used_at)}</td>
                  <td data-label="">
                    <div className="flex justify-end">
                      <Button size="sm" variant="danger" icon={<IconTrash size={14} />} onClick={() => setRemoving(k)}>
                        Revoke
                      </Button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </Card>

      <Dialog
        open={created !== null}
        onClose={() => setCreated(null)}
        title="Copy the key now"
        description="It is shown only this once. Kura stores a hash and cannot show it again."
        footer={
          <Button variant="primary" onClick={() => setCreated(null)}>
            I have copied it
          </Button>
        }
      >
        {created ? (
          <div className="flex flex-col gap-3">
            <p className="text-sm text-muted">
              Key <strong className="text-fg">{created.name}</strong>
            </p>
            <div className="flex flex-wrap items-center gap-2">
              <code className="min-w-0 flex-1 select-all rounded-md border border-line bg-raised px-3 py-2 text-sm wrap-anywhere" data-testid="api-key-secret">
                {created.key}
              </code>
              <CopyButton text={created.key} />
            </div>
          </div>
        ) : null}
      </Dialog>
      <Dialog
        open={removing !== null}
        onClose={() => setRemoving(null)}
        size="sm"
        title={`Revoke ${removing?.name ?? ""}?`}
        description="Anything using this key stops working at once."
        footer={
          <>
            <Button variant="ghost" onClick={() => setRemoving(null)}>
              Cancel
            </Button>
            <Button variant="danger" busy={remove.isPending} onClick={() => removing && remove.mutate(removing.id)}>
              Revoke key
            </Button>
          </>
        }
      >
        <p className="text-sm">
          <code>{removing?.prefix}…</code>
        </p>
      </Dialog>
    </div>
  );
}

/* ---------- Account ---------- */

function Account() {
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [again, setAgain] = useState("");
  const mismatch = again !== "" && again !== next;
  const change = useMutation({
    mutationFn: () => api.post("/auth/password", { body: { current_password: current, new_password: next } }),
    onSuccess: () => {
      toast.ok("Password changed", "Every other session of this account was signed out.");
      setCurrent("");
      setNext("");
      setAgain("");
    },
  });
  const err = change.error;
  const fields = err instanceof ApiError ? err.fields : {};
  const wrong = err instanceof ApiError && err.code === "wrong_password" ? "The current password is wrong." : undefined;
  const other = err && !wrong && Object.keys(fields).length === 0 ? (err instanceof Error ? err.message : "The password was not changed.") : null;
  return (
    <Card>
      <CardHeader title="Change password" description="Other sessions of this account end. This one stays signed in. API keys are not revoked." />
      <form
        className="flex max-w-sm flex-col gap-3 p-4"
        aria-label="Change password"
        onSubmit={(e) => {
          e.preventDefault();
          if (!mismatch) change.mutate();
        }}
      >
        <Field label="Current password" error={wrong ?? fields.current_password}>
          {(a) => <Input {...a} type="password" value={current} onChange={(e) => setCurrent(e.target.value)} autoComplete="current-password" required />}
        </Field>
        <Field label="New password" hint="At least 10 characters, and not built from the username." error={fields.new_password ?? fields.password}>
          {(a) => <Input {...a} type="password" value={next} onChange={(e) => setNext(e.target.value)} autoComplete="new-password" required minLength={10} />}
        </Field>
        <Field label="New password again" error={mismatch ? "The passwords differ." : undefined}>
          {(a) => <Input {...a} type="password" value={again} onChange={(e) => setAgain(e.target.value)} autoComplete="new-password" required />}
        </Field>
        {other ? (
          <p role="alert" className="text-sm text-danger">
            {other}
          </p>
        ) : null}
        <div>
          <Button type="submit" variant="primary" busy={change.isPending} disabled={mismatch}>
            Change password
          </Button>
        </div>
      </form>
    </Card>
  );
}

/* ---------- Appearance ---------- */

const THEMES: [ThemeChoice, string, string, typeof IconSun][] = [
  ["system", "System", "Follow the device setting.", IconMonitor],
  ["dark", "Dark", "Always dark.", IconMoon],
  ["light", "Light", "Always light.", IconSun],
];

function Appearance() {
  const [theme, setTheme] = useTheme();
  return (
    <Card>
      <CardHeader title="Theme" description="Stored in this browser only." />
      <div role="radiogroup" aria-label="Theme" className="grid gap-3 p-4 sm:grid-cols-3">
        {THEMES.map(([value, label, hint, Icon]) => (
          <button
            key={value}
            type="button"
            role="radio"
            aria-checked={theme === value}
            onClick={() => setTheme(value)}
            className={cx("flex items-start gap-3 rounded-lg border p-3 text-left transition-colors", theme === value ? "border-accent bg-accent-soft" : "border-line hover:border-line-strong")}
          >
            <Icon className="mt-0.5 shrink-0" />
            <span>
              <span className="block text-sm font-medium">{label}</span>
              <span className="block text-xs text-muted">{hint}</span>
            </span>
          </button>
        ))}
      </div>
    </Card>
  );
}

/* ---------- Page ---------- */

export function SettingsPage() {
  const { section: raw } = route.useParams();
  const search = route.useSearch();
  const navigate = route.useNavigate();
  const section = SETTINGS_SECTIONS.find((s) => s === raw) ?? "storage";
  return (
    <>
      <PageHeader title="Settings" />
      <Tabs
        label="Settings"
        value={section}
        onChange={(s) => void navigate({ to: "/settings/$section", params: { section: s } })}
        items={SETTINGS_SECTIONS.map((s) => ({ value: s, label: LABELS[s] }))}
      >
        {section === "storage" ? (
          <RootManager />
        ) : section === "presentations" ? (
          <PresentationManager />
        ) : section === "datasets" ? (
          <div className="flex flex-col gap-4">
            <Card>
              <CardHeader title="Mapping datasets" description="Anime-Lists and Animap: how AniDB episodes line up with other providers." />
              <div className="p-4">
                <DatasetStatus />
              </div>
            </Card>
            <Card>
              <CardHeader title="Imports" description="Newest first. A rejected import leaves the previous one active." />
              <DatasetImports />
            </Card>
          </div>
        ) : section === "media-server" ? (
          <Card>
            <CardHeader title="Silo" description="Kura tells the media server which folders changed after a publish. The API key is write-only." />
            <div className="p-4">
              <MediaServerSettings />
            </div>
          </Card>
        ) : section === "indexers" ? (
          <IndexerManager />
        ) : section === "backends" ? (
          <BackendManager />
        ) : section === "quality" ? (
          <div className="flex flex-col gap-4">
            <QualityProfiles
              selected={search.profile}
              view={search.view ?? "rules"}
              onSelect={(profile, view) =>
                void navigate({ to: "/settings/$section", params: { section: "quality" }, search: { ...(profile ? { profile } : {}), ...(profile && view === "explain" ? { view } : {}) } })
              }
            />
            {search.profile === undefined ? (
              <Card>
                <CardHeader title="SeaDex" description="A curated list of the best release of each anime. Kura only reads it. Off by default." />
                <div className="p-4">
                  <SeaDexSettings />
                </div>
              </Card>
            ) : null}
          </div>
        ) : section === "general" ? (
          <General />
        ) : section === "api-keys" ? (
          <ApiKeys />
        ) : section === "account" ? (
          <Account />
        ) : (
          <Appearance />
        )}
      </Tabs>
    </>
  );
}
