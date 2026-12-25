import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, ApiError } from "../../api/client";
import { monitorsQuery, profileDefaultQuery, profilesQuery, qk } from "../../api/queries";
import type { ArrSyncResponse, ProfileDocument, ProfileValidation, QualityProfile } from "../../api/types";
import { num, relative } from "../../lib/format";
import { useDebounced } from "../../lib/useDebounced";
import { Dialog } from "../../ui/Dialog";
import { IconCheck, IconChevronLeft, IconPlus, IconTrash } from "../../ui/icons";
import { Badge, Button, Card, CardHeader, EmptyState, ErrorState, Field, Input, Loading, Spinner } from "../../ui/primitives";
import { Tabs } from "../../ui/Tabs";
import { toast } from "../../ui/Toast";
import { ExplainPanel } from "./ExplainPanel";
import { documentErrors, normalizeDocument, SOURCE_NAMES } from "./logic";
import { ProfileEditor } from "./ProfileEditor";

export type ProfileView = "rules" | "explain";

/**
 * The typed part of a document: the editor's state. The Sonarr section is
 * owned by the sync and can be large; the server keeps the stored one when a
 * saved document has none.
 */
export function typedDocument(d: ProfileDocument): ProfileDocument {
  const { arr: _arr, ...typed } = d;
  return normalizeDocument(typed);
}

/** One line that says what a profile asks for. */
export function profileSummary(d: ProfileDocument): string {
  if (d.arr) {
    const allowed = (d.arr.qualities ?? []).filter((q) => q.allowed).reduce((n, q) => n + (q.qualities?.length ?? 0), 0);
    return [
      `scoring from Sonarr profile ${d.arr.source.profile_name}`,
      `${num(d.arr.formats?.length ?? 0)} custom formats`,
      `${allowed} allowed qualities`,
      `minimum format score ${num(d.arr.min_format_score)}`,
      `SeaDex ${d.seadex.replace(/_/g, " ")}`,
      `uncached ${d.uncached.replace(/_/g, " ")}`,
    ].join(" · ");
  }
  const top = d.sources[0];
  const parts = [
    top ? `best source ${SOURCE_NAMES[top] ?? top}` : "",
    d.resolution.preferred ? `${d.resolution.preferred}p preferred` : "",
    d.cutoff.source ? `cutoff ${SOURCE_NAMES[d.cutoff.source] ?? d.cutoff.source}${d.cutoff.resolution ? ` ${d.cutoff.resolution}p` : ""}` : "",
    `SeaDex ${d.seadex.replace(/_/g, " ")}`,
    `uncached ${d.uncached.replace(/_/g, " ")}`,
  ];
  return parts.filter(Boolean).join(" · ");
}

/** A profile whose scoring is a Sonarr profile: where it came from, when it was synced, and a button to sync it now. */
export function ArrPanel({ profile }: { profile: QualityProfile }) {
  const client = useQueryClient();
  const arr = profile.document.arr;
  const sync = useMutation({
    mutationFn: () => api.post<ArrSyncResponse>("/quality-profiles/{id}/sync-arr", { params: { id: profile.id } }),
    onSuccess: (r) => {
      toast.ok(r.result.stored ? "Synced: the profile changed" : "Synced: nothing changed", r.result.summary.slice(0, 4).join(" · "));
      void client.invalidateQueries({ queryKey: qk.profiles });
    },
    onError: (e) => {
      toast.error("The sync failed; the last good copy stays in use", e);
      void client.invalidateQueries({ queryKey: qk.profiles });
    },
  });
  if (!arr) return null;
  const link = profile.arr_sync;
  const formats = arr.formats ?? [];
  const skipped = arr.skipped ?? [];
  const allowed = (arr.qualities ?? []).filter((q) => q.allowed);
  const specs = formats.reduce((n, f) => n + (f.specifications?.length ?? 0), 0);
  return (
    <Card data-testid="arr-panel">
      <CardHeader
        title={`Scoring from Sonarr: ${arr.source.profile_name}`}
        description="The allowed qualities, their order, the custom formats and their scores come from this Sonarr quality profile. They are changed there (Profilarr), not here. The source ladder, resolution, groups, video preferences and cutoff below are not read while this is in place; languages, sizes, batches, SeaDex mode and the other rules still reject on top."
        actions={
          link ? (
            <Button busy={sync.isPending} onClick={() => sync.mutate()}>
              Sync now
            </Button>
          ) : undefined
        }
      />
      <dl className="grid grid-cols-[repeat(auto-fit,minmax(11rem,1fr))] gap-x-4 gap-y-3 p-4 text-sm">
        <div>
          <dt className="text-xs text-muted">Instance</dt>
          <dd className="wrap-anywhere">
            {arr.source.instance} <span className="text-xs text-faint">{arr.source.url}</span>
          </dd>
        </div>
        <div>
          <dt className="text-xs text-muted">Sync</dt>
          <dd className="flex flex-wrap items-center gap-1.5">
            {link ? (
              <>
                <Badge tone={link.state === "ok" ? "ok" : link.state === "failing" ? "danger" : "warn"}>{link.state}</Badge>
                <span className="text-xs text-muted">last checked {relative(link.last_success_at)}</span>
              </>
            ) : (
              <Badge tone="warn">not linked: never refreshed</Badge>
            )}
          </dd>
        </div>
        <div>
          <dt className="text-xs text-muted">Content last changed</dt>
          <dd>{relative(arr.source.synced_at)}</dd>
        </div>
        <div>
          <dt className="text-xs text-muted">Custom formats</dt>
          <dd data-testid="arr-counts">
            {num(formats.length)} <span className="text-xs text-muted">with {num(specs)} conditions</span>
          </dd>
        </div>
        <div>
          <dt className="text-xs text-muted">Format score</dt>
          <dd>
            minimum {num(arr.min_format_score)} · cutoff {num(arr.cutoff_format_score)}
          </dd>
        </div>
        <div>
          <dt className="text-xs text-muted">Upgrades</dt>
          <dd>{arr.upgrade_allowed ? `allowed, by ${num(arr.min_upgrade_format_score)} or more` : "not allowed"}</dd>
        </div>
        <div className="col-span-full">
          <dt className="text-xs text-muted">Allowed qualities, best first</dt>
          <dd className="wrap-anywhere">
            {[...allowed]
              .reverse()
              .map((q) => ((q.qualities?.length ?? 0) > 1 ? `${q.name} (${(q.qualities ?? []).map((m) => m.name).join(", ")})` : q.name))
              .join(" › ")}
          </dd>
        </div>
      </dl>
      {link?.last_error ? (
        <p role="alert" className="border-t border-line bg-danger-soft px-4 py-3 text-sm wrap-anywhere">
          The last sync failed {relative(link.last_attempt_at)}: {link.last_error}. The copy shown here is the last good one.
        </p>
      ) : null}
      {skipped.length > 0 ? (
        <div className="border-t border-line px-4 py-3 text-sm" data-testid="arr-skipped">
          <p className="font-medium">
            {skipped.length} {skipped.length === 1 ? "format was" : "formats were"} not taken over and add nothing to a score
          </p>
          <ul className="mt-1 flex flex-col gap-1 text-xs text-muted">
            {skipped.map((s) => (
              <li key={s.name} className="wrap-anywhere">
                <strong>{s.name}</strong> (score {num(s.score)}): {s.reason}
              </li>
            ))}
          </ul>
        </div>
      ) : null}
    </Card>
  );
}

export interface ProfileFormProps {
  /** Absent for a new profile, which starts from the server's default document. */
  profile?: QualityProfile | undefined;
  initial: ProfileDocument;
  sourceTiers: readonly string[];
  view: ProfileView;
  onView: (v: ProfileView) => void;
  onSaved: (p: QualityProfile) => void;
  onDeleted: () => void;
  onBack: () => void;
}

export function ProfileForm({ profile, initial, sourceTiers, view, onView, onSaved, onDeleted, onBack }: ProfileFormProps) {
  const client = useQueryClient();
  const [name, setName] = useState(profile?.name ?? "");
  const [doc, setDoc] = useState(() => typedDocument(initial));
  const [saved, setSaved] = useState(() => JSON.stringify(typedDocument(initial)));
  const [removing, setRemoving] = useState(false);
  const dirty = JSON.stringify(doc) !== saved || name !== (profile?.name ?? "");

  // The server is the only validator: the document is sent to /validate a
  // moment after the last change, and its answer is shown field by field.
  const checked = useDebounced(doc, 350);
  const validation = useQuery({
    queryKey: [...qk.profiles, "validate", checked] as const,
    queryFn: ({ signal }) => api.post<ProfileValidation>("/quality-profiles/validate", { body: { document: checked }, signal }),
    staleTime: Infinity,
    gcTime: 60_000,
    retry: false,
  });
  const settled = checked === doc && !validation.isFetching;

  const save = useMutation({
    mutationFn: (sent: { name: string; doc: ProfileDocument }) => {
      const body = { name: sent.name.trim(), document: sent.doc };
      return profile ? api.put<QualityProfile>("/quality-profiles/{id}", { params: { id: profile.id }, body }) : api.post<QualityProfile>("/quality-profiles", { body });
    },
    onSuccess: (p, sent) => {
      toast.ok(profile ? "Profile saved" : "Profile created", p.name);
      const next = typedDocument(p.document);
      // What was edited while the request ran stays, as an unsaved change.
      setDoc((d) => (d === sent.doc ? next : d));
      setSaved(JSON.stringify(next));
      setName((n) => (n === sent.name ? p.name : n));
      void client.invalidateQueries({ queryKey: qk.profiles });
      onSaved(p);
    },
  });
  const remove = useMutation({
    mutationFn: () => api.delete("/quality-profiles/{id}", { params: { id: profile?.id ?? 0 } }),
    onSuccess: () => {
      toast.ok("Profile deleted", profile?.name);
      void client.invalidateQueries({ queryKey: qk.profiles });
      onDeleted();
    },
    onError: (e) => {
      setRemoving(false);
      toast.error("The profile was not deleted", e);
    },
  });

  function change(next: ProfileDocument) {
    setDoc(next);
    if (save.isError) save.reset();
  }

  const saveFields = save.error instanceof ApiError ? save.error.fields : {};
  const saveOther = save.error && Object.keys(saveFields).length === 0 ? save.error : null;
  // Problems of the document as it is now, plus those of a refused save until the document changes.
  const errors = { ...documentErrors(saveFields), ...documentErrors(validation.data?.fields ?? {}) };
  delete errors.name;
  const problems = Object.entries(errors);

  return (
    // Creating leaves this form for the new profile's own, which edits made meanwhile would not reach.
    <div className="flex flex-col gap-4" data-testid="profile-form" inert={!profile && save.isPending}>
      <div>
        <button type="button" onClick={onBack} className="inline-flex items-center gap-1 rounded-sm text-sm text-muted hover:text-fg">
          <IconChevronLeft /> Quality profiles
        </button>
      </div>
      <Card>
        <form
          aria-label={profile ? `Profile ${profile.name}` : "New profile"}
          className="flex flex-wrap items-start gap-3 p-4"
          onSubmit={(e) => {
            e.preventDefault();
            save.mutate({ name, doc });
          }}
        >
          <Field label="Profile name" error={saveFields.name} className="min-w-48 flex-1 sm:max-w-sm">
            {(a) => <Input {...a} value={name} onChange={(e) => setName(e.target.value)} required maxLength={64} autoComplete="off" />}
          </Field>
          <div className="flex flex-1 basis-full flex-wrap items-center justify-end gap-2 sm:basis-0 sm:pt-5.5">
            <span role="status" className="mr-auto flex items-center gap-1.5 text-xs" data-testid="profile-validity" data-valid={settled ? String(problems.length === 0) : "checking"}>
              {!settled ? (
                <>
                  <Spinner className="size-3" /> <span className="text-muted">Checking with the server…</span>
                </>
              ) : validation.isError ? (
                <span className="text-danger">The server could not check the document.</span>
              ) : problems.length === 0 ? (
                <>
                  <IconCheck size={14} className="text-ok" /> <span className="text-muted">The server accepts this document.</span>
                </>
              ) : (
                <span className="text-danger">
                  {problems.length} {problems.length === 1 ? "problem" : "problems"} found by the server
                </span>
              )}
            </span>
            {dirty ? <Badge tone="warn">unsaved changes</Badge> : null}
            {profile ? (
              <Button variant="danger" icon={<IconTrash size={14} />} onClick={() => setRemoving(true)}>
                Delete
              </Button>
            ) : null}
            <Button type="submit" variant="primary" busy={save.isPending} disabled={name.trim() === "" || (settled && problems.length > 0)}>
              {profile ? "Save profile" : "Create profile"}
            </Button>
          </div>
        </form>
        {problems.length > 0 ? (
          <ul role="alert" aria-label="Problems in the profile" className="flex flex-col gap-1 border-t border-line bg-danger-soft px-4 py-3 text-sm" data-testid="profile-problems">
            {problems.map(([path, text]) => (
              <li key={path} className="wrap-anywhere">
                <code className="text-danger">{path}</code> <span className="text-muted">{text}</span>
              </li>
            ))}
          </ul>
        ) : null}
        {saveOther ? (
          <div className="border-t border-line p-4">
            <ErrorState error={saveOther} title="The profile was not saved" />
          </div>
        ) : null}
      </Card>

      {profile?.document.arr ? <ArrPanel profile={profile} /> : null}

      <Tabs
        label="Profile"
        value={view}
        onChange={onView}
        items={[
          { value: "rules", label: "Rules" },
          { value: "explain", label: "Explain a release" },
        ]}
      >
        {view === "rules" ? (
          <ProfileEditor value={doc} onChange={change} errors={errors} sourceTiers={sourceTiers} />
        ) : profile ? (
          <Card>
            <CardHeader title="Explain a release" description="Shows every attribute Kura reads from a release name with where the value came from, the rejections with their codes, and the score rule by rule." />
            <div className="p-4">
              <ExplainPanel profileId={profile.id} unsaved={dirty} />
            </div>
          </Card>
        ) : (
          <Card>
            <EmptyState title="Create the profile first">A release is explained against a saved profile.</EmptyState>
          </Card>
        )}
      </Tabs>

      <Dialog
        open={removing}
        onClose={() => setRemoving(false)}
        size="sm"
        title={`Delete ${profile?.name ?? ""}?`}
        description="A profile that a monitor uses cannot be deleted."
        footer={
          <>
            <Button variant="ghost" onClick={() => setRemoving(false)}>
              Cancel
            </Button>
            <Button variant="danger" busy={remove.isPending} onClick={() => remove.mutate()}>
              Delete profile
            </Button>
          </>
        }
      >
        <p className="text-sm text-muted">Acquisitions made under it keep their history.</p>
      </Dialog>
    </div>
  );
}

export interface QualityProfilesProps {
  /** A profile ID, "new", or undefined for the list. */
  selected: number | "new" | undefined;
  view: ProfileView;
  onSelect: (id: number | "new" | undefined, view?: ProfileView) => void;
}

/** Settings → Quality profiles: the list, or one profile's editor. */
export function QualityProfiles({ selected, view, onSelect }: QualityProfilesProps) {
  const list = useQuery(profilesQuery);
  const def = useQuery(profileDefaultQuery);
  const monitors = useQuery(monitorsQuery);

  if (list.isPending || def.isPending) return <Loading />;
  if (list.isError) return <ErrorState error={list.error} retry={() => void list.refetch()} />;
  if (def.isError) return <ErrorState error={def.error} retry={() => void def.refetch()} />;

  if (selected !== undefined) {
    const profile = selected === "new" ? undefined : list.data.items.find((p) => p.id === selected);
    if (selected !== "new" && !profile) {
      return (
        <Card>
          <EmptyState title="No such profile" action={<Button onClick={() => onSelect(undefined)}>Back to the profiles</Button>}>
            It may have been deleted.
          </EmptyState>
        </Card>
      );
    }
    return (
      <ProfileForm
        key={profile?.id ?? "new"}
        profile={profile}
        initial={profile?.document ?? def.data.document}
        sourceTiers={def.data.source_tiers}
        view={profile ? view : "rules"}
        onView={(v) => onSelect(selected, v)}
        onSaved={(p) => {
          if (selected === "new") onSelect(p.id);
        }}
        onDeleted={() => onSelect(undefined)}
        onBack={() => onSelect(undefined)}
      />
    );
  }

  const used = new Map<number, number>();
  for (const m of monitors.data?.items ?? []) used.set(m.profile_id, (used.get(m.profile_id) ?? 0) + 1);
  return (
    <Card>
      <CardHeader
        title="Quality profiles"
        description="A profile is the set of rules a release is judged by: which sources are allowed and in what order, the languages it must have, the groups it prefers, and when to stop upgrading."
        actions={
          <Button icon={<IconPlus />} onClick={() => onSelect("new")}>
            New profile from the default
          </Button>
        }
      />
      {list.data.items.length === 0 ? (
        <EmptyState title="No quality profiles">A monitor and a search need one. The default is a reasonable start and every rule in it can be changed.</EmptyState>
      ) : (
        <ul className="divide-y divide-line" data-testid="profile-list">
          {list.data.items.map((p) => {
            const n = used.get(p.id) ?? 0;
            return (
              <li key={p.id} className="flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-3">
                <div className="min-w-0 flex-1 basis-64">
                  <p className="flex flex-wrap items-center gap-2">
                    <span className="font-semibold">{p.name}</span>
                    {n > 0 ? <Badge tone="accent">{n === 1 ? "1 monitor" : `${n} monitors`}</Badge> : <Badge>not used</Badge>}
                    {p.document.arr ? (
                      <Badge tone={p.arr_sync?.state === "failing" ? "danger" : "info"} title={p.arr_sync?.last_error || undefined}>
                        {p.arr_sync?.state === "failing" ? "Sonarr sync failing" : `from Sonarr: ${p.document.arr.source.instance}`}
                      </Badge>
                    ) : null}
                  </p>
                  <p className="mt-0.5 text-xs text-muted wrap-anywhere">{profileSummary(p.document)}</p>
                  <p className="mt-0.5 text-xs text-faint">changed {relative(p.updated_at)}</p>
                </div>
                <div className="flex gap-2">
                  <Button size="sm" onClick={() => onSelect(p.id, "explain")} aria-label={`Explain a release with ${p.name}`}>
                    Explain a release
                  </Button>
                  <Button size="sm" onClick={() => onSelect(p.id)} aria-label={`Edit ${p.name}`}>
                    Edit
                  </Button>
                </div>
              </li>
            );
          })}
        </ul>
      )}
    </Card>
  );
}
