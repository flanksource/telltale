import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, DetailEmptyState, Loading, Modal, SearchInput, Select, Tabs } from "@flanksource/clicky-ui/components";
import { UiRefresh } from "@flanksource/clicky-ui/icons";
import { InlineError, useRouter } from "@flanksource/clicky-ui/rpc";
import { fetchForm, fetchSources, fetchTraces, searchParams } from "../otel/api";
import { useRunList } from "../traces/useRunList";
import { RunDetail } from "../traces/TracesPage";
import { StartRunForm } from "../traces/StartRunForm";
import { activityRows } from "./activity";
import { ActivityTable } from "./ActivityTable";
import { useOverviewState } from "./state";
import { PageSlot } from "../layout/PageSlot";

const ACTIVITY_TABS = [{ id: "all", label: "All activity" }, { id: "otel", label: "OpenTelemetry traces" }, { id: "run", label: "Recorded runs" }];
const WINDOWS = ["1h", "6h", "24h", "168h"];

export default function OverviewPage() {
  const { renderLink } = useRouter();
  const client = useQueryClient();
  const [state, setState, activitySearch] = useOverviewState();
  const [recording, setRecording] = useState(false);
  const wantsTraces = !state.run && state.activity !== "run";
  const runs = useRunList(["trace-runs", {}]);
  const form = useQuery({ queryKey: ["otel-form"], queryFn: fetchForm, retry: false, staleTime: Infinity, enabled: wantsTraces });
  const sources = useQuery({ queryKey: ["otel-sources"], queryFn: fetchSources, retry: false, enabled: wantsTraces });
  const values = useMemo(() => ({ ...form.data?.defaults, ...(state.otelSource ? { source: state.otelSource } : {}), ...(state.otelWindow ? { lookback: state.otelWindow } : {}) }), [form.data, state.otelSource, state.otelWindow]);
  const traces = useQuery({ queryKey: ["overview-traces", values], queryFn: ({ signal }) => fetchTraces(values, signal), retry: false,
    enabled: wantsTraces && !!form.data && !!sources.data, refetchInterval: query => wantsTraces && query.state.status !== "error" ? 5000 : false });
  const rows = useMemo(() => activityRows({ runs: runs.data?.runs ?? [], traces: wantsTraces ? traces.data?.traces ?? [] : [], values, search: activitySearch }), [runs.data, traces.data, wantsTraces, values, activitySearch]);
  const visible = rows.filter(row => (state.activity === "all" || state.activity === row.kind) && `${row.title} ${row.detail} ${row.status} ${row.contents.join(" ")}`.toLowerCase().includes(state.activityQ.trim().toLowerCase()));
  const telemetryError = form.error ?? sources.error ?? traces.error;
  const refreshTelemetry = () => { void form.refetch(); void sources.refetch(); if (form.data && sources.data) void traces.refetch(); };
  const params = new URLSearchParams(activitySearch);
  for (const key of ["run", "feedKind", "feedSort", "feedView", "showExited", "runView"]) params.delete(key);
  const back = `/${params.size ? `?${params}` : ""}${window.location.hash}`;
  if (state.run) {
    const run = runs.data?.runs.find(candidate => candidate.runId === state.run);
    return <div className="flex h-full min-h-0 min-w-0 flex-col overflow-hidden">
      <PageSlot name="nav"><div className="flex min-w-0 items-center gap-3">
        {renderLink({ to: back, className: "shrink-0 text-sm text-primary underline", children: "Back to overview" })}
        <h1 className="truncate text-sm font-semibold" title={state.run}>Recorded trace run</h1>
      </div></PageSlot>
      {runs.isPending && <Loading variant="centered" label="Loading trace run…" />}
      {runs.error && <InlineError title="Could not list the trace runs" error={runs.error} retrying={runs.isFetching} onRetry={() => void runs.refetch()} />}
      {runs.data && !run && <DetailEmptyState label={`Run ${state.run} is not available.`} />}
      {run && <RunDetail key={run.runId} run={run} />}
    </div>;
  }
  const recorded = runs.data?.runs.filter(run => !run.standing).length;
  return <div className="flex h-full min-h-0 min-w-0 flex-col gap-2">
    <PageSlot name="nav"><h1 className="truncate text-sm font-semibold" title="OpenTelemetry traces and recorded trace runs">Overview</h1></PageSlot>
    <PageSlot name="actions">
      <Tabs className="max-w-full overflow-x-auto" tabs={ACTIVITY_TABS} value={state.activity} onChange={activity => setState({ activity })} />
      <div className="flex min-w-0 flex-wrap items-center justify-end gap-2">
        <SearchInput className="w-64 max-w-full" aria-label="Filter activity" shortcut={null} placeholder="Service, command, ID or capture kind" value={state.activityQ} onChange={activityQ => setState({ activityQ })} />
        {wantsTraces && <>
          <div className="w-44"><Select aria-label="Trace source" value={values.source ?? ""} disabled={!sources.data} onChange={event => setState({ otelSource: event.target.value })}
            options={(sources.data ?? []).map(source => ({ value: source.id, label: source.name }))} /></div>
          <div className="w-28"><Select aria-label="Trace window" value={values.lookback ?? ""} disabled={!form.data} onChange={event => setState({ otelWindow: event.target.value })}
            options={[...new Set([...(values.lookback ? [values.lookback] : []), ...WINDOWS])].map(window => ({ value: window, label: window === "168h" ? "7 days" : window }))} /></div>
        </>}
        <Button type="button" variant="outline" size="sm" aria-label="Refresh activity" title="Refresh activity" onClick={() => { void runs.refetch(); if (wantsTraces) refreshTelemetry(); }}><UiRefresh /></Button>
        {renderLink({ to: `/otel?${searchParams(values)}`, className: "text-sm text-primary underline", children: "Search traces" })}
        <Button type="button" size="sm" onClick={() => setRecording(true)}>Record a run</Button>
      </div>
    </PageSlot>
    <Modal open={recording} onClose={() => setRecording(false)} title="Record a run" size="lg">
      <StartRunForm onStarted={run => { void client.invalidateQueries({ queryKey: ["trace-runs"] }); setRecording(false); setState({ run: run.runId }); }} />
    </Modal>
    {wantsTraces && telemetryError && <InlineError title="OpenTelemetry traces unavailable" error={telemetryError} onRetry={refreshTelemetry} />}
    {runs.error && <InlineError title="Recorded runs unavailable" error={runs.error} retrying={runs.isFetching} onRetry={() => void runs.refetch()} />}
    {!ACTIVITY_TABS.some(tab => tab.id === state.activity) && <InlineError title="Unknown activity type" error={`Unknown activity type: ${state.activity}. Select a tab to reset it.`} />}
    <div className="shrink-0 text-xs text-muted-foreground">
      {wantsTraces && traces.data ? `${traces.data.traces.length} of ${traces.data.total} OpenTelemetry traces in the selected window${values.minSpans && values.minSpans > 1 ? ` with at least ${values.minSpans} spans` : ""} · ` : ""}
      {recorded !== undefined ? `${recorded} recorded ${recorded === 1 ? "run" : "runs"} · ` : ""}Newest first
    </div>
    <ActivityTable rows={visible} loading={runs.isPending || (wantsTraces && !telemetryError && (form.isPending || sources.isPending || traces.isPending))} filtered={state.activity !== "all" || !!state.activityQ.trim()} />
  </div>;
}
