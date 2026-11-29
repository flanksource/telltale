import { Badge, DataTable, type DataTableColumn } from "@flanksource/clicky-ui/data";
import { formatDuration } from "@flanksource/clicky-ui/utils";
import { useRouter } from "@flanksource/clicky-ui/rpc";
import type { ActivityRow } from "./activity";

function statusTone(status: string): "danger" | "success" | "info" | "warning" {
  if (status.includes("error") || status === "failed") return "danger";
  if (status === "succeeded" || status === "ok") return "success";
  return status === "running" ? "info" : "warning";
}

const columns: DataTableColumn<ActivityRow>[] = [
  { key: "kind", label: "Type", render: (_, row) => <Badge size="sm" clickToCopy={false} tone={row.kind === "otel" ? "info" : "neutral"}>{row.kind === "otel" ? "OpenTelemetry" : "Recorded run"}</Badge> },
  { key: "title", label: "Trace / run", grow: true, minWidth: 240, render: (_, row) => <div className="flex min-w-0 items-center gap-2 whitespace-nowrap" title={`${row.title} · ${row.detail}`}>
    <span className="truncate font-medium">{row.title}</span><span className="max-w-[45%] shrink-0 truncate font-mono text-xs text-muted-foreground">{row.detail}</span>
  </div> },
  { key: "status", label: "Status", render: (_, row) => <Badge size="sm" clickToCopy={false} tone={statusTone(row.status)}>{row.status}</Badge> },
  { key: "startedAt", label: "Started", render: (_, row) => row.startedAt ? <time className="whitespace-nowrap text-xs tabular-nums" dateTime={row.startedAt} title={row.startedAt}>{new Date(row.startedAt).toLocaleString()}</time> : <span className="whitespace-nowrap text-muted-foreground">Not recorded</span> },
  { key: "durationMs", label: "Duration", align: "right", render: (_, row) => <span className="whitespace-nowrap tabular-nums">{row.durationMs === null ? "—" : formatDuration(row.durationMs)}</span> },
  { key: "contents", label: "Contents", minWidth: 180, render: (_, row) => <div className="flex min-w-0 items-center gap-1 overflow-hidden whitespace-nowrap" title={row.contents.join(" · ")}>{row.contents.map(content => <Badge key={content} size="sm" className="shrink-0" clickToCopy={false} tone="neutral">{content}</Badge>)}</div> },
];

/** The merged activity, filling the height its page leaves it. */
export function ActivityTable({ rows, loading, filtered }: { rows: ActivityRow[]; loading: boolean; filtered: boolean }) {
  const { navigate } = useRouter();
  return <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
    <DataTable className="min-h-0 flex-1" data={rows} columns={columns} getRowId={row => row.id}
      getRowHref={row => row.href} onRowClick={row => navigate(row.href)} loading={loading} showFullscreenControl={false}
      emptyMessage={filtered ? "No activity matches these filters." : "No traces or recorded runs yet."} />
  </div>;
}
