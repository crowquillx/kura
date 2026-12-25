import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api } from "../api/client";
import { profilesQuery, qk } from "../api/queries";
import type { BulkMonitorAction, BulkMonitorResult, MonitorMode } from "../api/types";
import { MONITOR_MODES } from "../api/types";
import { num } from "../lib/format";
import { Dialog } from "../ui/Dialog";
import { Button, ErrorState, Field, Select } from "../ui/primitives";
import { toast } from "../ui/Toast";
import { MODE } from "./monitor";

const DONE: Record<BulkMonitorAction, string> = {
  monitor: "Monitored",
  unmonitor: "Monitors switched off",
  set_profile: "Profile changed",
  set_mode: "Mode changed",
  search: "Searches queued",
};

const TITLE: Record<BulkMonitorAction, string> = {
  monitor: "Monitor",
  unmonitor: "Stop monitoring",
  set_profile: "Change the quality profile of",
  set_mode: "Change what is monitored for",
  search: "Search now for",
};

const EXPLAIN: Record<BulkMonitorAction, string> = {
  monitor: "Each anime gets a monitor with this profile and mode; a switched-off monitor is switched on again and keeps its settings.",
  unmonitor: "Each monitor is switched off and keeps its settings, so monitoring again restores them. Nothing in the library changes.",
  set_profile: "Each monitor judges releases by this profile from now on. An anime without a monitor is left out.",
  set_mode: "Each monitor looks for these episodes from now on. An anime without a monitor is left out.",
  search: "Kura asks the indexers now for what each monitor wants, one anime after another. An anime without a monitor, or with a switched-off one, is left out.",
};

/**
 * One action on the selected anime of the library, through POST
 * /monitors/bulk, after a confirmation. It answers per anime; the ones
 * refused are handed back so the selection keeps them.
 */
export function BulkMonitorDialog({ action, aids, onClose, onDone }: { action: BulkMonitorAction; aids: number[]; onClose: () => void; onDone: (refused: number[]) => void }) {
  const client = useQueryClient();
  const profiles = useQuery(profilesQuery);
  const list = profiles.data?.items ?? [];
  const [profile, setProfile] = useState<number | null>(null);
  const [mode, setMode] = useState<MonitorMode>(action === "monitor" ? "all" : "missing");
  const profileId = profile ?? list[0]?.id ?? null;
  const needsProfile = action === "monitor" || action === "set_profile";
  const needsMode = action === "monitor" || action === "set_mode";
  const go = useMutation({
    mutationFn: () =>
      api.post<BulkMonitorResult>("/monitors/bulk", {
        body: { aids, action, ...(needsProfile && profileId !== null ? { profile_id: profileId } : {}), ...(needsMode ? { mode } : {}) },
      }),
    onSuccess: (r) => {
      const refused = r.results.filter((x) => !x.ok);
      if (refused.length === 0) toast.ok(DONE[action], `${num(r.succeeded)} anime`);
      else toast.error(`${num(r.succeeded)} done, ${num(r.failed)} refused`, new Error(refused.map((x) => `AniDB ${x.aid}: ${x.message || x.code}`).join("; ")));
      for (const k of [qk.anime, qk.monitors, qk.calendar, qk.jobs]) void client.invalidateQueries({ queryKey: k });
      onDone(refused.map((x) => x.aid));
    },
    onError: (e) => toast.error("Nothing was changed", e),
  });
  const what = `${num(aids.length)} anime`;
  return (
    <Dialog
      open
      onClose={onClose}
      size="sm"
      title={`${TITLE[action]} ${what}?`}
      description={EXPLAIN[action]}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant={action === "unmonitor" ? "danger" : "primary"} busy={go.isPending} disabled={needsProfile && profileId === null} onClick={() => go.mutate()} data-autofocus="">
            {action === "unmonitor" ? "Stop monitoring" : action === "search" ? "Search" : action === "monitor" ? "Monitor" : "Change"} {what}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3">
        {needsProfile ? (
          profiles.isLoadingError ? (
            <ErrorState error={profiles.error} retry={() => void profiles.refetch()} />
          ) : list.length === 0 && !profiles.isPending ? (
            <p className="text-sm text-warn">No quality profile exists yet. Create one under Settings → Quality first.</p>
          ) : (
            <Field label="Quality profile">
              {(a) => (
                <Select {...a} value={profileId ?? ""} onChange={(e) => setProfile(Number(e.target.value))}>
                  {list.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
          )
        ) : null}
        {needsMode ? (
          <Field label="Monitor" hint={MODE[mode].hint}>
            {(a) => (
              <Select {...a} value={mode} onChange={(e) => setMode(e.target.value as MonitorMode)}>
                {MONITOR_MODES.filter((m) => m !== "selected").map((m) => (
                  <option key={m} value={m}>
                    {MODE[m].name}
                  </option>
                ))}
              </Select>
            )}
          </Field>
        ) : null}
      </div>
    </Dialog>
  );
}
