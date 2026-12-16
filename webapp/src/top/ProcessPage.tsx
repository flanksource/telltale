import { useEffect, useMemo, useState, type ReactNode } from "react";
import { Button, CopyButton, DetailEmptyState, FilterBar, HelpTip, Loading, SplitPane } from "@flanksource/clicky-ui/components";
import { UiChevronRight } from "@flanksource/clicky-ui/icons";
import { InlineError, useRouter } from "@flanksource/clicky-ui/rpc";
import { PageSlot } from "../layout/PageSlot";
import { RefreshControl, useRefreshInterval } from "../monitoring/RefreshControl";
import { useSnapshotQuery } from "../monitoring/useSnapshotQuery";
import { fetchTopProcesses, topFollow, topProcessesUrl, type ProcessSample, type ProcessTarget, type TopProcesses } from "./api";
import { ProcessActionDialogs, ProcessActionOutcomes, useProcessActions } from "./ProcessActions";
import { FacetsPanel } from "./FacetsPanel";
import { appendFrame } from "./groups";
import { METRIC_VIEWS, ProcessMetricTile } from "./ProcessMetricTile";
import { ProcessTable } from "./ProcessTable";
import { filterProcesses, metricSeries, parseTarget, sortProcesses, sumProcesses, type Metric } from "./processes";
import { useProcessState, type ProcessState } from "./useProcessState";

/** How many readings the page keeps for its trends. */
export const HISTORY_READINGS = 120;

const PROCESSES_HELP = "Hogs exceed 25% of all cores, physical RAM, or swap capacity and stay pinned for 120 seconds after their last spike. On macOS, Compressed includes swapped-out pages; per-process disk swap is unavailable (–). Terminate sends SIGTERM to one process, force kill sends SIGKILL, and renice changes its scheduling priority.";

/** The latest reading of the target's processes and the history behind its trends, with the rows the filter and sort leave. */
function useProcessReadings(target: ProcessTarget, { q, sort, dir }: ProcessState) {
  const interval = useRefreshInterval();
  const query = useSnapshotQuery({
    key: ["top-processes", target],
    read: ({ signal }) => fetchTopProcesses(target, signal),
    stream: topFollow(topProcessesUrl(target), interval),
  });
  const [history, setHistory] = useState<TopProcesses[]>([]);
  useEffect(() => {
    if (query.data) setHistory(previous => appendFrame(previous, query.data, HISTORY_READINGS));
  }, [query.data]);
  const latest = query.data;
  const total = useMemo(() => latest && sumProcesses(latest.processes), [latest]);
  const series = useMemo(() => Object.fromEntries(METRIC_VIEWS.map(view => [view.metric, metricSeries(history, view.metric)])) as Record<Metric, number[]>, [history]);
  const shown = useMemo(() => latest ? sortProcesses(filterProcesses(latest.processes, q), { by: sort, dir, sampledAt: latest.sampledAt }) : [], [latest, q, sort, dir]);
  return { query, latest, total, series, shown };
}

/** The breadcrumb and help, the gauges and the status with the refresh control: what the shell shows around the page. */
function ProcessChrome({ heading, copy, readings }: { heading: ReactNode; copy?: { value: string; label: string }; readings: ReturnType<typeof useProcessReadings> }) {
  const { renderLink } = useRouter();
  const { latest, total, series } = readings;
  return (
    <>
      <PageSlot name="nav">
        <nav aria-label="Breadcrumb" className="flex min-w-0 items-center gap-1.5 text-sm">
          {renderLink({ to: "/top", className: "whitespace-nowrap text-muted-foreground underline-offset-4 hover:underline", children: "Process groups" })}
          <UiChevronRight aria-hidden className="shrink-0 text-muted-foreground" />
          <h1 className="truncate text-sm font-semibold">{heading}</h1>
          {copy && <CopyButton value={copy.value} label={copy.label} />}
        </nav>
        <HelpTip label="processes" help={PROCESSES_HELP} placement="bottom" />
      </PageSlot>
      <PageSlot name="header">
        {latest && total && latest.processes.length > 0 && <div className="flex flex-wrap gap-3">
          {METRIC_VIEWS.map(view => <ProcessMetricTile key={view.metric} view={view} usage={total} host={latest.host} series={series[view.metric]} />)}
        </div>}
      </PageSlot>
      <PageSlot name="actions">
        {latest && <span className="text-sm text-muted-foreground">tick {latest.tick} · {new Date(latest.sampledAt).toLocaleTimeString()} · {latest.processes.length} {latest.processes.length === 1 ? "process" : "processes"}</span>}
        <div className="ml-auto"><RefreshControl minimumIntervalMs={latest?.polling?.minimumIntervalMs} /></div>
      </PageSlot>
    </>
  );
}

/** The facets of the chosen process; a chosen one the latest reading no longer lists has exited, and its pid may by now be another process's. */
function SelectedProcess({ chosen, process, onClear }: { chosen: string | undefined; process: ProcessSample | undefined; onClear: () => void }) {
  if (process) return <FacetsPanel key={process.key} pid={process.pid} />;
  if (chosen === undefined) return <DetailEmptyState label="Select a process to see its environment, files and connections." />;
  return (
    <DetailEmptyState
      label={`Process ${chosen.split("@")[0]} has exited.`}
      description={<Button type="button" variant="outline" size="sm" onClick={onClear}>Clear selection</Button>}
    />
  );
}

function ProcessView({ target }: { target: string }) {
  const parsed = useMemo(() => parseTarget(target), [target]);
  const [state, setState] = useProcessState();
  const readings = useProcessReadings(parsed, state);
  const actions = useProcessActions();
  const { query, latest, shown } = readings;
  const selected = state.key === undefined
    ? latest?.processes.find(process => "pid" in parsed && process.pid === parsed.pid)
    : latest?.processes.find(process => process.key === state.key);
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3">
      {"pid" in parsed
        ? <ProcessChrome
          heading={<>{latest?.processes.find(process => process.pid === parsed.pid)?.name ?? "Process"} <span className="font-normal tabular-nums text-muted-foreground">{parsed.pid}</span></>}
          copy={{ value: String(parsed.pid), label: "Copy pid" }}
          readings={readings}
        />
        : <ProcessChrome heading={parsed.name} readings={readings} />}
      <FilterBar search={{ value: state.q, onChange: q => setState({ q }), debounceMs: 0, ariaLabel: "Filter", placeholder: "Name, command, owner or origin" }} />
      <ProcessActionOutcomes actions={actions} />
      <ProcessActionDialogs actions={actions} />
      {query.isError && <InlineError title="Could not read the processes" error={query.error} onRetry={() => void query.refetch()} retrying={query.isFetching} />}
      {query.isPending && <Loading label="Reading processes…" />}
      {latest && latest.processes.length === 0 && (
        <DetailEmptyState label={`No process ${"pid" in parsed ? `${parsed.pid} is running` : `runs ${parsed.name}`} right now.`} />
      )}
      {latest && latest.processes.length > 0 && (
        <SplitPane
          className="min-h-[24rem]"
          stackOnMobile
          defaultSplit={62}
          left={<ProcessTable
            processes={shown}
            sampledAt={latest.sampledAt}
            cores={latest.host?.cores}
            sort={state.sort}
            dir={state.dir}
            onSortChange={({ sort, dir }) => setState({ sort, dir })}
            selected={selected?.key}
            onSelect={key => setState({ key })}
            onAction={actions.choose}
          />}
          right={<div className="h-full overflow-auto p-2">
            <SelectedProcess chosen={state.key} process={selected} onClear={() => setState({ key: undefined })} />
          </div>}
        />
      )}
    </div>
  );
}

/** The processes of a program or process tree, with their live usage trend. */
export default function ProcessPage({ target }: { target: string }) {
  // A new target starts a new history.
  return <ProcessView key={target} target={target} />;
}
