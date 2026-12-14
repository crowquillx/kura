import { type KeyboardEvent, type ReactNode, useEffect, useId, useRef, useState } from "react";
import type { ProfileDocument } from "../../api/types";
import { IconChevronDown, IconChevronUp, IconPlus, IconTrash, IconX } from "../../ui/icons";
import { Button, Card, CardHeader, Checkbox, Field, IconButton, Input, Select } from "../../ui/primitives";
import { move, SOURCE_CLASS_NAMES, SOURCE_CLASSES, SOURCE_NAMES } from "./logic";

type Errors = Record<string, string>;

function Problem({ errors, path }: { errors: Errors; path: string }) {
  const text = errors[path];
  if (!text) return null;
  return (
    <p role="alert" className="text-xs text-danger" data-error={path}>
      {text}
    </p>
  );
}

/* ---------- ordered list with keyboard reordering ---------- */

export interface OrderedListProps<T> {
  label: string;
  items: T[];
  onChange: (next: T[]) => void;
  itemKey: (item: T, index: number) => string;
  /** The name read out for an item: "Blu-ray", "Tier 2". */
  itemName: (item: T, index: number) => string;
  render: (item: T, index: number) => ReactNode;
  /** Rendered under the row at full width. */
  body?: (item: T, index: number) => ReactNode;
  itemError?: (index: number) => string | undefined;
  /** Leaves at least this many items. */
  min?: number;
  testId?: string;
}

/**
 * A list whose order matters. Each item has "move up", "move down" and
 * "remove" buttons, so it is reordered with Tab and Enter alone; Alt with
 * the up or down arrow moves the focused item too. Focus follows the moved
 * item and the new position is announced.
 */
export function OrderedList<T>({ label, items, onChange, itemKey, itemName, render, body, itemError, min = 0, testId }: OrderedListProps<T>) {
  const list = useRef<HTMLOListElement>(null);
  const focus = useRef<{ index: number; dir: "up" | "down" } | null>(null);
  const [said, setSaid] = useState("");

  useEffect(() => {
    const f = focus.current;
    if (!f) return;
    focus.current = null;
    const row = list.current?.querySelector<HTMLElement>(`[data-index="${f.index}"]`);
    const same = row?.querySelector<HTMLButtonElement>(`[data-move="${f.dir}"]:not(:disabled)`);
    (same ?? row?.querySelector<HTMLButtonElement>("[data-move]:not(:disabled)"))?.focus();
  });

  function shift(index: number, dir: "up" | "down") {
    const to = dir === "up" ? index - 1 : index + 1;
    if (to < 0 || to >= items.length) return;
    const item = items[index] as T;
    focus.current = { index: to, dir };
    setSaid(`${itemName(item, index)} moved to position ${to + 1} of ${items.length}`);
    onChange(move(items, index, to));
  }

  function onKeyDown(e: KeyboardEvent<HTMLLIElement>, index: number) {
    if (!e.altKey || (e.key !== "ArrowUp" && e.key !== "ArrowDown")) return;
    e.preventDefault();
    shift(index, e.key === "ArrowUp" ? "up" : "down");
  }

  return (
    <div>
      <ol ref={list} aria-label={label} className="flex flex-col gap-1.5" data-testid={testId}>
        {items.map((item, i) => {
          const name = itemName(item, i);
          const error = itemError?.(i);
          return (
            // Alt+arrow on the row is a shortcut for the buttons inside it, which are the documented controls.
            // eslint-disable-next-line jsx-a11y/no-noninteractive-element-interactions
            <li key={itemKey(item, i)} data-index={i} onKeyDown={(e) => onKeyDown(e, i)} className="rounded-md border border-line bg-raised px-2 py-1.5">
              <div className="flex items-center gap-2">
                <span aria-hidden="true" className="w-5 shrink-0 text-right text-xs text-faint tnum">
                  {i + 1}
                </span>
                <div className="min-w-0 flex-1">{render(item, i)}</div>
                <div className="flex shrink-0 gap-0.5">
                  <IconButton size="sm" label={`Move ${name} up`} data-move="up" disabled={i === 0} onClick={() => shift(i, "up")}>
                    <IconChevronUp />
                  </IconButton>
                  <IconButton size="sm" label={`Move ${name} down`} data-move="down" disabled={i === items.length - 1} onClick={() => shift(i, "down")}>
                    <IconChevronDown />
                  </IconButton>
                  <IconButton
                    size="sm"
                    label={`Remove ${name}`}
                    disabled={items.length <= min}
                    onClick={() => {
                      setSaid(`${name} removed`);
                      onChange(items.filter((_, j) => j !== i));
                    }}
                  >
                    <IconTrash />
                  </IconButton>
                </div>
              </div>
              {body ? <div className="mt-1.5">{body(item, i)}</div> : null}
              {error ? (
                <p role="alert" className="mt-1 pl-7 text-xs text-danger">
                  {error}
                </p>
              ) : null}
            </li>
          );
        })}
      </ol>
      <p aria-live="polite" className="sr-only">
        {said}
      </p>
    </div>
  );
}

/* ---------- a list of short values ---------- */

/** Values as removable chips with an input that adds on Enter or comma. Order is kept: first is best. */
export function ChipInput({ label, values, onChange, placeholder, hint, error, lower, hideLabel }: { label: string; values: string[]; onChange: (v: string[]) => void; placeholder?: string; hint?: ReactNode; error?: string | undefined; lower?: boolean; hideLabel?: boolean }) {
  const [text, setText] = useState("");
  function add(raw: string) {
    const parts = raw
      .split(",")
      .map((s) => (lower ? s.trim().toLowerCase() : s.trim()))
      .filter((s) => s !== "" && !values.some((v) => v.toLowerCase() === s.toLowerCase()));
    if (parts.length > 0) onChange([...values, ...new Set(parts)]);
    setText("");
  }
  const box = (a: { id?: string; "aria-describedby"?: string | undefined; "aria-invalid"?: boolean | undefined; "aria-label"?: string }) => (
        <div className="flex flex-wrap items-center gap-1.5 rounded-md border border-line bg-surface p-1.5 focus-within:border-accent">
          {values.map((v) => (
            <span key={v} className="inline-flex h-6 items-center gap-1 rounded-sm border border-line bg-raised pl-1.5 text-xs">
              {v}
              <button type="button" aria-label={`Remove ${v} from ${label}`} className="rounded-sm p-0.5 text-faint hover:text-fg" onClick={() => onChange(values.filter((x) => x !== v))}>
                <IconX size={12} />
              </button>
            </span>
          ))}
          <input
            {...a}
            value={text}
            placeholder={values.length === 0 ? placeholder : undefined}
            onChange={(e) => (e.target.value.includes(",") ? add(e.target.value) : setText(e.target.value))}
            onKeyDown={(e) => {
              if (e.key === "Enter" && text.trim() !== "") {
                e.preventDefault();
                add(text);
              } else if (e.key === "Backspace" && text === "" && values.length > 0) {
                onChange(values.slice(0, -1));
              }
            }}
            onBlur={() => text.trim() !== "" && add(text)}
            className="h-6 min-w-16 flex-1 bg-transparent px-1 text-sm text-fg outline-none"
          />
        </div>
  );
  if (hideLabel) return box({ "aria-label": label });
  return (
    <Field label={label} hint={hint} error={error}>
      {box}
    </Field>
  );
}

function NumberField({ label, value, onChange, hint, error, step = 1, suffix }: { label: string; value: number; onChange: (n: number) => void; hint?: ReactNode; error?: string | undefined; step?: number | "any"; suffix?: string }) {
  return (
    <Field label={label} hint={hint} error={error}>
      {(a) => (
        <span className="flex items-center gap-1.5">
          <Input {...a} type="number" min={0} step={step} value={Number.isFinite(value) ? value : ""} onChange={(e) => onChange(e.target.value === "" ? 0 : Number(e.target.value))} className="tnum" />
          {suffix ? <span className="shrink-0 text-xs text-faint">{suffix}</span> : null}
        </span>
      )}
    </Field>
  );
}

function Choice<V extends string>({ label, value, onChange, options, hint, error }: { label: string; value: V; onChange: (v: V) => void; options: readonly (readonly [V, string])[]; hint?: ReactNode; error?: string | undefined }) {
  return (
    <Field label={label} hint={hint} error={error}>
      {(a) => (
        <Select {...a} value={value} onChange={(e) => onChange(e.target.value as V)}>
          {options.map(([v, text]) => (
            <option key={v} value={v}>
              {text}
            </option>
          ))}
        </Select>
      )}
    </Field>
  );
}

const STRICT_HINT = "Strict: a release whose name does not state this is rejected. Not strict: it is accepted with fewer or no points.";
const LEVEL3 = [
  ["ignore", "Ignore"],
  ["prefer", "Prefer"],
  ["avoid", "Avoid"],
] as const;
const SEADEX_HELP: Record<ProfileDocument["seadex"], string> = {
  ignore: "SeaDex is not asked.",
  prefer: "A SeaDex pick gets the highest score band.",
  require: "As prefer; when SeaDex lists the anime, every other release is rejected. An anime SeaDex does not list is not blocked.",
  upgrade_target: "As prefer; when SeaDex lists the anime, only its best pick meets the cutoff, so anything else stays upgradable.",
};
const UNCACHED_HELP: Record<ProfileDocument["uncached"], string> = {
  never: "A release the debrid cache does not hold is never downloaded.",
  fallback: "Sent to a backend marked uncached only after every candidate missed the cache.",
  prefer_best: "Sent to a backend marked uncached at the first miss of the best candidate.",
};

export interface ProfileEditorProps {
  value: ProfileDocument;
  onChange: (next: ProfileDocument) => void;
  /** Problems by document path (`resolution.preferred`, `sources[2]`), from the server. */
  errors: Errors;
  /** The full source ladder, best first. */
  sourceTiers: readonly string[];
}

/** The structured editor of a quality profile document. Controlled: it holds no copy of the document. */
export function ProfileEditor({ value: d, onChange, errors, sourceTiers }: ProfileEditorProps) {
  const set = <K extends keyof ProfileDocument>(key: K, v: ProfileDocument[K]) => onChange({ ...d, [key]: v });
  const addId = useId();
  const unused = sourceTiers.filter((t) => !d.sources.includes(t));
  const tiers = d.groups.tiers ?? {};
  const setTiers = (cls: string, list: string[][]) => set("groups", { ...d.groups, tiers: { ...tiers, [cls]: list } });

  return (
    <div className="grid items-start gap-4 xl:grid-cols-2" data-testid="profile-editor">
      <Card>
        <CardHeader title="Source tiers" description="The ladder, best first. A release from a source that is not listed is rejected; each rung above the last is worth more than everything below it." />
        <div className="flex flex-col gap-3 p-4">
          <OrderedList
            label="Source tiers, best first"
            testId="source-tiers"
            items={d.sources}
            onChange={(next) => set("sources", next)}
            itemKey={(s) => s}
            itemName={(s) => SOURCE_NAMES[s] ?? s}
            itemError={(i) => errors[`sources[${i}]`]}
            render={(s) => (
              <span className="flex items-center gap-2 text-sm">
                <span className="font-medium">{SOURCE_NAMES[s] ?? s}</span>
                <code className="text-xs text-faint">{s}</code>
              </span>
            )}
          />
          <Problem errors={errors} path="sources" />
          {unused.length > 0 ? (
            <div className="flex flex-wrap items-center gap-2">
              <label htmlFor={addId} className="text-xs text-muted">
                Add a tier at the bottom
              </label>
              <Select
                id={addId}
                className="w-auto"
                value=""
                onChange={(e) => {
                  if (e.target.value) set("sources", [...d.sources, e.target.value]);
                }}
              >
                <option value="">Choose…</option>
                {unused.map((t) => (
                  <option key={t} value={t}>
                    {SOURCE_NAMES[t] ?? t}
                  </option>
                ))}
              </Select>
            </div>
          ) : null}
          <p className="text-xs text-faint">
            Move a tier with its arrow buttons, or with <kbd>Alt</kbd> + <kbd>↑</kbd> / <kbd>↓</kbd> while it has focus.
          </p>
          <Checkbox label="Strict: reject a release whose source is unknown" checked={d.source_strict} onChange={(e) => set("source_strict", e.target.checked)} />
        </div>
      </Card>

      <Card>
        <CardHeader title="Resolution and cutoff" description="Heights in pixels. 0 means no bound." />
        <div className="flex flex-col gap-3 p-4">
          <div className="grid grid-cols-3 gap-3">
            <NumberField label="Minimum" value={d.resolution.min} onChange={(n) => set("resolution", { ...d.resolution, min: n })} suffix="p" />
            <NumberField label="Maximum" value={d.resolution.max} onChange={(n) => set("resolution", { ...d.resolution, max: n })} suffix="p" />
            <NumberField label="Preferred" value={d.resolution.preferred} onChange={(n) => set("resolution", { ...d.resolution, preferred: n })} suffix="p" error={errors["resolution.preferred"]} />
          </div>
          <Problem errors={errors} path="resolution" />
          <Checkbox label="Strict: reject a release whose resolution is unknown" checked={d.resolution.strict} onChange={(e) => set("resolution", { ...d.resolution, strict: e.target.checked })} />
          <hr className="border-line" />
          <p className="text-xs text-muted">The cutoff: an episode that has this source and resolution, both from a known value, is not upgraded further.</p>
          <div className="grid grid-cols-2 gap-3">
            <Choice
              label="Cutoff source"
              value={d.cutoff.source}
              onChange={(v) => set("cutoff", { ...d.cutoff, source: v })}
              options={[["", "No source cutoff"], ...d.sources.map((s) => [s, SOURCE_NAMES[s] ?? s] as const)]}
              error={errors["cutoff.source"]}
            />
            <NumberField label="Cutoff resolution" value={d.cutoff.resolution} onChange={(n) => set("cutoff", { ...d.cutoff, resolution: n })} suffix="p" error={errors["cutoff.resolution"]} />
          </div>
          <div className="grid grid-cols-2 gap-3">
            <Checkbox label="Allow upgrades" checked={d.upgrades.allowed} onChange={(e) => set("upgrades", { ...d.upgrades, allowed: e.target.checked })} />
            <NumberField label="Smallest score gain for an upgrade" value={d.upgrades.min_increment} onChange={(n) => set("upgrades", { ...d.upgrades, min_increment: n })} error={errors["upgrades.min_increment"]} />
          </div>
        </div>
      </Card>

      <Card>
        <CardHeader title="Audio" description={STRICT_HINT} />
        <div className="flex flex-col gap-3 p-4">
          <ChipInput label="Required audio languages" lower values={d.audio.required_languages ?? []} onChange={(v) => set("audio", { ...d.audio, required_languages: v })} placeholder="ja" hint="Lower-case codes such as ja and en. Enter or comma adds one." error={errors["audio.required_languages"]} />
          <Checkbox label="Strict audio language" hint="Most release names state no audio language; Japanese is then inferred, and a strict rule rejects it." checked={d.audio.strict} onChange={(e) => set("audio", { ...d.audio, strict: e.target.checked })} />
          <Choice
            label="Dual audio"
            value={d.audio.dual_audio}
            onChange={(v) => set("audio", { ...d.audio, dual_audio: v })}
            options={[
              ["ignore", "Ignore"],
              ["wanted", "Wanted: extra points"],
              ["required", "Required: reject without it"],
              ["unwanted", "Unwanted: reject with it"],
            ]}
            error={errors["audio.dual_audio"]}
          />
          <Checkbox label="Strict dual audio" checked={d.audio.dual_audio_strict} onChange={(e) => set("audio", { ...d.audio, dual_audio_strict: e.target.checked })} />
          <ChipInput label="Audio codecs, best first" values={d.audio.codec_ranks ?? []} onChange={(v) => set("audio", { ...d.audio, codec_ranks: v })} placeholder="FLAC" />
        </div>
      </Card>

      <Card>
        <CardHeader title="Subtitles" description={STRICT_HINT} />
        <div className="flex flex-col gap-3 p-4">
          <ChipInput label="Required subtitle languages" lower values={d.subtitles.required_languages ?? []} onChange={(v) => set("subtitles", { ...d.subtitles, required_languages: v })} placeholder="en" hint="Lower-case codes such as en. Enter or comma adds one." error={errors["subtitles.required_languages"]} />
          <Checkbox label="Strict subtitle language" checked={d.subtitles.strict} onChange={(e) => set("subtitles", { ...d.subtitles, strict: e.target.checked })} />
          <Choice
            label="ASS subtitles"
            value={d.subtitles.ass}
            onChange={(v) => set("subtitles", { ...d.subtitles, ass: v })}
            options={[
              ["ignore", "Ignore"],
              ["prefer", "Prefer"],
              ["require", "Require"],
            ]}
            error={errors["subtitles.ass"]}
          />
          <Checkbox label="Strict ASS: reject when the format is unknown" checked={d.subtitles.ass_strict} onChange={(e) => set("subtitles", { ...d.subtitles, ass_strict: e.target.checked })} />
          <Checkbox label="Reject releases whose subtitles are signs and songs only" checked={d.subtitles.reject_signs_only} onChange={(e) => set("subtitles", { ...d.subtitles, reject_signs_only: e.target.checked })} />
        </div>
      </Card>

      <Card className="xl:col-span-2">
        <CardHeader title="Release groups" description="A group's standing depends on the source, so each source class has its own tiers. Tier 1 is best; a group in no tier gets no group points." />
        <div className="grid gap-4 p-4 lg:grid-cols-3">
          {SOURCE_CLASSES.map((cls) => {
            const list = tiers[cls] ?? [];
            return (
              <fieldset key={cls} className="flex min-w-0 flex-col gap-2" data-testid={`group-tiers-${cls}`}>
                <legend className="mb-1 text-sm font-medium">
                  {SOURCE_CLASS_NAMES[cls]} <code className="text-xs font-normal text-faint">{cls}</code>
                </legend>
                {list.length === 0 ? <p className="text-xs text-faint">No tiers: no group is preferred for this class.</p> : null}
                <OrderedList
                  label={`Group tiers for ${SOURCE_CLASS_NAMES[cls]}, best first`}
                  items={list}
                  onChange={(next) => setTiers(cls, next)}
                  itemKey={(_, i) => `${cls}:${i}:${list.length}`}
                  itemName={(_, i) => `tier ${i + 1}`}
                  render={(groups, i) => (
                    <span className="text-xs font-medium text-muted">
                      Tier {i + 1} <span className="font-normal text-faint tnum">· {groups.length} {groups.length === 1 ? "group" : "groups"}</span>
                    </span>
                  )}
                  body={(groups, i) => <ChipInput hideLabel label={`Groups in tier ${i + 1} for ${SOURCE_CLASS_NAMES[cls]}`} values={groups} onChange={(v) => setTiers(cls, list.map((t, j) => (j === i ? v : t)))} placeholder="Group name" />}
                />
                <Problem errors={errors} path={`groups.tiers.${cls}`} />
                <div>
                  <Button size="sm" icon={<IconPlus />} disabled={list.length >= 9} onClick={() => setTiers(cls, [...list, []])}>
                    Add tier
                  </Button>
                </div>
              </fieldset>
            );
          })}
        </div>
        <div className="border-t border-line p-4">
          <ChipInput label="Rejected groups" values={d.groups.rejected ?? []} onChange={(v) => set("groups", { ...d.groups, rejected: v })} placeholder="Group name" hint="A release from one of these groups is rejected, whatever its source." />
        </div>
      </Card>

      <Card>
        <CardHeader title="SeaDex and the cache" />
        <div className="flex flex-col gap-3 p-4">
          <Choice
            label="SeaDex mode"
            value={d.seadex}
            onChange={(v) => set("seadex", v)}
            options={[
              ["ignore", "Ignore"],
              ["prefer", "Prefer"],
              ["require", "Require"],
              ["upgrade_target", "Upgrade target"],
            ]}
            hint={SEADEX_HELP[d.seadex]}
            error={errors.seadex}
          />
          <Choice
            label="Uncached releases"
            value={d.uncached}
            onChange={(v) => set("uncached", v)}
            options={[
              ["never", "Never download"],
              ["fallback", "Download as a fallback"],
              ["prefer_best", "Download the best at once"],
            ]}
            hint={UNCACHED_HELP[d.uncached]}
            error={errors.uncached}
          />
          <Choice
            label="Batches"
            value={d.batch}
            onChange={(v) => set("batch", v)}
            options={[
              ["prefer", "Prefer a batch"],
              ["neutral", "Neutral"],
              ["avoid", "Avoid a batch"],
            ]}
            error={errors.batch}
          />
          <NumberField label="Comparable margin" value={d.comparable_margin} onChange={(n) => set("comparable_margin", n)} hint="A release may cover an episode when its score is within this many points of the best one. 0 uses the default of 10,000, one group tier." error={errors.comparable_margin} />
        </div>
      </Card>

      <Card>
        <CardHeader title="Size and video" description="Size bounds in MiB. 0 means no bound. The per-minute bounds apply only when the runtime is known, which it never is today." />
        <div className="flex flex-col gap-3 p-4">
          <div className="grid grid-cols-2 gap-3">
            <NumberField label="Minimum per episode" step="any" value={d.size.min_mb_per_episode} onChange={(n) => set("size", { ...d.size, min_mb_per_episode: n })} suffix="MiB" />
            <NumberField label="Maximum per episode" step="any" value={d.size.max_mb_per_episode} onChange={(n) => set("size", { ...d.size, max_mb_per_episode: n })} suffix="MiB" />
            <NumberField label="Minimum per minute" step="any" value={d.size.min_mb_per_minute} onChange={(n) => set("size", { ...d.size, min_mb_per_minute: n })} suffix="MiB" />
            <NumberField label="Maximum per minute" step="any" value={d.size.max_mb_per_minute} onChange={(n) => set("size", { ...d.size, max_mb_per_minute: n })} suffix="MiB" />
          </div>
          <Problem errors={errors} path="size" />
          <hr className="border-line" />
          <ChipInput label="Preferred video codecs" values={d.video.prefer_codecs ?? []} onChange={(v) => set("video", { ...d.video, prefer_codecs: v })} placeholder="HEVC" hint="Families: H.264, HEVC, AV1." />
          <ChipInput label="Rejected video codecs" values={d.video.reject_codecs ?? []} onChange={(v) => set("video", { ...d.video, reject_codecs: v })} error={errors["video.reject_codecs"]} />
          <div className="grid grid-cols-2 gap-3">
            <Choice label="10-bit video" value={d.video.ten_bit} onChange={(v) => set("video", { ...d.video, ten_bit: v })} options={LEVEL3} error={errors["video.ten_bit"]} />
            <Choice label="HDR" value={d.video.hdr} onChange={(v) => set("video", { ...d.video, hdr: v })} options={LEVEL3} error={errors["video.hdr"]} />
          </div>
          <Choice
            label="Uncensored releases"
            value={d.uncensored}
            onChange={(v) => set("uncensored", v)}
            options={[
              ["ignore", "Ignore"],
              ["prefer", "Prefer"],
            ]}
            error={errors.uncensored}
          />
          <Choice
            label="Releases named in another script"
            value={d.foreign_release ?? "reject"}
            onChange={(v) => set("foreign_release", v)}
            options={[
              ["reject", "Reject unless they state the wanted languages"],
              ["ignore", "Treat like any other"],
            ]}
            error={errors.foreign_release}
          />
          <Checkbox label="Prefer a higher version (v2 over v1)" checked={d.prefer_higher_version} onChange={(e) => set("prefer_higher_version", e.target.checked)} />
          <ChipInput label="Preferred indexers, best first" values={d.preferred_indexers ?? []} onChange={(v) => set("preferred_indexers", v)} hint="Indexer names. A tie-break only." />
          <ChipInput label="Preferred backends, best first" values={d.preferred_backends ?? []} onChange={(v) => set("preferred_backends", v)} hint="Backend names." />
        </div>
      </Card>
    </div>
  );
}
