import { useEffect, useRef } from "react";
import { Loading, Select } from "@flanksource/clicky-ui/components";
import { Callout, DataTable, TimeseriesPanel, type DataTableColumn, type TimeseriesSeries } from "@flanksource/clicky-ui/data";
import { InlineError, useRouter } from "@flanksource/clicky-ui/rpc";
import { queryOptions, useQuery, useQueryClient } from "@tanstack/react-query";
import { useSearchState } from "../jvm/state";
import { fetchHistory, refreshMs, type Bucket, type KindCount, type RecordStore } from "./api";

const queryKeys = ["window"] as const;
const windows = [
  { value: "1h", label: "1 hour", hours: 1 },
  { value: "24h", label: "24 hours", hours: 24 },
  { value: "7d", label: "7 days", hours: 7 * 24 },
  { value: "30d", label: "30 days", hours: 30 * 24 },
];
const columns: DataTableColumn<KindCount>[] = [
  { key: "kind", label: "Kind", grow: true },
  { key: "count", label: "Records", align: "right" },
];

function ActivityHistory({ store }: { store: RecordStore }) {
  const [search, setSearch] = useSearchState(queryKeys);
  const window = windows.find(option => option.value === search.window) ?? windows[0]!;
  const client = useQueryClient();
  const historyQuery = (hours: number) => queryOptions({
    queryKey: ["storage", "history", store.id, hours, store.active],
    staleTime: 5_000,
    queryFn: async ({ signal }) => {
      if (hours === 1) return fetchHistory(store.id, signal);
      const minute = 60_000;
      const anchor = await client.fetchQuery({ queryKey: ["storage", "history", store.id, 1, store.active], staleTime: 5_000, queryFn: ({ signal }) => fetchHistory(store.id, signal) });
      const until = Date.parse(anchor.until);
      return fetchHistory(store.id, signal, { from: new Date(until - hours * 60 * minute).toISOString(), until: new Date(until).toISOString() });
    },
  });
  const history = useQuery({ ...historyQuery(window.hours), retry: false, refetchInterval: refreshMs });
  const series = (key: keyof Pick<Bucket, "ingestRate" | "queryRate">): TimeseriesSeries[] => {
    const id = `${store.id}/${key}/${store.active ? "active" : "historical"}`;
    return [{ id, load: async () => {
      const { buckets } = await client.fetchQuery(historyQuery(window.hours));
      return { id, points: buckets.map(bucket => ({ at: bucket.start, value: bucket[key] })) };
    } }];
  };
  return <section aria-label="Activity history" className="space-y-3">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h3 className="text-sm font-semibold">Activity history</h3>
      <label className="flex items-center gap-2 text-sm">History window
        <Select value={window.value} options={windows} onChange={event => setSearch({ window: event.target.value })} />
      </label>
    </div>
    {history.isPending && <Loading label="Loading activity history…" />}
    {history.error && <InlineError title="Could not load activity history" error={history.error} onRetry={() => void history.refetch()} />}
    {history.data && <div className="grid min-w-0 gap-3 lg:grid-cols-2">
      {([{ key: "ingestRate", title: "Ingestion · rows/s" }, { key: "queryRate", title: "Queries · queries/s" }] as const).map(({ key, title }) =>
        history.data.buckets.some(bucket => bucket[key] !== null)
          ? <TimeseriesPanel key={key} title={title} series={series(key)} range={window.value} refreshMs={refreshMs} variant="line" />
          : <div key={key} className="rounded-lg border border-border bg-card p-3 text-sm"><div className="font-medium">{title}</div><p className="mt-2 text-muted-foreground">No data in this window.</p></div>)}
    </div>}
  </section>;
}

export function StoreDetail({ store }: { store: RecordStore }) {
  const heading = useRef<HTMLHeadingElement>(null);
  const { renderLink } = useRouter();
  useEffect(() => heading.current?.focus(), []);
  return <section aria-label={`${store.name} store details`} className="min-w-0 space-y-3 rounded-lg border border-border p-3">
    <div className="flex items-center justify-between gap-2">
      <h2 ref={heading} tabIndex={-1} className="min-w-0 break-words font-semibold">{store.name}</h2>
      {renderLink({ to: "/storage", className: "shrink-0 text-sm text-primary hover:underline", children: "All stores" })}
    </div>
    <p className="break-all font-mono text-xs text-muted-foreground">{store.path}</p>
    {store.error && <Callout variant="warning">{store.error}</Callout>}
    <section aria-label="Records by kind" className="space-y-2">
      <h3 className="text-sm font-semibold">Records by kind</h3>
      <DataTable data={store.kinds} columns={columns} getRowId={row => row.kind} showFullscreenControl={false} emptyMessage="No kinds recorded." />
    </section>
    <ActivityHistory store={store} />
  </section>;
}
