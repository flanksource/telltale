import { DetailEmptyState, DropdownMenu } from "@flanksource/clicky-ui/components";
import { Badge, DataTable, type DataTableColumn } from "@flanksource/clicky-ui/data";
import { UiDatabase, UiDownload } from "@flanksource/clicky-ui/icons";
import { useRouter } from "@flanksource/clicky-ui/rpc";
import { traceExportUrl, type CaptureResult, type RunTraces, type TraceKindInfo } from "./api";
import { recordsHref, summaryEntries } from "./captures";

type CaptureRow = { id: string; capture: CaptureResult; info: TraceKindInfo | undefined };

const SUMMARY_LIMIT = 8;

function Summary({ capture }: { capture: CaptureResult }) {
  const entries = summaryEntries(capture.summary);
  if (!entries.length) return <span className="text-muted-foreground">No summary</span>;
  return <div className="flex min-w-0 flex-wrap items-center gap-1" title={entries.map(([key, text]) => `${key} ${text}`).join(" · ")}>
    {entries.slice(0, SUMMARY_LIMIT).map(([key, text]) => <Badge key={key} size="xs" variant="metric" label={key} value={text} clickToCopy={false} />)}
    {entries.length > SUMMARY_LIMIT && <span className="text-xs text-muted-foreground">+{entries.length - SUMMARY_LIMIT} more</span>}
  </div>;
}

function Exports({ run, capture, info }: { run: RunTraces; capture: CaptureResult; info: TraceKindInfo | undefined }) {
  if (!info) return <span className="text-xs text-muted-foreground">Exports unavailable</span>;
  return <DropdownMenu label="Export" icon={UiDownload} size="sm" variant="outline" align="right" menuLabel={`Export ${capture.kind}`}>
    {close => <div className="flex min-w-36 flex-col py-1">
      {info.exportFormats.map(format => <a key={format.name} role="menuitem" download onClick={close}
        href={traceExportUrl(run.mount, capture.ref, format.name)}
        className="flex items-center justify-between gap-4 px-3 py-1.5 text-sm hover:bg-accent">
        <span>{format.name}</span><span className="font-mono text-xs text-muted-foreground">.{format.ext}</span>
      </a>)}
    </div>}
  </DropdownMenu>;
}

/** A run's captures: each kind's own summary of its stream, its downloads, and the records page over its window. */
export function CapturesTable({ run, kinds, readOnly = false }: { run: RunTraces; kinds?: TraceKindInfo[]; readOnly?: boolean }) {
  const { renderLink } = useRouter();
  const rows: CaptureRow[] = (run.captures ?? []).map((capture, index) => ({
    id: `${capture.ref.stream}:${index}`, capture, info: kinds?.find(info => info.name === capture.kind),
  }));
  if (!rows.length) return <DetailEmptyState label="This run armed no captures." />;
  const columns: DataTableColumn<CaptureRow>[] = [
    { key: "capture", label: "Capture", minWidth: 200, render: (_, row) => <div className="flex min-w-0 flex-col">
      <span className="truncate font-medium">{row.info?.title ?? row.capture.kind}</span>
      <span className="truncate font-mono text-xs text-muted-foreground">{row.capture.kind} · {row.capture.ref.stream}</span>
    </div> },
    { key: "target", label: "Target", render: (_, row) => row.capture.target?.seam
      ? <Badge size="sm" tone="neutral" clickToCopy={false}>{row.capture.target.seam}</Badge>
      : <span className="text-muted-foreground">—</span> },
    { key: "summary", label: "Summary", grow: true, minWidth: 240, render: (_, row) => <Summary capture={row.capture} /> },
    { key: "actions", label: "", align: "right", render: (_, row) => <div className="flex items-center justify-end gap-3 whitespace-nowrap">
      <Exports run={run} capture={row.capture} info={row.info} />
      {!readOnly && renderLink({ to: recordsHref(run.runId, row.capture.ref), className: "inline-flex items-center gap-1 text-sm text-primary hover:underline", children: <><UiDatabase />Open in query</> })}
    </div> },
  ];
  return <DataTable data={rows} columns={columns} getRowId={row => row.id} showFullscreenControl={false} emptyMessage="This run armed no captures." />;
}
