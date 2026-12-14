import { useMutation } from "@tanstack/react-query";
import { type FormEvent, useState } from "react";
import { api, ApiError } from "../../api/client";
import type { ExplainInput, Explanation } from "../../api/types";
import { SOURCE_NAMES } from "./logic";
import { Badge, Button, ErrorState, Field, Input, Select } from "../../ui/primitives";
import { AttrTable, DecisionView } from "./decision";

const UNITS = { MiB: 1024 ** 2, GiB: 1024 ** 3 } as const;
type Unit = keyof typeof UNITS;

/** What POST /quality-profiles/{id}/explain answered: attributes with provenance, then the decision. */
export function ExplanationView({ result }: { result: Explanation }) {
  return (
    <div className="flex flex-col gap-5" data-testid="explanation">
      <section aria-label="Parsed attributes" className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="text-sm font-semibold">Attributes</h3>
          {result.source_tier ? (
            <Badge tone="accent" title="The rung of the source ladder this release stands on">
              {SOURCE_NAMES[result.source_tier] ?? result.source_tier}
            </Badge>
          ) : (
            <Badge title="The release name states no source">source tier unknown</Badge>
          )}
          <span className="text-xs text-faint">
            group tiers of class <code>{result.source_class}</code>
          </span>
        </div>
        <p className="font-mono text-xs text-muted wrap-anywhere">{result.title}</p>
        <div className="rounded-md border border-line">
          <AttrTable attrs={result.attrs} />
        </div>
      </section>
      <section aria-label="Decision" className="flex flex-col gap-2">
        <h3 className="text-sm font-semibold">
          Decision under <span className="font-normal text-muted">{result.profile.name}</span>
        </h3>
        <DecisionView decision={result.decision} />
      </section>
    </div>
  );
}

/**
 * "Explain a release": a dry run of one release title against the saved
 * profile. Nothing is searched and no episode is resolved.
 */
export function ExplainPanel({ profileId, unsaved }: { profileId: number; unsaved?: boolean }) {
  const [title, setTitle] = useState("");
  const [size, setSize] = useState("");
  const [unit, setUnit] = useState<Unit>("MiB");
  const [episodes, setEpisodes] = useState("");
  const [seadex, setSeadex] = useState<"" | "best" | "alt">("");
  const explain = useMutation({
    mutationFn: () => {
      const body: ExplainInput = { title: title.trim() };
      const n = Number(size);
      if (size.trim() !== "" && Number.isFinite(n) && n > 0) body.size = Math.round(n * UNITS[unit]);
      const eps = Number(episodes);
      if (Number.isInteger(eps) && eps > 0) body.episodes = eps;
      if (seadex !== "") body.seadex = seadex;
      return api.post<Explanation>("/quality-profiles/{id}/explain", { params: { id: profileId }, body });
    },
  });
  const fields = explain.error instanceof ApiError ? explain.error.fields : {};
  const other = explain.error && Object.keys(fields).length === 0 ? explain.error : null;

  function submit(e: FormEvent) {
    e.preventDefault();
    if (title.trim() !== "") explain.mutate();
  }

  return (
    <div className="flex flex-col gap-4" data-testid="explain-panel">
      <form onSubmit={submit} className="flex flex-col gap-3" aria-label="Explain a release">
        <Field label="Release title" hint="Paste a release or file name. It is parsed and judged against the saved profile; nothing is searched or downloaded." error={fields.title}>
          {(a) => <Input {...a} value={title} onChange={(e) => setTitle(e.target.value)} placeholder="[Group] Show - 03 (1080p) [ABCD1234].mkv" className="font-mono" autoComplete="off" spellCheck={false} maxLength={1024} required />}
        </Field>
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-[minmax(0,13rem)_minmax(0,8rem)_minmax(0,11rem)_auto] sm:items-start">
          <Field label="Size" hint="Optional. Without it the size rule is skipped." error={fields.size ?? fields.episodes} className="col-span-2 sm:col-span-1">
            {(a) => (
              <span className="flex gap-1.5">
                <Input {...a} type="number" min={0} step="any" value={size} onChange={(e) => setSize(e.target.value)} className="tnum" />
                <Select aria-label="Size unit" className="w-22 shrink-0" value={unit} onChange={(e) => setUnit(e.target.value as Unit)}>
                  <option>MiB</option>
                  <option>GiB</option>
                </Select>
              </span>
            )}
          </Field>
          <Field label="Episodes" hint="Default 1.">
            {(a) => <Input {...a} type="number" min={1} max={2000} step={1} value={episodes} onChange={(e) => setEpisodes(e.target.value)} className="tnum" />}
          </Field>
          <Field label="SeaDex pick" error={fields.seadex}>
            {(a) => (
              <Select {...a} value={seadex} onChange={(e) => setSeadex(e.target.value as "" | "best" | "alt")}>
                <option value="">Not a pick</option>
                <option value="best">Best</option>
                <option value="alt">Alternative</option>
              </Select>
            )}
          </Field>
          <Button type="submit" variant="primary" busy={explain.isPending} disabled={title.trim() === ""} className="col-span-2 sm:col-span-1 sm:mt-5.5 sm:justify-self-start">
            Explain
          </Button>
        </div>
        {unsaved ? <p className="text-xs text-warn">The profile has unsaved changes. The explanation uses the saved version.</p> : null}
      </form>
      {other ? <ErrorState error={other} title="The release could not be explained" /> : null}
      {explain.data ? <ExplanationView result={explain.data} /> : null}
    </div>
  );
}
