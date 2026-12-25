import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useState } from "react";
import { api, ApiError } from "../api/client";
import { mediaServerQuery, qk } from "../api/queries";
import type { MediaServer, MediaServerInput, MediaServerTest } from "../api/types";
import { Dialog } from "../ui/Dialog";
import { IconCheck, IconPlus, IconTrash, IconX } from "../ui/icons";
import { Badge, Button, Checkbox, ErrorState, Field, IconButton, Input, Loading } from "../ui/primitives";
import { toast } from "../ui/Toast";

export function MediaServerSettings() {
  const q = useQuery(mediaServerQuery);
  if (q.isPending) return <Loading />;
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  return <MediaServerForm key={JSON.stringify(q.data)} initial={q.data} />;
}

function MediaServerForm({ initial }: { initial: MediaServer }) {
  const client = useQueryClient();
  const [enabled, setEnabled] = useState(initial.enabled);
  const [baseUrl, setBaseUrl] = useState(initial.base_url);
  const [apiKey, setApiKey] = useState("");
  const [libraryId, setLibraryId] = useState(initial.library_id);
  const [pathMap, setPathMap] = useState(initial.path_map ?? []);
  const [result, setResult] = useState<MediaServerTest | null>(null);
  const [clearing, setClearing] = useState(false);

  const body = (): MediaServerInput => {
    const b: MediaServerInput = {
      enabled,
      kind: "silo",
      base_url: baseUrl.trim(),
      library_id: libraryId.trim(),
      path_map: pathMap.filter((m) => m.from.trim() !== "" || m.to.trim() !== ""),
    };
    // The key is write-only: an empty value keeps the stored one.
    if (apiKey !== "") b.api_key = apiKey;
    return b;
  };

  const save = useMutation({
    mutationFn: () => api.put<MediaServer>("/settings/media-server", { body: body() }),
    onSuccess: () => {
      toast.ok("Media server settings saved");
      setApiKey("");
      return client.invalidateQueries({ queryKey: qk.mediaServer });
    },
  });
  const test = useMutation({
    mutationFn: () => api.post<MediaServerTest>("/settings/media-server/test", { body: body() }),
    onMutate: () => {
      setResult(null);
      if (save.isError) save.reset();
    },
    onSuccess: setResult,
  });
  // Removing the stored key is its own request: the server takes it only with the media server disabled and no new key.
  const clear = useMutation({
    mutationFn: () => api.put<MediaServer>("/settings/media-server", { body: { ...body(), enabled: false, api_key: "", clear_api_key: true } satisfies MediaServerInput }),
    onSuccess: () => {
      toast.ok("Media server key removed", "Notifications are off until a new key is saved.");
      setApiKey("");
      setClearing(false);
      return client.invalidateQueries({ queryKey: qk.mediaServer });
    },
    onError: (e) => {
      setClearing(false);
      toast.error("The key was not removed", e);
    },
  });
  const failed = save.error ?? test.error;
  const fields = failed instanceof ApiError ? failed.fields : {};
  const other = failed && Object.keys(fields).length === 0 ? failed : null;

  function submit(e: FormEvent) {
    e.preventDefault();
    if (test.isError) test.reset();
    save.mutate();
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-3" aria-label="Media server" inert={save.isPending || clear.isPending}>
      <Checkbox
        label="Notify the media server after a publish"
        hint="Kura asks Silo to scan the folders a publish changed. Kura never asks it to read files on Kura's behalf."
        checked={enabled}
        onChange={(e) => setEnabled(e.target.checked)}
      />
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Server URL" hint="http or https, without credentials, query or fragment." error={fields.base_url ?? fields.media_server}>
          {(a) => <Input {...a} type="url" value={baseUrl} onChange={(e) => setBaseUrl(e.target.value)} placeholder="http://silo.internal:8080" autoComplete="off" />}
        </Field>
        <Field
          label="API key"
          hint={initial.api_key_set ? "A key is stored. Leave empty to keep it." : "No key is stored yet."}
          error={fields.api_key}
        >
          {(a) => (
            <div className="flex items-center gap-2">
              <Input {...a} type="password" value={apiKey} onChange={(e) => setApiKey(e.target.value)} autoComplete="off" placeholder={initial.api_key_set ? "••••••••" : ""} />
              {initial.api_key_set ? (
                <Button onClick={() => setClearing(true)} data-testid="media-server-clear-key">
                  Clear
                </Button>
              ) : null}
            </div>
          )}
        </Field>
      </div>
      <Dialog
        open={clearing}
        onClose={() => setClearing(false)}
        size="sm"
        title="Remove the stored key?"
        description="Kura forgets the media server's API key and switches the notifications off, because an enabled media server needs a key. The other fields are saved as they are shown."
        footer={
          <>
            <Button variant="ghost" onClick={() => setClearing(false)}>
              Keep the key
            </Button>
            <Button variant="danger" busy={clear.isPending} onClick={() => clear.mutate()}>
              Remove key
            </Button>
          </>
        }
      >
        <p className="text-sm text-muted">To use the media server again, enter a key and enable the notifications.</p>
      </Dialog>
      <Field label="Library ID" hint="The media server's library, a positive number. Optional." error={fields.library_id}>
        {(a) => <Input {...a} value={libraryId} onChange={(e) => setLibraryId(e.target.value)} inputMode="numeric" className="max-w-40" />}
      </Field>
      <fieldset className="flex flex-col gap-2">
        <legend className="text-xs font-medium text-muted">Path map</legend>
        <p className="text-xs text-faint">A presentation root as Kura sees it, and the same directory as the media server sees it.</p>
        {pathMap.map((m, i) => (
          <div key={i} className="flex items-center gap-2">
            <Input
              aria-label={`Path map ${i + 1}: Kura path`}
              value={m.from}
              placeholder="/srv/kura/library"
              className="font-mono"
              onChange={(e) => setPathMap(pathMap.map((x, j) => (j === i ? { ...x, from: e.target.value } : x)))}
            />
            <span aria-hidden="true" className="text-faint">→</span>
            <Input
              aria-label={`Path map ${i + 1}: media server path`}
              value={m.to}
              placeholder="/media/anime"
              className="font-mono"
              onChange={(e) => setPathMap(pathMap.map((x, j) => (j === i ? { ...x, to: e.target.value } : x)))}
            />
            <IconButton label={`Remove path map ${i + 1}`} onClick={() => setPathMap(pathMap.filter((_, j) => j !== i))}>
              <IconTrash />
            </IconButton>
          </div>
        ))}
        {fields.path_map ? <p className="text-xs text-danger">{fields.path_map}</p> : null}
        <div>
          <Button size="sm" icon={<IconPlus />} onClick={() => setPathMap([...pathMap, { from: "", to: "" }])}>
            Add mapping
          </Button>
        </div>
      </fieldset>

      {result ? (
        <div role="status" className="rounded-md border border-line bg-raised p-3 text-sm" data-testid="media-server-test">
          <p className="flex flex-wrap items-center gap-2 font-medium">
            {result.ok ? <IconCheck className="text-ok" /> : <IconX className="text-danger" />}
            {result.ok ? "The server accepted the credential" : "The test failed"}
            {result.state ? <Badge tone={result.ok ? "ok" : "danger"}>{result.state.replace(/_/g, " ")}</Badge> : null}
            {result.status ? <span className="text-xs text-faint tnum">HTTP {result.status}</span> : null}
          </p>
          {result.detail ? <p className="mt-1 text-muted wrap-anywhere">{result.detail}</p> : null}
          {result.note ? <p className="mt-1 text-xs text-faint">{result.note}</p> : null}
          {result.ok ? <p className="mt-1 text-xs text-faint">A pass shows the credential works. It does not show that scans work.</p> : null}
        </div>
      ) : null}
      {other ? <ErrorState error={other} title="The request failed" /> : null}

      <div className="flex flex-wrap justify-end gap-2">
        <Button busy={test.isPending} onClick={() => test.mutate()}>
          Test connection
        </Button>
        <Button type="submit" variant="primary" busy={save.isPending}>
          Save
        </Button>
      </div>
    </form>
  );
}
