import { useQuery } from "@tanstack/react-query";
import { getRouteApi } from "@tanstack/react-router";
import { dashboardQuery } from "../api/queries";
import { FindingsPanel, RulesPanel } from "../features/review/extras";
import { ReviewWorkspace } from "../features/review/ReviewWorkspace";
import type { ReviewView } from "../router";
import { Tabs } from "../ui/Tabs";

const route = getRouteApi("/app/review");

export function ReviewPage() {
  const search = route.useSearch();
  const navigate = route.useNavigate();
  const dashboard = useQuery(dashboardQuery);
  const view: ReviewView = search.view ?? "queue";
  return (
    <Tabs
      label="Review"
      value={view}
      onChange={(v) => void navigate({ search: v === "queue" ? {} : { view: v } })}
      items={[
        { value: "queue", label: "Queue", count: dashboard.data?.review.count },
        { value: "findings", label: "Link findings", count: dashboard.data?.source_findings?.open },
        { value: "rules", label: "Rules" },
      ]}
    >
      {view === "queue" ? (
        <ReviewWorkspace
          reason={search.reason}
          selectedId={search.id}
          onSelect={(id) => void navigate({ search: (prev) => ({ ...prev, id }), replace: true })}
          onReason={(reason) => void navigate({ search: reason ? { reason } : {} })}
        />
      ) : view === "findings" ? (
        <FindingsPanel />
      ) : (
        <RulesPanel />
      )}
    </Tabs>
  );
}
