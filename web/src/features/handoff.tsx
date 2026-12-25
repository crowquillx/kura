import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { type FormEvent, useEffect, useState } from "react";
import { api, ApiError } from "../api/client";
import { qk } from "../api/queries";
import type { EpisodeRef, Handoff } from "../api/types";
import { bytes, episodeText, num } from "../lib/format";
import { Dialog } from "../ui/Dialog";
import { IconPlus } from "../ui/icons";
import { Badge, Button, Checkbox, ErrorState, Field, Input, Loading, Textarea } from "../ui/primitives";
import { toast } from "../ui/Toast";
import { parseEpisodes } from "./monitor";
import { OwnedNote } from "./ownership";

/** The largest file the server takes (acquire.MaxHandFile). */
const MAX_FILE = 16 << 20;

interface PickedFile {
  name: string;
  kind: "torrent" | "nzb";
  base64: string;
}

type Source = { magnet: string } | { nzb_url: string } | { torrent_base64: string; file_name: string } | { nzb_base64: string; file_name: string };

/** What the text box holds: a magnet link, an NZB link, or nothing usable. */
export function textSource(text: string): Source | "unknown" | null {
  const t = text.trim();
  if (!t) return null;
  if (/^magnet:\?/i.test(t)) return { magnet: t };
  if (/^https?:\/\//i.test(t)) return { nzb_url: t };
  return "unknown";
}

function readFile(f: File): Promise<PickedFile> {
  const lower = f.name.toLowerCase();
  const kind = lower.endsWith(".torrent") ? "torrent" : lower.endsWith(".nzb") ? "nzb" : null;
  if (!kind) return Promise.reject(new Error("Choose a .torrent or an .nzb file."));
  if (f.size > MAX_FILE) return Promise.reject(new Error("The file is larger than 16 MiB."));
  return new Promise((resolve, reject) => {
    const r = new FileReader();
    r.onerror = () => reject(new Error("The file could not be read."));
    r.onload = () => {
      const url = String(r.result ?? "");
      resolve({ name: f.name, kind, base64: url.slice(url.indexOf(",") + 1) });
    };
    r.readAsDataURL(f);
  });
}

export interface HandoffButtonProps {
  aid: number;
  title: string;
  size?: "sm" | "md";
}

/** Opens the hand-off dialog for one anime. */
export function HandoffButton({ aid, title, size }: HandoffButtonProps) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button size={size} icon={<IconPlus size={14} />} onClick={() => setOpen(true)} data-testid="handoff-open">
        Hand over a release
      </Button>
      {open ? <HandoffDialog aid={aid} title={title} onClose={() => setOpen(false)} /> : null}
    </>
  );
}

/**
 * A release a person hands to the download backend for this anime: a magnet
 * or NZB link pasted, or a .torrent or .nzb chosen. Kura reads it first (a
 * dry run) and shows what it found; the person can correct the episodes.
 */
export function HandoffDialog({ aid, title, onClose }: { aid: number; title: string; onClose: () => void }) {
  const client = useQueryClient();
  const navigate = useNavigate();
  const [text, setText] = useState("");
  const [typed, setTyped] = useState("");
  const [file, setFile] = useState<PickedFile | null>(null);
  const [readingFile, setReadingFile] = useState(false);
  const [fileError, setFileError] = useState<string | null>(null);
  const [name, setName] = useState("");
  const [typedName, setTypedName] = useState("");
  const [episodes, setEpisodes] = useState("");
  const [edited, setEdited] = useState(false);
  const [override, setOverride] = useState(false);

  // The text and the name are read after a pause, not at every key.
  useEffect(() => {
    const t = setTimeout(() => {
      setTyped(text);
      setTypedName(name);
    }, 400);
    return () => clearTimeout(t);
  }, [text, name]);
  const settled = text === typed && name === typedName;

  const fromText = textSource(typed);
  const source: Source | null = file
    ? file.kind === "torrent"
      ? { torrent_base64: file.base64, file_name: file.name }
      : { nzb_base64: file.base64, file_name: file.name }
    : fromText && fromText !== "unknown"
      ? fromText
      : null;
  const extra = typedName.trim() ? { title: typedName.trim() } : {};
  // A file can be megabytes of base64: the key names it instead of holding it.
  const sourceKey = file ? `file:${file.kind}:${file.name}:${file.base64.length}:${file.base64.slice(0, 64)}` : source ? JSON.stringify(source) : "";

  const preview = useQuery({
    queryKey: ["handoff-preview", aid, sourceKey, extra.title ?? ""] as const,
    queryFn: ({ signal }) => api.post<Handoff>("/acquisitions/handoff", { body: { aid, ...source, ...extra, dry_run: true }, signal }),
    enabled: source !== null,
    retry: false,
    gcTime: 0,
    staleTime: Infinity,
    // Another name for the same release keeps the last answer on screen while it is read again.
    placeholderData: (last, query) => (query?.queryKey[2] === sourceKey ? last : undefined),
  });

  // The episodes follow what Kura read until the person changes them.
  const read = preview.data;
  const shown = edited ? episodes : read ? episodeText(read.coverage) : "";
  const refs: EpisodeRef[] | null = shown.trim() ? parseEpisodes(shown, aid) : [];
  const submit = useMutation({
    mutationFn: () =>
      api.post<Handoff>("/acquisitions/handoff", {
        body: { aid, ...source, ...extra, ...(edited && refs && refs.length > 0 ? { episodes: refs } : {}), ...(override ? { override_owned_elsewhere: true } : {}) },
      }),
    onSuccess: (r) => {
      toast.ok("Handed over", `${r.title} · acquisition ${r.acquisition_id ?? ""}`);
      void client.invalidateQueries({ queryKey: qk.acquisitions });
      onClose();
      if (r.acquisition_id) void navigate({ to: "/acquisitions/$id", params: { id: String(r.acquisition_id) } });
    },
  });
  const err = submit.error instanceof ApiError ? submit.error : null;
  const needEpisodes = err?.code === "need_episodes" || (read !== undefined && read.coverage.length === 0 && (!edited || !refs || refs.length === 0));
  const ownedRefused = err?.code === "owned_elsewhere" || (read?.owned_elsewhere && read.owned_elsewhere_policy === "refuse");

  async function pick(f: File | undefined) {
    setFileError(null);
    if (!f) return;
    setReadingFile(true);
    try {
      const p = await readFile(f);
      setFile(p);
      setText("");
      setTyped("");
      setEdited(false);
    } catch (e) {
      setFileError(e instanceof Error ? e.message : String(e));
    } finally {
      setReadingFile(false);
    }
  }

  function go(e: FormEvent) {
    e.preventDefault();
    if (canSubmit) submit.mutate();
  }

  // What is sent is what the server read, and that is what the form shows now.
  const canSubmit = settled && !readingFile && !preview.isPlaceholderData && source !== null && read !== undefined && refs !== null && (read.coverage.length > 0 || (refs?.length ?? 0) > 0) && read.backends.length > 0 && (!ownedRefused || override);

  return (
    <Dialog
      open
      onClose={onClose}
      size="lg"
      title={`Hand over a release for ${title}`}
      description="Paste a magnet or NZB link, or choose a .torrent or .nzb. Kura sends it to your download backend as it is, and identifies its files as this anime."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" type="submit" form="handoff-form" busy={submit.isPending} disabled={!canSubmit} data-testid="handoff-submit">
            Hand over
          </Button>
        </>
      }
    >
      <form id="handoff-form" onSubmit={go} className="flex flex-col gap-4" data-testid="handoff-form">
        <Field label="Magnet or NZB link" error={fromText === "unknown" && !file ? "Not a magnet link (magnet:?…) or an http(s) address." : undefined}>
          {(a) => (
            <Textarea
              {...a}
              rows={2}
              value={text}
              onChange={(e) => {
                setText(e.target.value);
                setFile(null);
                setEdited(false);
              }}
              placeholder="magnet:?xt=urn:btih:… or https://…/release.nzb"
              className="font-mono text-xs"
              data-autofocus=""
              spellCheck={false}
            />
          )}
        </Field>
        <div className="flex flex-wrap items-center gap-3 text-sm">
          <label className="inline-flex cursor-pointer items-center gap-2 rounded-md border border-line px-3 py-1.5 hover:bg-hover">
            <input type="file" accept=".torrent,.nzb,application/x-bittorrent,application/x-nzb" className="sr-only" onChange={(e) => void pick(e.target.files?.[0])} data-testid="handoff-file" />
            Choose a .torrent or .nzb
          </label>
          {file ? (
            <span className="min-w-0 truncate text-muted">
              {file.name} <Badge>{file.kind}</Badge>
            </span>
          ) : null}
          {fileError ? <span className="text-danger">{fileError}</span> : null}
        </div>

        {source === null ? null : preview.isPending ? (
          <Loading label="Reading the release" />
        ) : preview.isError ? (
          <ErrorState error={preview.error} title="Kura could not read this release" />
        ) : read ? (
          <div className="flex flex-col gap-3 rounded-md border border-line p-3" data-testid="handoff-preview">
            <div>
              <p className="break-words font-medium">{read.title}</p>
              <p className="mt-0.5 text-xs text-faint">
                {read.protocol} · {read.size > 0 ? bytes(read.size) : "size unknown"}
                {read.file_count > 0 ? ` · ${num(read.file_count)} ${read.file_count === 1 ? "file" : "files"}` : ""}
                {read.info_hash ? <> · <span className="font-mono">{read.info_hash.slice(0, 12)}…</span></> : null}
              </p>
            </div>
            {read.files.length > 1 ? (
              <details className="text-xs text-muted">
                <summary className="cursor-pointer">The files</summary>
                <ul className="mt-1 max-h-40 overflow-auto pl-3">
                  {read.files.map((f) => (
                    <li key={f.name} className="break-all">
                      {f.name} <span className="text-faint">· {bytes(f.size)}</span>
                    </li>
                  ))}
                </ul>
              </details>
            ) : null}
            <p className="text-sm">
              {read.backends.length > 0 ? (
                <>
                  Goes to <strong>{read.backends.join(", ")}</strong>.
                </>
              ) : (
                <span className="text-warn">No enabled backend takes {read.protocol} releases.</span>
              )}{" "}
              {read.decision.accepted ? <span className="text-muted">The quality profile accepts it.</span> : <span className="text-muted">The quality profile would not pick it ({(read.decision.rejections ?? []).map((r) => r.code).join(", ") || "no reason given"}); it is your call.</span>}
            </p>
            {read.warnings.length > 0 ? (
              <ul className="flex flex-col gap-1 text-sm text-warn" data-testid="handoff-warnings">
                {read.warnings.map((w) => (
                  <li key={w}>{w}</li>
                ))}
              </ul>
            ) : null}
            {read.owned_elsewhere ? (
              <>
                <OwnedNote owned={read.owned_elsewhere} policy={read.owned_elsewhere_policy} />
                {ownedRefused ? <Checkbox label="Hand it over anyway" hint="The ownership policy refuses it without this." checked={override} onChange={(e) => setOverride(e.target.checked)} /> : null}
              </>
            ) : null}
          </div>
        ) : null}

        {read ? (
          <Field
            label="Episodes it holds"
            hint={read.coverage_from === "name" && !edited ? "Read from the release's name. AniDB numbers: 1-3, 5, S1." : "AniDB numbers: 1-3, 5, S1. A letter names the kind (S special, C credit, T trailer, P parody, O other)."}
            error={refs === null ? "Not understood. Write numbers and ranges such as 1-3, 5, S1." : needEpisodes && (!refs || refs.length === 0) ? "The name names no episode of this anime: say which ones it holds." : undefined}
          >
            {(a) => (
              <Input
                {...a}
                value={shown}
                onChange={(e) => {
                  setEpisodes(e.target.value);
                  setEdited(true);
                }}
                className="font-mono"
                data-testid="handoff-episodes"
              />
            )}
          </Field>
        ) : null}
        {source ? (
          <details className="text-sm">
            <summary className="cursor-pointer text-muted">Name</summary>
            <div className="mt-2">
              <Field label="Release name" hint="Replaces the name the release states, for one that states none or a wrong one.">
                {(a) => <Input {...a} value={name} onChange={(e) => setName(e.target.value)} />}
              </Field>
            </div>
          </details>
        ) : null}
        {err && err.code !== "need_episodes" ? <ErrorState error={err} title="Kura did not hand it over" /> : submit.error && !err ? <ErrorState error={submit.error} title="Kura did not hand it over" /> : null}
      </form>
    </Dialog>
  );
}
