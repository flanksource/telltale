import { useCallback, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { CacheBrowser, type QueryBrowserRequest, type QueryBrowserResult, type DataTableFilterLookupResult } from "@flanksource/clicky-ui/data";
import { ConnectionQueryWorkspace, fetchJSON, mergeProviderOptions, queryBrowserOptionsSchema, useInspection, type BrowserDescriptor, type CatalogNode, type EsSearch, type QueryModeTransition } from "@flanksource/clicky-ui/profiles";
import { Combobox, DetailEmptyState, Loading, type ComboboxOption } from "@flanksource/clicky-ui/components";
import { InlineError, useRouter } from "@flanksource/clicky-ui/rpc";
import { useConnectionDashboard } from "@flanksource/clicky-ui/connections";
import { PageSlot } from "../layout/PageSlot";

function QueryWorkspace({ id, descriptor }: { id: string; descriptor: BrowserDescriptor }) {
  const baseUrl = `/api/v1/connection/${encodeURIComponent(id)}/browser`;
  const [query, setQuery] = useState(() => new URLSearchParams(window.location.search).get("q") ?? descriptor.defaultQuery ?? "");
  const [selection, setSelection] = useState<Record<string, unknown>>({});
  const [options, setOptions] = useState<Record<string, unknown>>(descriptor.initialOptions ?? {});
  const [database, setDatabase] = useState("");
  const [search, setSearch] = useState<EsSearch>();
  const inspection = useInspection({
    cacheKey: "query-inspection", id, baseUrl, enabled: descriptor.catalog === true,
    database, fallbackDatabase: String(descriptor.initialOptions?.database ?? ""),
    target: descriptor.target?.kind === "index" ? String(options[descriptor.target.option] ?? "") : "",
    ...(typeof options.targetKind === "string" ? { targetKind: options.targetKind } : {}),
  });
  const sqlite = inspection.data && "driver" in inspection.data && inspection.data.driver === "sqlite";
  const sqlDatabase = sqlite ? "" : inspection.sqlDatabase;
  const activeOptions = useMemo(() => mergeProviderOptions({ layers: [descriptor.initialOptions, selection], database: sqlDatabase, keepTargetKind: true }), [descriptor.initialOptions, selection, sqlDatabase]);
  const execute = useCallback((request: QueryBrowserRequest) => fetchJSON<QueryBrowserResult>(`${baseUrl}/query`, {
    method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ ...request, options: mergeProviderOptions({ layers: [request.options], database: sqlDatabase, keepTargetKind: true }) }),
  }), [baseUrl, sqlDatabase]);
  const changeQuery = (value: string) => {
    setQuery(value);
    const params = new URLSearchParams(window.location.search);
    if (value) params.set("q", value); else params.delete("q");
    window.history.replaceState(null, "", `${window.location.pathname}${params.size ? `?${params}` : ""}`);
  };
  return <ConnectionQueryWorkspace
    id={id} title="Query" descriptor={descriptor} inspection={inspection}
    onDatabaseChange={next => { setDatabase(next); setSelection({}); setOptions({}); }} query={query} onQueryChange={changeQuery}
    options={activeOptions} onOptionsChange={setOptions} optionsSchema={queryBrowserOptionsSchema(descriptor)}
    onCatalogSelect={(node: CatalogNode) => { changeQuery(node.query ?? ""); setSelection(node.options ?? {}); setOptions(node.options ?? {}); }}
    search={search} onSearchChange={(transition: QueryModeTransition) => { setSearch(transition.search); changeQuery(transition.query); }}
    compileBaseUrl={baseUrl} execute={execute}
    lookupFilterValues={request => fetchJSON<DataTableFilterLookupResult>(`${baseUrl}/filters/values`, {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(request),
    })}
    className="min-h-0 flex-1"
  />;
}

function SelectedConnection({ id }: { id: string }) {
  const baseUrl = `/api/v1/connection/${encodeURIComponent(id)}/browser`;
  const descriptor = useQuery({ queryKey: ["query-descriptor", id], queryFn: () => fetchJSON<BrowserDescriptor>(baseUrl), retry: false });
  if (descriptor.isPending) return <Loading variant="centered" label="Loading query capabilities…" />;
  if (descriptor.error) return <InlineError title="Could not read the connection's query capabilities" error={descriptor.error} retrying={descriptor.isFetching} onRetry={() => void descriptor.refetch()} />;
  if (descriptor.data.kind === "cache") return <CacheBrowser baseUrl={baseUrl} className="min-h-0 flex-1" />;
  return <QueryWorkspace key={id} id={id} descriptor={descriptor.data} />;
}

const connectionLabel = (connection: { name: string; namespace?: string }) => `${connection.namespace ? `${connection.namespace}/` : ""}${connection.name}`;

export default function QueryPage({ selected }: { selected?: string }) {
  const { navigate, renderLink } = useRouter();
  const connections = useConnectionDashboard({ apiBase: "/api/v1" });
  const options: ComboboxOption[] = (connections.data?.connections ?? []).map(connection => ({
    value: connection.id,
    label: connectionLabel(connection),
    selectedLabel: connection.name,
    trailing: <span className="text-[11px] text-muted-foreground">{connection.type}</span>,
  }));
  return <div className="flex h-full min-h-0 min-w-0 flex-col gap-3">
    <PageSlot name="nav"><h1 className="whitespace-nowrap text-sm font-semibold" title="Explore a connection using its provider’s query, catalog, and schema">Query</h1></PageSlot>
    <PageSlot name="actions">
      <Combobox
        ariaLabel="Connection" label="Connection" placeholder="Choose a connection…" className="w-80 max-w-full" size="sm"
        options={options} value={selected ?? ""} loading={connections.isPending} allowCustomValue={false}
        onChange={id => navigate(id ? `/query/${encodeURIComponent(id)}` : "/query")}
      />
      {renderLink({ to: "/connections", children: "Manage connections", className: "ml-auto text-sm text-primary underline" })}
    </PageSlot>
    {connections.error && <InlineError title="Could not list the connections" error={connections.error} retrying={connections.isFetching} onRetry={() => void connections.refetch()} />}
    {!selected && connections.data?.connections.length === 0 && <DetailEmptyState label="No connections configured." description={<>{renderLink({ to: "/connections", children: "Add a connection", className: "underline" })} to begin querying.</>} />}
    {selected && <SelectedConnection key={selected} id={selected} />}
  </div>;
}
