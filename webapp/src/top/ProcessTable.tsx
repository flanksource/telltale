import { useMemo } from "react";
import { Badge, DataTable, type DataTableColumn } from "@flanksource/clicky-ui/data";
import type { SortState } from "@flanksource/clicky-ui/hooks";
import { useRouter } from "@flanksource/clicky-ui/rpc";
import { applyHeaderSort } from "../monitoring/headerSort";
import type { ProcessSample } from "./api";
import { isCPUHog } from "./cpu";
import { cellText, formatBytes, formatCount, formatPercent, formatRate, originText, type SortDir } from "./groups";
import { hogLabel } from "./hogs";
import { ProcessActionMenu, type ActionChoice, type ActionTarget } from "./ProcessActions";
import { PROCESS_SORT_KEYS, type ProcessSortKey } from "./processes";

/** DataTable rows are records; a process stays whole inside one. */
type Row = { process: ProcessSample };

const STORAGE_KEY = "telltale.top.processes";

interface Metric {
  key: ProcessSortKey;
  label: string;
  value: (process: ProcessSample) => number | undefined;
  format: (value: number | undefined) => string;
}

const METRICS: Metric[] = [
  { key: "cpu", label: "CPU %", value: process => process.cpuPercent, format: formatPercent },
  { key: "rss", label: "RSS", value: process => process.rssBytes, format: formatBytes },
  { key: "compressed", label: "Compressed", value: process => process.compressedBytes, format: formatBytes },
  { key: "swap", label: "Swap", value: process => process.swapBytes, format: formatBytes },
  { key: "diskRead", label: "Disk read/s", value: process => process.diskReadBps, format: formatRate },
  { key: "diskWrite", label: "Disk write/s", value: process => process.diskWriteBps, format: formatRate },
  { key: "netRx", label: "Net in/s", value: process => process.netRxBps, format: formatRate },
  { key: "netTx", label: "Net out/s", value: process => process.netTxBps, format: formatRate },
  { key: "sockets", label: "Sockets", value: process => process.sockets, format: formatCount },
];

function hogOf(process: ProcessSample, sampledAt: string, cores: number | undefined): string {
  return hogLabel(process, sampledAt) || (isCPUHog(process.cpuPercent, cores) ? "CPU hog" : "");
}

function PidLink({ pid }: { pid: number }) {
  const { renderLink } = useRouter();
  return renderLink({ to: `/top/${pid}`, className: "hover:underline", children: pid, title: `Process ${pid} and those under it` });
}

function processColumns(sampledAt: string, cores: number | undefined, onAction: (process: ActionTarget, choice: ActionChoice) => void): DataTableColumn<Row>[] {
  const muted = "whitespace-nowrap text-muted-foreground";
  const number = "whitespace-nowrap tabular-nums";
  return [
    { key: "pid", label: "PID", align: "right", cellClassName: number, render: (_value, { process }) => <PidLink pid={process.pid} /> },
    { key: "ppid", label: "PPID", align: "right", sortable: false, cellClassName: number, render: (_value, { process }) => process.ppid },
    { key: "name", label: "Name", cellClassName: "whitespace-nowrap", render: (_value, { process }) => process.name },
    { key: "owner", label: "Owner", sortable: false, cellClassName: muted, render: (_value, { process }) => process.origin.owner ?? "" },
    { key: "scope", label: "Scope", sortable: false, cellClassName: muted, render: (_value, { process }) => process.origin.scope ?? "" },
    { key: "origin", label: "Origin", sortable: false, cellClassName: muted, render: (_value, { process }) => originText(process.origin) },
    ...METRICS.map((metric): DataTableColumn<Row> => ({
      key: metric.key,
      label: metric.label,
      align: "right",
      cellClassName: number,
      render: (_value, { process }) => {
        const hog = metric.key === "cpu" ? hogOf(process, sampledAt, cores) : "";
        return (
          <span className="inline-flex items-center justify-end gap-1.5" title={process.memoryError && (metric.key === "swap" || metric.key === "compressed") ? process.memoryError : undefined}>
            {hog && <Badge size="xs" tone="danger" variant="soft">{hog}</Badge>}
            {cellText(metric.value(process), metric.format)}
          </span>
        );
      },
    })),
    { key: "command", label: "Command", sortable: false, cellClassName: "text-muted-foreground", render: (_value, { process }) => <span className="block max-w-[28rem] truncate" title={process.command}>{process.command}</span> },
    { key: "actions", label: "Actions", sortable: false, resizable: false, hideable: false, render: (_value, { process }) => <ProcessActionMenu process={process} onChoose={onAction} /> },
  ];
}

export interface ProcessTableProps {
  sampledAt: string;
  cores: number | undefined;
  /** In the order to show them. */
  processes: ProcessSample[];
  sort: ProcessSortKey;
  dir: SortDir;
  onSortChange: (next: { sort: ProcessSortKey; dir: SortDir }) => void;
  /** The key of the process whose facets show, and choosing another. */
  selected: string | undefined;
  onSelect: (key: string) => void;
  /** An action chosen for a process; the page confirms and sends it. */
  onAction: (process: ActionTarget, choice: ActionChoice) => void;
}

/** The processes as a table that sorts from its headers (the page orders them: pinned hogs stay first) and picks a process by its row. */
export function ProcessTable({ sampledAt, cores, processes, sort, dir, onSortChange, selected, onSelect, onAction }: ProcessTableProps) {
  const columns = useMemo(() => processColumns(sampledAt, cores, onAction), [sampledAt, cores, onAction]);
  const rows = useMemo(() => processes.map((process): Row => ({ process })), [processes]);
  const changeSort = (next: SortState | null) => {
    const chosen = applyHeaderSort({ current: { key: sort, dir }, next, keys: PROCESS_SORT_KEYS, firstDir: key => (key === "pid" || key === "name" ? "asc" : "desc") });
    onSortChange({ sort: chosen.key, dir: chosen.dir });
  };
  return (
    <DataTable<Row>
      data={rows}
      columns={columns}
      getRowId={({ process }) => process.key}
      sort={{ key: sort, dir }}
      onSortChange={changeSort}
      manualSort
      onRowClick={({ process }) => onSelect(process.key)}
      selectedRowId={selected ?? null}
      // A hog's tint would override the library's selected fill, so a selected row keeps only the selected styling.
      getRowClassName={({ process }) => (process.key !== selected && hogOf(process, sampledAt, cores) ? "bg-destructive/10" : undefined)}
      emptyMessage="No process matches these filters."
      resizableColumns
      persistColumnWidths
      columnResizeStorageKey={`${STORAGE_KEY}.widths`}
      hideableColumns
      persistColumnVisibility
      columnVisibilityStorageKey={`${STORAGE_KEY}.columns`}
    />
  );
}
