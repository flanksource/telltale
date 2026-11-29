import { useQuery } from "@tanstack/react-query";
import { DetailEmptyState, Field, InputField, Workspace } from "@flanksource/clicky-ui/components";
import { DataTable, type DataTableColumn } from "@flanksource/clicky-ui/data";
import { useRouter } from "@flanksource/clicky-ui/rpc";
import { call } from "./api";
import { jvmHref } from "./diagnostics";
import { InstrumentationGate } from "./InstrumentationGate";
import { JvmCaptureResults } from "./JvmCaptureResults";
import { JvmRecordings } from "./JvmRecordings";
import { JvmResults } from "./JvmResults";
import { RetryError } from "./RetryError";
import { useSearchState } from "./state";
import { StoredStateNotice } from "./StoredStateNotice";
import { useRecordings } from "./useRecordings";

interface Probe extends Record<string, unknown> { key: string; owners: string[]; frozen: boolean; dropped: number }

const KEYS = ["recording", "recordingFilter", "recordingState"] as const;
const SELECTION = ["recording"] as const;
const PROBE_KEYS = ["key"] as const;
const probeColumns: DataTableColumn<Probe>[] = [
  { key: "key", label: "Key", sortable: true },
  { key: "frozen", label: "Frozen", render: (_, row) => row.frozen ? "Yes" : "No" },
  { key: "dropped", label: "Dropped", align: "right", sortable: true },
];

export function JvmTraces({ agent }: { agent: string }) {
  const { renderLink } = useRouter();
  const [url, change] = useSearchState(KEYS, SELECTION);
  const selected = url.recording ?? "";
  const { query, recordings, stop, stoppingId, stopFailure, bookkeeping, forgetBookkeeping } = useRecordings(agent, "jvm_trace");
  const active = recordings.find(row => row.run.runId === selected);
  return <div className="flex h-full min-h-0 min-w-0 flex-col gap-3">
    <div className="flex flex-wrap justify-between gap-3"><p className="text-sm text-muted-foreground">Running and ended method captures retain their events after probes are restored.</p>{renderLink({ to: jvmHref(agent, "instrument", {}), children: "Start trace", className: "text-primary underline" })}</div>
    {bookkeeping !== undefined && <StoredStateNotice title="What this browser remembers about captures cannot be read" error={bookkeeping} onForgotten={forgetBookkeeping} />}
    <Workspace className="h-full min-h-0 flex-1 rounded border" storageKey={`telltale.jvm.${agent}.traces`} panes={[
      { id: "recordings", label: "JVM traces", location: "center", collapsible: false, contentClassName: "flex min-h-0 flex-col overflow-auto p-3", content: <JvmRecordings recordings={recordings} loading={query.isPending} refreshing={query.isFetching} error={query.error} selected={selected} onSelect={row => change({ ...url, recording: row.run.runId })} onRefresh={() => void query.refetch()}
        filter={url.recordingFilter ?? ""} onFilterChange={recordingFilter => change({ ...url, recordingFilter })} state={url.recordingState ?? ""} onStateChange={recordingState => change({ ...url, recordingState })} /> },
      { id: "events", label: "Selected trace", location: "bottom", height: 400, contentClassName: "flex min-h-0 flex-col overflow-hidden p-3", content: <JvmCaptureResults agent={agent} recording={active} stop={run => stop.mutate(run)} stopping={stoppingId === active?.run.runId} stopFailure={stopFailure} /> },
      { id: "probes", label: "Runtime probes", location: "right", width: 350, minWidth: 280, contentClassName: "overflow-auto p-3", content: <InstrumentationGate agent={agent} what="Runtime probes"><RuntimeProbes agent={agent} /></InstrumentationGate> },
    ]} />
  </div>;
}

function RuntimeProbes({ agent }: { agent: string }) {
  const [url, change] = useSearchState(PROBE_KEYS);
  const key = url.key ?? "";
  const probes = useQuery({ queryKey: ["jvm-probe-owners", agent], queryFn: ({ signal }) => call(agent, "jvm.probes.list", {}, { signal }) as Promise<{ keys: Probe[] }>, refetchInterval: 5000, retry: false });
  const events = useQuery({ queryKey: ["jvm-probe-preview", agent, key], queryFn: ({ signal }) => call(agent, "jvm.probes.read", { key, since: 0, limit: 100 }, { signal }), enabled: !!key, refetchInterval: 5000, retry: false });
  return <div className="flex h-full min-h-0 min-w-0 flex-col gap-3"><p className="text-xs text-muted-foreground">All probes currently held by the JVM, including captures outside this Telltale server. Reading their buffers does not drain them.</p>
    {probes.error && <RetryError title="Runtime probes unavailable" query={probes} />}
    <div className="flex h-64 min-h-0 min-w-0 flex-col"><DataTable columns={probeColumns} data={probes.data?.keys ?? []} loading={probes.isPending} getRowId={row => row.key} onRowClick={row => change({ key: row.key })} emptyMessage="No active probes" /></div>
    <Field label="Probe key" htmlFor="probe-key"><InputField id="probe-key" inputClassName="font-mono" value={key} onChange={value => change({ key: value })} /></Field>
    {events.error && <RetryError title="Probe events unavailable" query={events} />}
    {events.data !== undefined && <JvmResults agent={agent} value={events.data} />}
    {key ? <p className="text-xs text-muted-foreground">Preview of the first 100 buffered events. Recorded captures keep their durable results in the catalog.</p> : <DetailEmptyState label="No probe selected" description="Choose a probe, or type its key, to preview its buffered events." />}
  </div>;
}
