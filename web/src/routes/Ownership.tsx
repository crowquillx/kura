import { getRouteApi, Link } from "@tanstack/react-router";
import { ConflictList, OwnedPolicyControl } from "../features/ownership";
import { IconChevronLeft } from "../ui/icons";
import { Card, CardHeader, PageHeader } from "../ui/primitives";
import { Term } from "../ui/Term";

const route = getRouteApi("/app/ownership");
const PAGE = 50;

export function OwnershipPage() {
  const search = route.useSearch();
  const navigate = route.useNavigate();
  const page = search.page ?? 1;
  return (
    <>
      <Link to="/" className="mb-4 inline-flex items-center gap-1 rounded-sm text-sm text-muted hover:text-fg">
        <IconChevronLeft /> Dashboard
      </Link>
      <PageHeader
        title={<Term term="ownership_conflict">Ownership conflicts</Term>}
        description={
          <>
            Anime in Kura's library that a <Term term="reference_library" /> already holds, itself or through another part of its franchise. Kura changes nothing in either place: this list is for a person to decide where each one should live.
          </>
        }
      />
      <div className="flex flex-col gap-4">
        <Card>
          <CardHeader
            title="Acquisition policy"
            description={
              <>
                What Kura does before acquiring such an anime. Reference roots are added under{" "}
                <Link to="/settings/$section" params={{ section: "storage" }} className="underline underline-offset-2 hover:text-fg">
                  Settings → Storage roots
                </Link>
                .
              </>
            }
          />
          <div className="p-4">
            <OwnedPolicyControl />
          </div>
        </Card>
        <ConflictList
          relation={search.relation}
          offset={(page - 1) * PAGE}
          onRelation={(relation) => void navigate({ search: relation ? { relation } : {} })}
          onOffset={(o, replace) => void navigate({ replace, search: (prev) => ({ ...prev, page: o / PAGE + 1 > 1 ? o / PAGE + 1 : undefined }) })}
        />
      </div>
    </>
  );
}
