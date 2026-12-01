import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api } from "../api/client";
import { backupsQuery, qk, settingsQuery } from "../api/queries";
import type { BackupList, Enqueued } from "../api/types";
import { bytes, dateTime, num, relative } from "../lib/format";
import { IconAlert, IconDownload } from "../ui/icons";
import { buttonClass, Button, Card, CardHeader, Checkbox, EmptyState, ErrorState, Loading } from "../ui/primitives";
import { toast } from "../ui/Toast";
import { SettingsForm, type SettingText } from "./settingsForm";

/** Shown wherever the secrets are locked: the key file does not fit the database. */
export function SecretsLockedNote({ className }: { className?: string }) {
  return (
    <div role="alert" className={`flex items-start gap-2 rounded-lg border border-danger/30 bg-danger-soft p-4 text-sm ${className ?? ""}`} data-testid="secrets-locked">
      <IconAlert className="mt-0.5 shrink-0 text-danger" />
      <div className="min-w-0">
        <p className="font-semibold text-danger">Stored secrets are locked</p>
        <p className="mt-1 text-muted">
          The key file is not the one this database was sealed with, so Kura cannot read the indexer keys, backend secrets, media-server key or AniDB password it stores. Indexers and backends cannot be added or changed until this is
          settled: put the original <code>secret.key</code> back and restart, or run <code>kura secrets reset --yes</code> and enter the secrets again.
        </p>
      </div>
    </div>
  );
}

const TEXT: Record<string, SettingText> = {
  "backup.schedule_hours": { title: "Hours between scheduled backups" },
  "backup.keep": { title: "Scheduled backups kept" },
};

export function BackupTable({ data }: { data: BackupList }) {
  if (data.items.length === 0) {
    return <EmptyState title="No backups yet">{data.schedule_hours > 0 ? `The first scheduled one is written within ${data.schedule_hours} hours of the server starting. Or create one now.` : "Scheduled backups are off. Create one now."}</EmptyState>;
  }
  return (
    <table className="rtable" data-testid="backups-table">
      <thead>
        <tr>
          <th>Archive</th>
          <th className="num">Size</th>
          <th>Written</th>
          <th>
            <span className="sr-only">Actions</span>
          </th>
        </tr>
      </thead>
      <tbody>
        {data.items.map((b) => (
          <tr key={b.name} data-testid="backup-row">
            <td data-label="Archive">
              <span className="font-mono text-xs wrap-anywhere">{b.name}</span>
            </td>
            <td data-label="Size" className="num">
              {bytes(b.size)}
            </td>
            <td data-label="Written" title={dateTime(b.modified_at)}>
              {relative(b.modified_at)}
            </td>
            <td data-label="">
              <div className="flex justify-end">
                {/* A same-origin address the session cookie opens; the browser saves the stream to disk. */}
                <a href={b.download_url} download={b.name} className={buttonClass("secondary", "sm")} aria-label={`Download ${b.name}`}>
                  <IconDownload size={14} /> Download
                </a>
              </div>
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

/** Settings → Backups: the archives, one made now, and the schedule. */
export function BackupsScreen() {
  const client = useQueryClient();
  const q = useQuery(backupsQuery);
  const settings = useQuery(settingsQuery);
  const [withImages, setWithImages] = useState(false);
  const create = useMutation({
    mutationFn: () => api.post<Enqueued>("/backups", { body: { with_images: withImages } }),
    onSuccess: (r) => {
      toast.ok(r.created ? "Backup queued" : "A backup is already queued", `Job ${r.job_id} · the archive appears in the list when it is written`);
      void client.invalidateQueries({ queryKey: qk.jobs });
    },
    onError: (e) => toast.error("The backup was not queued", e),
  });
  return (
    <div className="flex flex-col gap-4" data-testid="backups-settings">
      {q.data?.secrets === "locked" ? <SecretsLockedNote /> : null}
      <Card>
        <CardHeader
          title="Backups"
          description={
            q.data
              ? q.data.schedule_hours > 0
                ? `A backup is written every ${q.data.schedule_hours} hours; the newest ${q.data.keep} scheduled ones are kept.`
                : "Scheduled backups are off."
              : "Archives of the database and the dataset files, in the backups folder of the data directory."
          }
          actions={
            <Button variant="primary" busy={create.isPending} onClick={() => create.mutate()} data-testid="backup-create">
              Create backup now
            </Button>
          }
        />
        <div className="border-b border-line px-4 py-3">
          <Checkbox label="Include the image cache" hint="Posters and stills Kura downloaded. They can be downloaded again, and make the archive much larger." checked={withImages} onChange={(e) => setWithImages(e.target.checked)} />
        </div>
        {q.isPending ? (
          <Loading />
        ) : q.isError ? (
          <div className="p-4">
            <ErrorState error={q.error} retry={() => void q.refetch()} />
          </div>
        ) : (
          <>
            <BackupTable data={q.data} />
            {q.data.total > 0 ? (
              <p className="border-t border-line px-4 py-2.5 text-xs text-faint tnum">
                {num(q.data.total)} {q.data.total === 1 ? "archive" : "archives"}
              </p>
            ) : null}
          </>
        )}
      </Card>

      <Card className="p-4" data-testid="backup-key-statement">
        <h2 className="text-sm font-semibold">The secret key is not in these backups</h2>
        <p className="mt-1.5 max-w-[85ch] text-sm text-muted">
          A backup made here, or by the schedule, never contains the secret key file. It does contain the whole database: password, session and API-key hashes, and the stored secrets as ciphertext that only the key file can open. Keep a
          copy of <code>secret.key</code> somewhere these archives are not; without it a restored Kura starts with its secrets locked and they must be entered again. Only <code>kura backup --with-key</code> on the command line puts the key
          into an archive, and that archive must be guarded like the data directory itself.
        </p>
      </Card>

      <section aria-labelledby="backup-schedule" className="flex flex-col gap-2">
        <h2 id="backup-schedule" className="text-sm font-semibold">
          Schedule and retention
        </h2>
        {settings.isPending ? <Loading /> : settings.isError ? <ErrorState error={settings.error} retry={() => void settings.refetch()} /> : <SettingsForm data={settings.data} names={["backup.schedule_hours", "backup.keep"]} label="Backup schedule" text={TEXT} />}
      </section>
    </div>
  );
}
