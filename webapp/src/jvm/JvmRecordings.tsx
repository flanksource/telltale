import { Button, FilterBar } from "@flanksource/clicky-ui/components";
import { Badge, DataTable, type DataTableColumn } from "@flanksource/clicky-ui/data";
import { InlineError, useRouter } from "@flanksource/clicky-ui/rpc";
import type { Recording } from "./captures";
import { statusTone } from "./RecordingHeader";

type RecordingRow = Record<string, unknown> & { id: string; started: string; state: string; count: number | undefined; recording: Recording };

const STATES = ["running", "succeeded", "failed", "unfinished"].map(value => ({ value }));

export interface RecordingsProps {
  recordings: Recording[]; loading: boolean; refreshing: boolean; error: Error | null;
  selected: string; onSelect: (recording: Recording) => void; onRefresh: () => void;
  filter: string; onFilterChange: (filter: string) => void; state: string; onStateChange: (state: string) => void;
}

export function JvmRecordings({ recordings, loading, refreshing, error, selected, onSelect, onRefresh, filter, onFilterChange, state, onStateChange }: RecordingsProps) {
  const { renderLink } = useRouter();
  const rows: RecordingRow[] = recordings.map(recording => ({ id: recording.run.runId, started: recording.run.startedAt ?? "", state: recording.run.status, count: typeof recording.capture.summary?.count === "number" ? recording.capture.summary.count : undefined, recording }));
  const columns: DataTableColumn<RecordingRow>[] = [
    { key: "started", label: "Started", sortable: true, render: (_, row) => row.started ? new Date(row.started).toLocaleString() : "Unknown" },
    { key: "id", label: "Recording", render: (_, row) => <Button variant="ghost" className="max-w-full font-mono text-xs" aria-label={`Open recording ${row.id}`} onClick={() => onSelect(row.recording)}>{row.id}</Button> },
    { key: "state", label: "State", sortable: true, render: (_, row) => <Badge size="sm" tone={statusTone(row.recording.run.status)} clickToCopy={false}>{row.state}</Badge> },
    { key: "count", label: "Events", align: "right", sortable: true, render: (_, row) => row.count ?? (row.state === "running" ? "Recording…" : "Unavailable") },
  ];
  return <div className="flex h-full min-h-0 min-w-0 flex-col gap-3">
    <FilterBar overflowMode="wrap" search={{ value: filter, onChange: onFilterChange, debounceMs: 0, ariaLabel: "Filter recordings", placeholder: "Recording id" }}
      filters={[{ key: "state", kind: "enum", label: "Recording state", value: state, options: STATES, onChange: onStateChange }]}
      trailing={<Button type="button" variant="outline" size="sm" disabled={refreshing} loading={refreshing} onClick={onRefresh}>Refresh recordings</Button>} />
    {error && <InlineError title="Recordings unavailable" error={error} onRetry={onRefresh} retrying={refreshing} />}
    <p className="text-xs text-muted-foreground">Recordings identify this JVM by agent ID or PID. {renderLink({ to: "/", children: "All runs", className: "underline" })} also includes selector-based captures and older recordings without target metadata.</p>
    <div className="flex min-h-64 min-w-0 flex-1 flex-col"><DataTable columns={columns} data={rows.filter(row => (!state || row.state === state) && row.id.toLowerCase().includes(filter.toLowerCase()))} getRowId={row => row.id} selectedRowId={selected || null} loading={loading} onRowClick={row => onSelect(row.recording)} emptyMessage="No recordings match this JVM and these filters" /></div>
  </div>;
}
