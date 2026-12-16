import { Button, DetailEmptyState, Loading } from "@flanksource/clicky-ui/components";
import { Badge, DataTable, type DataTableColumn } from "@flanksource/clicky-ui/data";
import { InlineError, useRouter } from "@flanksource/clicky-ui/rpc";
import { formatBytes } from "@flanksource/clicky-ui/utils";
import { useQuery } from "@tanstack/react-query";
import { PageSlot } from "../layout/PageSlot";
import { fetchStores, refreshMs, type RecordStore } from "./api";
import { StoreDetail } from "./StoreDetail";

const rateFormat = new Intl.NumberFormat(undefined, { maximumSignificantDigits: 3 });
const countFormat = new Intl.NumberFormat();
const rate = (value: number | null) => value === null ? "No data" : rateFormat.format(value);
const href = (store: RecordStore) => `/storage/${encodeURIComponent(store.id)}`;
const status = (store: RecordStore) => store.active ? "Active" : store.archived ? "Archived copy" : "Historical";

const columns: DataTableColumn<RecordStore>[] = [
  { key: "name", label: "Store", minWidth: 180, grow: true, render: (_, store) => <div className="min-w-0">
    <div className="truncate font-medium" title={store.name}>{store.name}</div>
    <div className="truncate font-mono text-xs text-muted-foreground" title={store.path}>{store.id}</div>
  </div> },
  { key: "status", label: "Status", accessor: status, render: (_, store) => <div className="flex flex-wrap items-center gap-1">
    <Badge size="sm" tone={store.active ? "success" : "neutral"} clickToCopy={false}>{status(store)}</Badge>
    {store.error && <span className="text-xs text-destructive" title={store.error}>Inspection incomplete</span>}
  </div> },
  { key: "recordCount", label: "Records", align: "right", render: (_, store) => store.recordCount === null ? "—" : countFormat.format(store.recordCount) },
  { key: "kinds", label: "Kinds", minWidth: 140, accessor: store => store.kinds.map(item => item.kind).join(", "), render: (_, store) => {
    const names = store.kinds.map(item => item.kind).join(", ");
    return <span className="block truncate" title={names}>{names || "—"}</span>;
  } },
  { key: "sizeBytes", label: "Size", align: "right", render: (_, store) => store.sizeBytes === null ? "—" : formatBytes(store.sizeBytes) },
  { key: "ingestRate", label: "Rows/s", align: "right", render: (_, store) => rate(store.ingestRate) },
  { key: "queryRate", label: "Queries/s", align: "right", render: (_, store) => rate(store.queryRate) },
];

function StoreTable({ title, rows, selected }: { title: string; rows: RecordStore[]; selected: string | undefined }) {
  const { navigate } = useRouter();
  return <section className="min-w-0 space-y-2" aria-label={title}>
    <h2 className="text-sm font-semibold">{title}</h2>
    <DataTable data={rows} columns={columns} getRowId={store => store.id} getRowHref={href}
      onRowClick={store => navigate(href(store))} selectedRowId={selected ?? null}
      showFullscreenControl={false} emptyMessage={`No ${title.toLowerCase()} stores.`} />
  </section>;
}

export default function StoragePage({ storeId }: { storeId: string | undefined }) {
  const stores = useQuery({ queryKey: ["storage"], queryFn: ({ signal }) => fetchStores(signal), retry: false, refetchInterval: refreshMs });
  const selected = stores.data?.find(store => store.id === storeId);
  const { renderLink } = useRouter();
  return <div className="flex min-h-0 min-w-0 flex-1 flex-col gap-3 overflow-auto">
    <PageSlot name="nav"><h1 className="text-sm font-semibold">Storage</h1></PageSlot>
    <PageSlot name="actions">
      <span className="text-sm text-muted-foreground" title="Rates use up to five completed minutes">Record stores</span>
      <Button size="sm" variant="outline" onClick={() => void stores.refetch()} disabled={stores.isFetching}>Refresh</Button>
    </PageSlot>
    {stores.isPending && <Loading variant="centered" label="Loading record stores…" />}
    {stores.error && <InlineError title="Could not list record stores" error={stores.error} onRetry={() => void stores.refetch()} />}
    {stores.data?.length === 0 && <DetailEmptyState label="No record stores found." />}
    {stores.data && stores.data.length > 0 && <>
      <StoreTable title="Active" rows={stores.data.filter(store => store.active)} selected={storeId} />
      <StoreTable title="Historical" rows={stores.data.filter(store => !store.active)} selected={storeId} />
    </>}
    {selected && <StoreDetail key={selected.id} store={selected} />}
    {storeId && stores.data && !selected && <DetailEmptyState label="Record store unavailable" description={renderLink({ to: "/storage", children: "Back to Storage" })} />}
  </div>;
}
