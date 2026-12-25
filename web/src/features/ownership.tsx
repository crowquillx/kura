import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { api } from "../api/client";
import { ownershipConflictsQuery, qk, settingsQuery } from "../api/queries";
import type { OwnedElsewhere, OwnedPolicy, Settings } from "../api/types";
import { cx, dateTime, num, relative } from "../lib/format";
import { IconFolder } from "../ui/icons";
import { Pagination } from "../ui/Pagination";
import { Badge, Card, EmptyState, ErrorState, Field, Loading, Select } from "../ui/primitives";
import { toast } from "../ui/Toast";

export const OWNED_POLICY_KEY = "acquire.owned_elsewhere";

export const POLICIES: { value: OwnedPolicy; label: string; explanation: string }[] = [
  { value: "refuse", label: "Refuse", explanation: "Monitors and RSS skip such an anime. A person can still grab one release after confirming an override." },
  { value: "warn", label: "Warn", explanation: "Such an anime is acquired, and each acquisition is marked and reported as a conflict." },
  { value: "allow", label: "Allow", explanation: "Such an anime is acquired like any other. Conflicts are still listed." },
];

export function policyText(policy: string): string {
  return POLICIES.find((p) => p.value === policy)?.explanation ?? "";
}

/** The folder inside the reference root where the anime was seen. */
export function ownedPath(o: Pick<OwnedElsewhere, "show_folder" | "season_folder">): string {
  return [o.show_folder, o.season_folder].filter(Boolean).join("/");
}

/** One sentence on what was found where. */
export function ownedSentence(o: OwnedElsewhere): string {
  return o.relation === "same"
    ? `The reference library “${o.root}” already holds this anime.`
    : `The reference library “${o.root}” already holds another part of this franchise (AniDB ${o.via_aid}).`;
}

/**
 * Owned elsewhere, as a badge. With `interactive` the sentence is on
 * focus and tap; otherwise (inside a link, or where a row's only buttons
 * are its actions) it is spoken with the badge and kept as a hover hint.
 */
export function OwnedBadge({ owned, className, interactive = false }: { owned: OwnedElsewhere; className?: string; interactive?: boolean }) {
  const meaning = `${ownedSentence(owned)} ${ownedPath(owned)}`;
  const text = owned.relation === "same" ? "owned elsewhere" : "franchise owned elsewhere";
  return (
    <span data-testid="owned-elsewhere-badge" data-relation={owned.relation} className={cx("inline-flex", className)}>
      {!interactive ? (
        <Badge tone="info" title={meaning}>
          {text}
          <span className="sr-only">. {meaning}</span>
        </Badge>
      ) : (
        <Badge tone="info" help={meaning}>
          {text}
        </Badge>
      )}
    </span>
  );
}

/** The explanation shown wherever an owned anime is looked at closely. */
export function OwnedNote({ owned, policy, className }: { owned: OwnedElsewhere; policy?: OwnedPolicy | undefined; className?: string }) {
  return (
    <div className={cx("flex flex-col gap-1.5 rounded-md border border-info/30 bg-info-soft p-3 text-sm", className)} data-testid="owned-elsewhere-note" data-relation={owned.relation}>
      <p>
        <strong>{owned.relation === "same" ? "Owned by a reference library." : "Its franchise is owned by a reference library."}</strong> {ownedSentence(owned)}
      </p>
      <p className="flex items-start gap-1.5 font-mono text-xs text-muted">
        <IconFolder size={14} className="mt-px shrink-0" />
        <span className="min-w-0 wrap-anywhere">{ownedPath(owned)}</span>
      </p>
      <p className="text-xs text-muted">
        A reference library belongs to another tool. Kura reads its folder names to learn what it holds, and never reads its files or writes to it.
        {policy ? <> Acquisition policy: <strong className="text-fg">{policy}</strong>. {policyText(policy)}</> : null}{" "}
        <Link to="/ownership" className="underline decoration-line-strong underline-offset-2 hover:text-fg">
          All ownership conflicts
        </Link>
      </p>
    </div>
  );
}

/** The `acquire.owned_elsewhere` setting as one select that saves at once. */
export function OwnedPolicyControl() {
  const client = useQueryClient();
  const q = useQuery(settingsQuery);
  const save = useMutation({
    mutationFn: (value: string) => api.patch<Settings>("/settings", { body: { [OWNED_POLICY_KEY]: value } }),
    onSuccess: (next, value) => {
      client.setQueryData(qk.settings, next);
      void client.invalidateQueries({ queryKey: qk.ownership });
      toast.ok("Ownership policy saved", value);
    },
    onError: (e) => toast.error("The policy was not saved", e),
  });
  const entry = q.data?.settings[OWNED_POLICY_KEY];
  if (q.isPending) return <Loading />;
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  if (!entry) return <p className="text-sm text-muted">This server has no ownership policy setting.</p>;
  const value = typeof entry.value === "string" ? entry.value : "refuse";
  const options = entry.options && entry.options.length > 0 ? entry.options : POLICIES.map((p) => p.value);
  return (
    <Field label="When a reference library already holds an anime or its franchise" hint={policyText(value)} className="max-w-xl">
      {(a) => (
        <Select {...a} value={value} disabled={save.isPending} onChange={(e) => save.mutate(e.target.value)} data-testid="owned-policy">
          {options.map((o) => (
            <option key={o} value={o}>
              {POLICIES.find((p) => p.value === o)?.label ?? o}
            </option>
          ))}
        </Select>
      )}
    </Field>
  );
}

const PAGE = 50;
export type Relation = "same" | "franchise";

/** Library anime that a reference library already holds, itself or through its franchise. */
export function ConflictList({ relation, offset, onRelation, onOffset }: { relation: Relation | undefined; offset: number; onRelation: (r: Relation | undefined) => void; onOffset: (o: number, replace?: boolean) => void }) {
  const q = useQuery(ownershipConflictsQuery(relation, PAGE, offset));
  if (q.isPending) return <Loading />;
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  const d = q.data;
  const same = d.by_relation.same ?? 0;
  const franchise = d.by_relation.franchise ?? 0;
  return (
    <div className="flex flex-col gap-3" data-testid="ownership-conflicts">
      <div className="flex flex-wrap items-center gap-3">
        <Select aria-label="Relation" className="w-auto" value={relation ?? ""} onChange={(e) => onRelation(e.target.value === "same" || e.target.value === "franchise" ? e.target.value : undefined)}>
          <option value="">All conflicts ({num(same + franchise)})</option>
          <option value="same">The same anime ({num(same)})</option>
          <option value="franchise">Another part of the franchise ({num(franchise)})</option>
        </Select>
        <span className="text-sm text-muted tnum" data-testid="ownership-total">
          {num(d.total)} {d.total === 1 ? "conflict" : "conflicts"}
        </span>
      </div>
      {d.items.length === 0 ? (
        <Card>
          <EmptyState title={relation ? "No conflict of this kind" : "No ownership conflicts"}>
            {relation
              ? "Choose another relation, or all."
              : "Nothing in Kura's library is also held by a reference library. A conflict appears here when a scan of a reference root finds an anime, or a member of its franchise, that Kura's library holds too."}
          </EmptyState>
        </Card>
      ) : (
        <Card className={cx(q.isPlaceholderData && "opacity-60")}>
          <table className="rtable" data-testid="ownership-table">
            <thead>
              <tr>
                <th>Anime</th>
                <th>Relation</th>
                <th>Held by</th>
                <th className="num">Files in Kura</th>
                <th>Detected</th>
              </tr>
            </thead>
            <tbody>
              {d.items.map((c) => (
                <tr key={c.anime_id} data-testid="ownership-row">
                  <td data-label="Anime">
                    <div className="min-w-0">
                      <Link to="/anime/$id" params={{ id: String(c.anime_id) }} className="font-medium hover:text-accent">
                        {c.title}
                      </Link>
                      <span className="block text-xs text-faint tnum">AniDB {c.aid}</span>
                    </div>
                  </td>
                  <td data-label="Relation">
                    <div className="min-w-0">
                      <Badge tone="info">{c.owned_elsewhere.relation === "same" ? "same anime" : "franchise"}</Badge>
                      {c.owned_elsewhere.relation === "franchise" ? <span className="mt-0.5 block text-xs text-faint tnum">through AniDB {c.owned_elsewhere.via_aid}</span> : null}
                    </div>
                  </td>
                  <td data-label="Held by">
                    <div className="min-w-0">
                      <span className="font-medium">{c.owned_elsewhere.root}</span>
                      <span className="block font-mono text-xs text-muted wrap-anywhere">{ownedPath(c.owned_elsewhere)}</span>
                    </div>
                  </td>
                  <td data-label="Files in Kura" className="num">
                    {num(c.assets)}
                  </td>
                  <td data-label="Detected" title={dateTime(c.detected_at)}>
                    {relative(c.detected_at)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </Card>
      )}
      <Pagination total={d.total} limit={PAGE} offset={offset} stale={q.isPlaceholderData} onChange={onOffset} label="Conflict pages" />
    </div>
  );
}
