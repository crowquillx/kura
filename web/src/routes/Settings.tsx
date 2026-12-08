import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { useState } from "react";
import { api, ApiError } from "../api/client";
import { apiKeysQuery, qk, settingsQuery } from "../api/queries";
import type { ApiKey, ApiKeyCreated, ApiKeyScope } from "../api/types";
import { AniDBScreen } from "../features/anidb";
import { AniListScreen } from "../features/anilist";
import { ArrSources } from "../features/arr";
import { BackendManager } from "../features/backends";
import { BackupsScreen } from "../features/backups";
import { DatasetImports, DatasetStatus } from "../features/datasets";
import { IndexerManager } from "../features/indexers";
import { WebhookManager } from "../features/webhooks";
import { MediaServerSettings } from "../features/mediaServer";
import { MetadataScreen } from "../features/metadata";
import { PresentationManager } from "../features/presentations";
import { QualityProfiles } from "../features/quality/profiles";
import { SeaDexSettings } from "../features/seadex";
import { groupSettings, SETTING_TITLES } from "../features/settingsCatalog";
import { SettingsForm } from "../features/settingsForm";
import { RootManager } from "../features/storage";
import { cx, dateTime, relative } from "../lib/format";
import { type ThemeChoice, useTheme } from "../lib/theme";
import { SETTINGS_SECTIONS, type SettingsSection } from "../router";
import { CopyButton } from "../ui/CopyButton";
import { Dialog } from "../ui/Dialog";
import { IconMonitor, IconMoon, IconSun, IconTrash } from "../ui/icons";
import { Badge, Button, Card, CardHeader, EmptyState, ErrorState, Field, Input, Loading, PageHeader, Select } from "../ui/primitives";
import { toast } from "../ui/Toast";

const route = getRouteApi("/app/settings/$section");

const LABELS: Record<SettingsSection, string> = {
  storage: "Storage roots",
  presentations: "Presentations",
  datasets: "Datasets",
  metadata: "Metadata",
  anidb: "AniDB",
  anilist: "AniList",
  "media-server": "Media server (Silo)",
  indexers: "Indexers",
  backends: "Download backends",
  arr: "Arr sources",
  quality: "Quality profiles",
  seadex: "SeaDex",
  notifications: "Notifications",
  backups: "Backups",
  general: "General",
  "api-keys": "API keys",
  account: "Account",
  appearance: "Appearance",
};

/** The sections in groups, in the order the sidebar shows them. Every section's address stays as it was. */
export const SETTINGS_GROUPS: { title: string; sections: SettingsSection[] }[] = [
  { title: "Library and storage", sections: ["storage", "presentations", "datasets"] },
  { title: "Downloading", sections: ["indexers", "backends", "quality", "seadex", "arr"] },
  { title: "Metadata", sections: ["metadata", "anidb", "anilist"] },
  { title: "Notifications and media server", sections: ["notifications", "media-server"] },
  { title: "System", sections: ["general", "api-keys", "backups", "account", "appearance"] },
];

/** The group a section is in. */
export function groupOf(section: SettingsSection): string {
  return SETTINGS_GROUPS.find((g) => g.sections.includes(section))?.title ?? "";
}

function SectionLinks({ section, onChoose }: { section: SettingsSection; onChoose?: () => void }) {
  return (
    <>
      {SETTINGS_GROUPS.map((g) => (
        <div key={g.title} className="flex flex-col gap-0.5">
          <h2 className="px-2.5 pb-1 pt-3 text-2xs font-medium uppercase tracking-wide text-faint first:pt-0">{g.title}</h2>
          <ul className="flex flex-col gap-0.5">
            {g.sections.map((sec) => (
              <li key={sec}>
                <Link
                  to="/settings/$section"
                  params={{ section: sec }}
                  onClick={onChoose}
                  aria-current={sec === section ? "page" : undefined}
                  className={cx(
                    "flex h-8 items-center rounded-md px-2.5 text-sm transition-colors hover:bg-hover hover:text-fg",
                    sec === section ? "bg-raised font-medium text-fg" : "text-muted",
                  )}
                >
                  {LABELS[sec]}
                </Link>
              </li>
            ))}
          </ul>
        </div>
      ))}
      <div className="flex flex-col gap-0.5 border-t border-line pt-2">
        <Link to="/system" onClick={onChoose} className="flex h-8 items-center rounded-md px-2.5 text-sm text-muted hover:bg-hover hover:text-fg">
          Status and scheduled tasks →
        </Link>
      </div>
    </>
  );
}

/* ---------- General: typed settings ---------- */

/** Keys with a screen of their own; General leaves them out so that each has one place. */
const ELSEWHERE = ["metadata.", "backup.", "anilist."];

export function General() {
  const q = useQuery(settingsQuery);
  if (q.isPending) return <Loading />;
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  const names = Object.keys(q.data.settings).filter((n) => !ELSEWHERE.some((p) => n.startsWith(p)));
  const groups = groupSettings(names).map(({ area, names: list }) => ({ id: area.id, title: area.title, description: area.description, names: list }));
  const text = Object.fromEntries(names.filter((n) => SETTING_TITLES[n]).map((n) => [n, { title: SETTING_TITLES[n] as string }]));
  return (
    <div className="flex flex-col gap-3">
      <p className="text-sm text-muted">Every other setting, by area. Each says what it does; the name under it is the key the command line and the API use.</p>
      <SettingsForm data={q.data} names={names} groups={groups} text={text} label="General settings" />
      <p className="text-xs text-faint">Metadata, AniList and backup settings are on their own pages.</p>
    </div>
  );
}

/* ---------- API keys ---------- */

/** What a key may do. The empty value is a key without limits, which is what every key was before scopes. */
const KEY_ACCESS: { value: ApiKeyScope | ""; label: string; explanation: string }[] = [
  { value: "", label: "Full access", explanation: "The key may do everything you may, including changing settings and publishing." },
  {
    value: "read:mapping",
    label: "Mapping lookups only",
    explanation: "The key may only resolve episodes, look up mappings and list a presentation's shows. Use it for a media-server plugin: a key stored there cannot change Kura.",
  },
  {
    value: "sonarr_compat",
    label: "Sonarr-compatible API only",
    explanation:
      "The key may only use the Sonarr-compatible API under /api/v3, and that API takes no other key. Use it for Seerr or another request manager: add Kura there as a Sonarr server with this key. Requests become monitors.",
  },
  {
    value: "read:calendar",
    label: "Calendar only",
    explanation: "The key may only read the episode calendar. It is the only kind of key Kura accepts in an address, for a calendar application; the Calendar page makes one for you.",
  },
];

function accessLabel(scopes: readonly string[] | undefined): string {
  if (!scopes || scopes.length === 0) return "Full access";
  return scopes.map((sc) => KEY_ACCESS.find((a) => a.value === sc)?.label ?? sc).join(", ");
}

export function ApiKeys() {
  const client = useQueryClient();
  const q = useQuery(apiKeysQuery);
  const [name, setName] = useState("");
  const [access, setAccess] = useState<ApiKeyScope | "">("");
  const [created, setCreated] = useState<ApiKeyCreated | null>(null);
  const [removing, setRemoving] = useState<ApiKey | null>(null);
  const create = useMutation({
    mutationFn: () => api.post<ApiKeyCreated>("/auth/api-keys", { body: access ? { name: name.trim(), scopes: [access] } : { name: name.trim() } }),
    onSuccess: (k) => {
      setCreated(k);
      setName("");
      setAccess("");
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
          <Field label="Access" hint="Cannot be changed later." error={fields.scopes} className="min-w-48 sm:max-w-xs">
            {(a) => (
              <Select {...a} value={access} onChange={(e) => setAccess(e.target.value as ApiKeyScope | "")}>
                {KEY_ACCESS.map((o) => (
                  <option key={o.value} value={o.value}>
                    {o.value ? `${o.label} (${o.value})` : o.label}
                  </option>
                ))}
              </Select>
            )}
          </Field>
          <Button type="submit" variant="primary" busy={create.isPending} className="mb-5.5">
            Create key
          </Button>
          <p className="basis-full text-xs text-muted" data-testid="key-access-explanation">
            {KEY_ACCESS.find((o) => o.value === access)?.explanation}
          </p>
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
                <th>Access</th>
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
                  <td data-label="Access">{k.scopes && k.scopes.length > 0 ? <Badge tone="accent" title={k.scopes.join(", ")}>{accessLabel(k.scopes)}</Badge> : <span className="text-muted">Full access</span>}</td>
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
              Key <strong className="text-fg">{created.name}</strong> · {accessLabel(created.scopes)}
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
        <Field label="New password" hint="Any password you like." error={fields.new_password ?? fields.password}>
          {(a) => <Input {...a} type="password" value={next} onChange={(e) => setNext(e.target.value)} autoComplete="new-password" required />}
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
  const [listOpen, setListOpen] = useState(false);
  return (
    <>
      <PageHeader title="Settings" />
      <div className="lg:grid lg:grid-cols-[13rem_minmax(0,1fr)] lg:gap-6">
        {/* Desktop: the groups as a sidebar. */}
        <nav aria-label="Settings sections" className="sticky top-7 hidden self-start lg:flex lg:flex-col lg:gap-2" data-testid="settings-nav">
          <SectionLinks section={section} />
        </nav>
        {/* Phone and tablet: the same groups as a list that opens. */}
        <div className="mb-4 lg:hidden">
          <button
            type="button"
            aria-expanded={listOpen}
            aria-controls="settings-sections-mobile"
            onClick={() => setListOpen(!listOpen)}
            className="flex w-full items-center justify-between gap-2 rounded-md border border-line bg-surface px-3 py-2 text-left text-sm"
            data-testid="settings-sections-toggle"
          >
            <span>
              <span className="text-muted">{groupOf(section)} › </span>
              <span className="font-medium">{LABELS[section]}</span>
            </span>
            <span className="text-xs text-accent">{listOpen ? "Close" : "All settings"}</span>
          </button>
          {listOpen ? (
            <nav id="settings-sections-mobile" aria-label="Settings sections" className="mt-2 flex flex-col gap-2 rounded-md border border-line bg-surface p-2">
              <SectionLinks section={section} onChoose={() => setListOpen(false)} />
            </nav>
          ) : null}
        </div>
        <section aria-label={LABELS[section]} className="min-w-0" data-testid={`settings-${section}`}>
          <h2 className="mb-3 hidden text-lg font-semibold lg:block">{LABELS[section]}</h2>
        {section === "storage" ? (
          <RootManager />
        ) : section === "presentations" ? (
          <PresentationManager showsOf={search.shows} onShows={(id) => void navigate({ to: "/settings/$section", params: { section: "presentations" }, search: id ? { shows: id } : {} })} />
        ) : section === "metadata" ? (
          <MetadataScreen />
        ) : section === "anidb" ? (
          <AniDBScreen />
        ) : section === "anilist" ? (
          <AniListScreen outcome={search.anilist} onOutcomeSeen={() => void navigate({ to: "/settings/$section", params: { section: "anilist" }, search: {}, replace: true })} />
        ) : section === "backups" ? (
          <BackupsScreen />
        ) : section === "datasets" ? (
          <div className="flex flex-col gap-4">
            <Card>
              <CardHeader title="Mapping datasets" description="Animap, the primary source, and Anime-Lists: how AniDB episodes line up with other providers. Checked for new files every day by default." />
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
        ) : section === "arr" ? (
          <ArrSources />
        ) : section === "notifications" ? (
          <WebhookManager />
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
              <p className="text-sm text-muted">
                SeaDex, a curated list of the best release of each anime that profiles can prefer, has its own page:{" "}
                <Link to="/settings/$section" params={{ section: "seadex" }} className="text-accent underline underline-offset-2">
                  Settings → SeaDex
                </Link>
                .
              </p>
            ) : null}
          </div>
        ) : section === "seadex" ? (
          <Card>
            <CardHeader title="SeaDex" description="A curated list of the best release of each anime. Quality profiles can prefer what it marks as best. Kura only reads it. Off by default." />
            <div className="p-4">
              <SeaDexSettings />
            </div>
          </Card>
        ) : section === "general" ? (
          <General />
        ) : section === "api-keys" ? (
          <ApiKeys />
        ) : section === "account" ? (
          <Account />
        ) : (
          <Appearance />
        )}
        </section>
      </div>
    </>
  );
}
