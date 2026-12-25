import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useState } from "react";
import { api, ApiError } from "../api/client";
import { qk, seadexQuery } from "../api/queries";
import type { SeaDexConfig, SeaDexTest } from "../api/types";
import { IconCheck, IconX } from "../ui/icons";
import { Button, Checkbox, ErrorState, Field, Input, Loading } from "../ui/primitives";
import { toast } from "../ui/Toast";

export function SeaDexSettings() {
  const q = useQuery(seadexQuery);
  if (q.isPending) return <Loading />;
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  return <SeaDexForm key={JSON.stringify(q.data)} initial={q.data} />;
}

function SeaDexForm({ initial }: { initial: SeaDexConfig }) {
  const client = useQueryClient();
  const [enabled, setEnabled] = useState(initial.enabled);
  const [baseUrl, setBaseUrl] = useState(initial.base_url);
  const [hours, setHours] = useState(String(initial.cache_hours));
  const [anilist, setAnilist] = useState("");
  const [result, setResult] = useState<SeaDexTest | null>(null);
  const dirty = enabled !== initial.enabled || baseUrl.trim() !== initial.base_url || Number(hours) !== initial.cache_hours;

  const save = useMutation({
    mutationFn: () => api.put<SeaDexConfig>("/settings/seadex", { body: { enabled, base_url: baseUrl.trim(), cache_hours: Number(hours) || 0 } }),
    onSuccess: (next) => {
      toast.ok("SeaDex settings saved");
      client.setQueryData(qk.seadex, next);
    },
  });
  const test = useMutation({
    mutationFn: () => api.post<SeaDexTest>("/settings/seadex/test", { body: anilist.trim() ? { anilist_id: Number(anilist) } : {} }),
    onMutate: () => {
      setResult(null);
      if (save.isError) save.reset();
    },
    onSuccess: setResult,
  });
  const failed = save.error ?? test.error;
  const fields = failed instanceof ApiError ? failed.fields : {};
  const wrongId = /^([1-9]\d*)?$/.test(anilist.trim()) ? undefined : "A whole number, 1 or more.";
  const other = failed && Object.keys(fields).length === 0 ? failed : null;

  function submit(e: FormEvent) {
    e.preventDefault();
    if (test.isError) test.reset();
    save.mutate();
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-3" aria-label="SeaDex" inert={save.isPending}>
      <Checkbox
        label="Ask SeaDex which releases it recommends"
        hint="Used by profiles whose SeaDex mode is not “ignore”. A release is a pick by info hash, or by an exact file list when SeaDex hides the hash."
        checked={enabled}
        onChange={(e) => setEnabled(e.target.checked)}
      />
      <div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_10rem]">
        <Field label="Server URL" hint="http or https, without credentials, query or fragment." error={fields.base_url ?? fields.seadex}>
          {(a) => <Input {...a} type="url" value={baseUrl} onChange={(e) => setBaseUrl(e.target.value)} autoComplete="off" className="font-mono" />}
        </Field>
        <Field label="Cache, hours" hint="How long an entry is reused." error={fields.cache_hours}>
          {(a) => <Input {...a} type="number" min={1} step={1} value={hours} onChange={(e) => setHours(e.target.value)} className="tnum" />}
        </Field>
      </div>

      {result ? (
        <div role="status" className="rounded-md border border-line bg-raised p-3 text-sm" data-testid="seadex-test">
          <p className="flex flex-wrap items-center gap-2 font-medium">
            {result.ok ? <IconCheck className="text-ok" /> : <IconX className="text-danger" />}
            {result.ok ? "SeaDex answered" : "The test failed"}
          </p>
          {result.ok ? (
            <p className="mt-1 text-muted">
              AniList entry <span className="tnum">{result.anilist_id}</span>: {result.found ? `listed, with ${result.torrents ?? 0} torrents` : "not listed"}.
            </p>
          ) : null}
          {result.detail ? <p className="mt-1 text-muted wrap-anywhere">{result.detail}</p> : null}
          <p className="mt-1 text-xs text-faint wrap-anywhere">
            Asked <code>{result.base_url}</code>, the saved address.
          </p>
        </div>
      ) : null}
      {other ? <ErrorState error={other} title="The request failed" /> : null}

      <div className="flex flex-wrap items-end justify-end gap-2">
        <Field label="AniList ID to ask for" className="mr-auto w-40" error={wrongId ?? fields.anilist_id}>
          {(a) => <Input {...a} value={anilist} onChange={(e) => setAnilist(e.target.value)} inputMode="numeric" placeholder="1" className="tnum" />}
        </Field>
        <Button busy={test.isPending} disabled={dirty || wrongId !== undefined} title={dirty ? "Save first: the test uses the saved settings" : undefined} onClick={() => test.mutate()}>
          Test connection
        </Button>
        <Button type="submit" variant="primary" busy={save.isPending}>
          Save
        </Button>
      </div>
    </form>
  );
}
