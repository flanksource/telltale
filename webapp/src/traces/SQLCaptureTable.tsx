import { useState } from "react";
import { CodeBlock, DataTable, JsonView, type DataTableColumn } from "@flanksource/clicky-ui/data";
import type { FilterBarLookupMultiFilter } from "@flanksource/clicky-ui/components";
import { formatDuration } from "@flanksource/clicky-ui/utils";
import { sqlServerCellRenderers } from "./SQLServerTop";

const LOOKUPS: Record<string, string> = {
  op: "Op",
  tables: "Tables",
  connection: "Connection",
  driver: "Driver",
  database: "Database",
  engine: "Engine",
  api: "API",
  phase: "Phase",
  completion: "Completion",
  incomplete: "Incomplete",
  sqlUnavailableReason: "SQL unavailable reason",
  operationId: "Operation ID",
  traceId: "Trace ID",
  spanId: "Span ID",
  repeatKey: "Repeat key",
  truncated: "Truncated",
};

const lookupColumns: DataTableColumn[] = Object.entries(LOOKUPS).map(([key, label]) => ({
  key, label, filterKey: key, filterable: false,
  ...(key === "tables" || key === "truncated" ? { kind: "tags" as const } : {}),
}));
const columns: DataTableColumn[] = [
  { key: "startedAt", label: "Time", kind: "timestamp", shrink: true },
  { key: "sql", label: "SQL statement", grow: true, minWidth: 340, maxWidth: 720, render: (value, row) =>
    row.sqlUnavailableReason && !value ? <span className="text-muted-foreground">{String(row.sqlUnavailableReason)}</span> : sqlServerCellRenderers.sql(value) },
  { key: "durationMs", label: "Duration", align: "right", filterKind: "duration", filterUnit: "ms", render: value =>
    typeof value === "number" ? <span className="whitespace-nowrap tabular-nums">{formatDuration(value)}</span> : "—" },
  { key: "rows", label: "Rows", align: "right", filterKind: "number", render: value => (
    typeof value === "number" && value >= 0 ? <span className="tabular-nums">{value.toLocaleString()}</span> : "—"
  ) },
  ...lookupColumns,
  { key: "error", label: "Error", render: value => value ? <span className="text-destructive">{String(value)}</span> : null },
  { key: "batchSize", label: "Batch size", align: "right", filterKind: "number" },
  { key: "args", label: "Arguments" },
  { key: "resource", label: "Resource" },
];
const visibleLookups = new Set(["op", "tables", "connection", "driver"]);
const hidden = [...Object.keys(LOOKUPS).filter(key => !visibleLookups.has(key)), "error", "batchSize", "args", "resource"];

function lookupTokens(value: unknown): string[] {
  if (Array.isArray(value)) return value.flatMap(lookupTokens);
  return (typeof value === "string" && value !== "") || typeof value === "boolean" || typeof value === "number" ? [String(value)] : [];
}

export function SQLCaptureTable({ stream, rows }: { stream: string; rows: Record<string, unknown>[] }) {
  const [params, setParams] = useState(() => new URLSearchParams(window.location.search));
  const filters: FilterBarLookupMultiFilter[] = Object.entries(LOOKUPS).map(([key, label]) => {
    const param = `sqlFilter.${stream}.${key}`;
    return {
      key, label, kind: "lookup-multi", value: params.getAll(param),
      options: [...new Set(rows.flatMap(row => lookupTokens(row[key])))].sort().map(value => ({ value, label: value })),
      onChange: values => {
        const url = new URL(window.location.href);
        url.searchParams.delete(param);
        for (const value of values) url.searchParams.append(param, value);
        window.history.replaceState(window.history.state, "", url);
        setParams(url.searchParams);
      },
    };
  });
  const selected = filters.filter(filter => filter.value.length);
  const filtered = selected.length === 0 ? rows : rows.filter(row => selected.every(filter =>
    lookupTokens(row[filter.key]).some(token => filter.value.includes(token))));
  return <DataTable
    data={filtered}
    columns={columns}
    defaultHiddenColumns={hidden}
    columnVisibilityStorageKey="trace-sql-columns"
    autoFilter
    externalFilters={filters}
    emptyMessage="No SQL statements match the filters"
    globalFilterPlaceholder="Search SQL statements…"
    detailStyle="dialog"
    detailDialogTitle="SQL statement"
    detailDialogSize="2xl"
    renderExpandedRow={row => <div className="space-y-3">
      {typeof row.sql === "string" && <CodeBlock language="sql" source={row.sql} copyable />}
      {!!row.error && <p className="text-sm text-destructive">{String(row.error)}</p>}
      <JsonView data={Object.fromEntries(Object.entries(row).filter(([key]) => key !== "sql" && key !== "error"))} />
    </div>}
  />;
}
