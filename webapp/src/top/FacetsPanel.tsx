import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Loading, Tabs } from "@flanksource/clicky-ui/components";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import { ProcessFacetTable, SAMPLE_FACET_ORDER, SAMPLE_FACETS, type ProcessSampleFacet } from "@flanksource/clicky-ui/data";
import { fetchTopFacetsHeader, mergeFacetFrame, topFacetsStream, type FacetFrame, type GroupContext, type ProcessFacets } from "./api";
import { useRefreshInterval } from "../monitoring/RefreshControl";
import { useSnapshotQuery } from "../monitoring/useSnapshotQuery";

type FacetTab = "env" | ProcessSampleFacet;

/** Where a process runs and on whose behalf, by name where it has one: its agent session, cmux workspace and surface, and its checkout. */
function ContextList({ context }: { context: GroupContext }) {
  const rows: Array<[string, string, string | undefined]> = [];
  if (context.session) rows.push([`${context.agent ?? "agent"} session`, context.sessionTitle || context.session, context.session]);
  if (context.workspace) rows.push(["cmux workspace", context.workspaceTitle || context.workspace, context.workspace]);
  if (context.surface) rows.push(["cmux surface", context.surfaceTitle || context.surface, context.surface]);
  if (context.repo) rows.push(["Checkout", context.branch ? `${context.repo} @ ${context.branch}` : context.repo, undefined]);
  else if (context.cwd) rows.push(["Directory", context.cwd, undefined]);
  return (
    <div className="space-y-1">
      {rows.length > 0 && (
        <dl aria-label="Context" className="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1 text-sm">
          {rows.map(([label, value, id]) => (
            <div key={label} className="contents">
              <dt className="text-muted-foreground">{label}</dt>
              <dd className="min-w-0 truncate" title={id}>{value}</dd>
            </div>
          ))}
        </dl>
      )}
      {context.error && <p className="text-xs text-muted-foreground" role="note">Partly read: {context.error}</p>}
    </div>
  );
}

/** A facet's tab body: a loader until its first rows arrive, then its table, with how much of a large reading is still on its way. */
function DescriptorTab({ facet, facets }: { facet: ProcessSampleFacet; facets: ProcessFacets }) {
  const { counts, readAt, complete } = facets;
  if (!counts || !readAt) return <Loading label={`Reading ${SAMPLE_FACETS[facet].label.toLowerCase()}…`} />;
  const rows = facets.descriptors[facet];
  return (
    <div className="space-y-1">
      {!complete && rows.length < counts[facet] && (
        <p className="text-xs text-muted-foreground" role="status">Loaded {rows.length} of {counts[facet]}…</p>
      )}
      <ProcessFacetTable facet={facet} reading={{ rows, readAt }} />
    </div>
  );
}

/** One process's context and facets: its header (context and environment, secrets masked) read at once, and its open files, sockets, ports and connections streamed a page at a time over the shared event stream, then kept current by deltas. */
export function FacetsPanel({ pid }: { pid: number }) {
  const interval = useRefreshInterval();
  const client = useQueryClient();
  const [tab, setTab] = useState<FacetTab>("env");
  const key = ["top-facets", pid];
  const query = useSnapshotQuery<ProcessFacets, FacetFrame>({
    key,
    // A revisit keeps the descriptors it cached until the stream's reset replaces them.
    read: async ({ signal }) => {
      const header = await fetchTopFacetsHeader(pid, signal);
      const cached = client.getQueryData<ProcessFacets>(key);
      return cached ? { ...cached, header } : { header, descriptors: { openFiles: [], sockets: [], ports: [], connections: [] }, complete: false };
    },
    stream: topFacetsStream(pid, interval),
    merge: mergeFacetFrame,
  });
  const facets = query.data;
  const header = facets?.header;
  const tabs = [
    { id: "env", label: "Environment", count: header?.environment ? Object.keys(header.environment).length : 0 },
    ...SAMPLE_FACET_ORDER.map(facet => ({ id: facet, label: SAMPLE_FACETS[facet].label, count: facets?.counts?.[facet] ?? facets?.descriptors[facet].length ?? 0 })),
  ];
  return (
    <section aria-label={`Process ${pid}`} className="space-y-3 rounded-lg border border-border bg-card p-3">
      <div className="flex flex-wrap items-baseline gap-3">
        <h3 className="font-semibold">{header ? `${header.name} · pid ${pid}` : `pid ${pid}`}</h3>
        {facets?.readAt && <span className="text-xs text-muted-foreground">read {new Date(facets.readAt).toLocaleTimeString()}</span>}
      </div>
      {query.isPending && <Loading label={`Reading process ${pid}…`} />}
      {query.isError && <InlineError title={`Could not read process ${pid}`} error={query.error} onRetry={() => void query.refetch()} retrying={query.isFetching} />}
      {facets && header && (
        <>
          <ContextList context={header.context} />
          <Tabs tabs={tabs} value={tab} onChange={id => setTab(id as FacetTab)} />
          {tab === "env"
            ? <ProcessFacetTable facet="env" environment={header.environment} error={header.environmentError} />
            : <DescriptorTab facet={tab} facets={facets} />}
        </>
      )}
    </section>
  );
}
