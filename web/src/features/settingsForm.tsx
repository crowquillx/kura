import { useMutation, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, type ReactNode, useState } from "react";
import { api, ApiError } from "../api/client";
import { qk } from "../api/queries";
import type { SettingEntry, Settings } from "../api/types";
import { humanize } from "../lib/format";
import { IconChevronDown, IconChevronUp, IconPlus, IconTrash } from "../ui/icons";
import { Button, Card, Checkbox, Field, IconButton, Input, Select } from "../ui/primitives";
import { toast } from "../ui/Toast";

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

function asWords(v: unknown): string[] {
  return Array.isArray(v) ? v.map((x) => String(x)) : [];
}

function same(a: unknown, b: unknown): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

/** Moves the item at `from` by one place; the list is returned unchanged at either end. */
export function moved<T>(list: readonly T[], from: number, delta: -1 | 1): T[] {
  const to = from + delta;
  if (to < 0 || to >= list.length) return [...list];
  const next = [...list];
  const [item] = next.splice(from, 1);
  next.splice(to, 0, item as T);
  return next;
}

/**
 * An ordered list of short words (languages, relation types): each entry can
 * move up or down with its buttons or Alt and an arrow key, and be removed;
 * a new one is added at the end.
 */
export function WordListEditor({ label, values, onChange, placeholder, ordered = true }: { label: string; values: string[]; onChange: (v: string[]) => void; placeholder?: string; ordered?: boolean }) {
  const [draft, setDraft] = useState("");
  function add() {
    const word = draft.trim();
    if (word === "" || values.includes(word)) return;
    onChange([...values, word]);
    setDraft("");
  }
  return (
    <div className="flex flex-col gap-2">
      {values.length === 0 ? (
        <p className="text-xs text-faint">The list is empty.</p>
      ) : (
        <ol className="flex max-w-sm flex-col gap-1" aria-label={label} data-testid="word-list">
          {values.map((v, i) => (
            // Alt+arrow on the row is a shortcut for the buttons inside it, which are the documented controls.
            // eslint-disable-next-line jsx-a11y/no-noninteractive-element-interactions
            <li
              key={v}
              className="flex items-center gap-2 rounded-md border border-line bg-raised py-1 pl-2.5 pr-1"
              onKeyDown={(e) => {
                if (!ordered || !e.altKey || (e.key !== "ArrowUp" && e.key !== "ArrowDown")) return;
                e.preventDefault();
                onChange(moved(values, i, e.key === "ArrowUp" ? -1 : 1));
              }}
            >
              {ordered ? <span className="w-4 text-xs text-faint tnum">{i + 1}</span> : null}
              <code className="min-w-0 flex-1 wrap-anywhere">{v}</code>
              {ordered ? (
                <>
                  <IconButton size="sm" label={`Move ${v} up`} disabled={i === 0} onClick={() => onChange(moved(values, i, -1))}>
                    <IconChevronUp size={14} />
                  </IconButton>
                  <IconButton size="sm" label={`Move ${v} down`} disabled={i === values.length - 1} onClick={() => onChange(moved(values, i, 1))}>
                    <IconChevronDown size={14} />
                  </IconButton>
                </>
              ) : null}
              <IconButton size="sm" label={`Remove ${v}`} onClick={() => onChange(values.filter((_, j) => j !== i))}>
                <IconTrash size={14} />
              </IconButton>
            </li>
          ))}
        </ol>
      )}
      <div className="flex max-w-sm items-center gap-2">
        <Input
          aria-label={`${label}: add`}
          value={draft}
          placeholder={placeholder}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.key !== "Enter") return;
            e.preventDefault();
            add();
          }}
          autoComplete="off"
          spellCheck={false}
          className="font-mono"
        />
        <Button size="sm" icon={<IconPlus />} onClick={add} disabled={draft.trim() === "" || values.includes(draft.trim())} className="h-8.5">
          Add
        </Button>
      </div>
    </div>
  );
}

export interface SettingText {
  title?: string;
  /** Shown before the server's own description. */
  lead?: ReactNode;
}

export function SettingControl({ name, entry, value, onChange, error, text }: { name: string; entry: SettingEntry; value: unknown; onChange: (v: unknown) => void; error: string | undefined; text?: SettingText | undefined }) {
  const title = text?.title ?? humanize(name.split(".").slice(1).join(" ") || name);
  const group = text?.title ? "" : (name.split(".")[0] ?? "");
  const prefix = group ? `${humanize(group)} · ` : "";
  const description = text?.lead ? (
    <>
      {text.lead} {entry.description}
    </>
  ) : (
    entry.description
  );
  // The key is secondary: for the command line (`kura settings`) and the API.
  const keyLine = (
    <code className="font-mono text-2xs text-faint" data-setting-key="">
      {name}
    </code>
  );
  const isDefault = same(value, entry.default);
  const reset = isDefault ? null : (
    <button type="button" className="text-xs text-accent underline underline-offset-2" onClick={() => onChange(entry.default)}>
      Reset to default
    </button>
  );
  if (entry.type === "bool") {
    return (
      <div className="flex flex-col gap-1" data-setting={name}>
        <Checkbox label={<>{prefix ? <span className="text-faint">{prefix}</span> : null}{title}</>} hint={description} checked={value === true} onChange={(e) => onChange(e.target.checked)} />
        {error ? <p className="pl-6 text-xs text-danger">{error}</p> : null}
        <div className="flex flex-wrap items-center gap-x-3 pl-6">
          {keyLine}
          {reset}
        </div>
      </div>
    );
  }
  if (entry.type === "enum" && entry.options && entry.options.length > 0) {
    return (
      <div data-setting={name}>
        <Field label={`${prefix}${title}`} hint={<>{description} Default {String(entry.default)}.</>} error={error}>
          {(a) => (
            <Select {...a} value={typeof value === "string" ? value : ""} onChange={(e) => onChange(e.target.value)} className="max-w-60">
              {(entry.options ?? []).map((o) => (
                <option key={o} value={o}>
                  {o}
                </option>
              ))}
            </Select>
          )}
        </Field>
        <div className="mt-1 flex flex-wrap items-center gap-x-3">
          {keyLine}
          {reset}
        </div>
      </div>
    );
  }
  if (entry.type === "lang_list" || entry.type === "word_list" || entry.type === "source_list") {
    const ordered = entry.type !== "word_list";
    return (
      <fieldset className="flex flex-col gap-2" data-setting={name}>
        <legend className="text-xs font-medium text-muted">
          {prefix ? <span className="text-faint">{prefix}</span> : null}
          {title}
        </legend>
        <p className="max-w-[80ch] text-xs text-faint">
          {description}
          {ordered ? " The first entry is the most wanted." : ""}
        </p>
        <WordListEditor label={title} values={asWords(value)} onChange={onChange} ordered={ordered} placeholder={entry.type === "source_list" ? "anizip, anilist or anidb" : ordered ? "a language code, e.g. de" : "a relation type"} />
        {error ? <p className="text-xs text-danger">{error}</p> : null}
        <div className="flex flex-wrap items-center gap-x-3">
          {keyLine}
          {reset}
        </div>
      </fieldset>
    );
  }
  if (entry.type === "path_map") {
    const pairs = asPairs(value);
    return (
      <fieldset className="flex flex-col gap-2" data-setting={name}>
        <legend className="text-xs font-medium text-muted">
          {prefix ? <span className="text-faint">{prefix}</span> : null}
          {title}
        </legend>
        <p className="text-xs text-faint">{description}</p>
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
          {keyLine}
          {reset}
        </div>
      </fieldset>
    );
  }
  if (entry.type === "url") {
    return (
      <div data-setting={name}>
        <Field label={`${prefix}${title}`} hint={<>{description} An http or https address. Default <code>{String(entry.default)}</code>.</>} error={error}>
          {(a) => <Input {...a} type="url" inputMode="url" value={typeof value === "string" ? value : ""} onChange={(e) => onChange(e.target.value.trim())} placeholder={typeof entry.default === "string" ? entry.default : "https://"} autoComplete="off" spellCheck={false} className="max-w-xl font-mono" />}
        </Field>
        <div className="mt-1 flex flex-wrap items-center gap-x-3">
          {keyLine}
          {reset}
        </div>
      </div>
    );
  }
  if (entry.type === "int" || entry.type === "number") {
    return (
      <div data-setting={name}>
        <Field label={`${prefix}${title}`} hint={<>{description} Default {String(entry.default)}.</>} error={error}>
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
        <div className="mt-1 flex flex-wrap items-center gap-x-3">
          {keyLine}
          {reset}
        </div>
      </div>
    );
  }
  return (
    <div data-setting={name}>
      <Field label={`${prefix}${title}`} hint={description} error={error}>
        {(a) => <Input {...a} value={typeof value === "string" ? value : JSON.stringify(value)} onChange={(e) => onChange(e.target.value)} />}
      </Field>
      <div className="mt-1 flex flex-wrap items-center gap-x-3">
          {keyLine}
          {reset}
        </div>
    </div>
  );
}

/**
 * A form over some of the typed settings of GET /settings. Nothing is
 * validated here: a save is one PATCH and the server's answer is shown field
 * by field.
 */
export interface SettingsGroup {
  id: string;
  title: string;
  description?: string;
  names: string[];
}

export function SettingsForm({ data, names, label, text = {}, groups }: { data: Settings; names: string[]; label: string; text?: Record<string, SettingText>; groups?: SettingsGroup[] }) {
  const client = useQueryClient();
  const [draft, setDraft] = useState<Record<string, unknown>>({});
  const [filter, setFilter] = useState("");
  const term = filter.trim().toLowerCase();
  const changed = Object.entries(draft).filter(([k, v]) => !same(v, data.settings[k]?.value));
  const save = useMutation({
    mutationFn: () => api.patch<Settings>("/settings", { body: Object.fromEntries(changed) }),
    onSuccess: (next) => {
      client.setQueryData(qk.settings, next);
      for (const key of [qk.metadata, qk.backups, qk.ownership]) void client.invalidateQueries({ queryKey: key });
      setDraft({});
      toast.ok("Settings saved");
    },
  });
  const fields = save.error instanceof ApiError ? save.error.fields : {};
  const other = save.error && Object.keys(fields).length === 0 ? save.error : null;
  const invalid = changed.some(([, v]) => typeof v === "number" && Number.isNaN(v));
  // Leave pending edits in view so Save never applies a hidden change.
  function visible(name: string) {
    return !term || changed.some(([key]) => key === name) ||
      [name, humanize(name), text[name]?.title, data.settings[name]?.description].some((part) => part?.toLowerCase().includes(term));
  }
  function control(name: string) {
    const entry = data.settings[name];
    if (!entry) return null;
    return (
      <div key={name} hidden={!visible(name)} className="p-4">
        <SettingControl name={name} entry={entry} value={name in draft ? draft[name] : entry.value} onChange={(v) => setDraft({ ...draft, [name]: v })} error={fields[name]} text={text[name]} />
      </div>
    );
  }
  function submit(e: FormEvent) {
    e.preventDefault();
    save.mutate();
  }
  return (
    <>
      {groups && (
        <div className="flex items-center gap-2">
          <Input type="search" aria-label="Filter general settings" placeholder="Filter by setting, description or key" value={filter} onChange={(e) => setFilter(e.target.value)} />
          {filter && <Button onClick={() => setFilter("")}>Clear</Button>}
        </div>
      )}
      <form onSubmit={submit} aria-label={label}>
        <Card>
          {groups ? (
            groups.map((g) => (
              <section key={g.id} hidden={!g.names.some(visible)} aria-labelledby={`settings-group-${g.id}`} className="border-b border-line last:border-b-0" data-settings-group={g.id}>
                <header className="border-b border-line bg-raised/50 px-4 py-3">
                  <h3 id={`settings-group-${g.id}`} className="text-sm font-semibold">
                    {g.title}
                  </h3>
                  {g.description ? <p className="mt-0.5 text-xs text-muted">{g.description}</p> : null}
                </header>
                <div className="flex flex-col divide-y divide-line">{g.names.map(control)}</div>
              </section>
            ))
          ) : (
            <div className="flex flex-col divide-y divide-line">{names.map(control)}</div>
          )}
          {term && !names.some(visible) && <p role="status" className="p-4 text-muted">No general settings match.</p>}
          <div className={`flex flex-wrap items-center justify-end gap-3 rounded-b-lg border-t border-line bg-surface p-4 ${groups && changed.length ? "sticky bottom-14 z-10 shadow-pop lg:bottom-0" : ""}`}>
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
    </>
  );
}
