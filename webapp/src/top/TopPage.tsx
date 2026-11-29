import { useEffect, useMemo, useState } from "react";
import { DetailEmptyState, HelpTip, Loading, Select, Tabs } from "@flanksource/clicky-ui/components";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import { useRunList } from "../traces/useRunList";
import { PageSlot } from "../layout/PageSlot";
import { fetchTopFrame, PROCESS_GROUPS_KIND, topFollow, topFrameUrl, type Frame } from "./api";
import { GroupsFilterBar } from "./GroupsFilterBar";
import { GroupsTable } from "./GroupsTable";
import { appendFrame, cpuTrend, viewGroups } from "./groups";
import { HostStrip } from "./HostStrip";
import { RecordedGroups } from "./RecordedGroups";
import { useTopState, type TopState, type TopTab } from "./useTopState";
import { RefreshControl, useRefreshInterval } from "../monitoring/RefreshControl";
import { useSnapshotQuery } from "../monitoring/useSnapshotQuery";
import { RulesPanel } from "../rules/RulesPanel";
import { EventsPanel } from "../rules/EventsPanel";

// HISTORY_FRAMES is how many readings the live tab keeps for its CPU trends.
const HISTORY_FRAMES = 60;

const TABS: Array<{ id: TopTab; label: string }> = [
  { id: "live", label: "Live" },
  { id: "recorded", label: "Recorded" },
  { id: "rules", label: "Rules" },
  { id: "events", label: "Events" },
];

const GROUPS_HELP = "Hogs exceed 25% of all cores, physical RAM, or swap capacity and stay pinned for 120 seconds after their last spike. On macOS, Compressed includes swapped-out pages; per-process disk swap is unavailable (–). Open a group to terminate or renice individual processes.";

interface TabProps {
  state: TopState;
  setState: (next: Partial<TopState>) => void;
}

function useLiveFrame({ showOther, net }: TopState, enabled: boolean) {
  const interval = useRefreshInterval();
  const options = { all: showOther, net };
  return useSnapshotQuery({
    key: ["top-live", options],
    read: ({ signal }) => fetchTopFrame(options, signal),
    stream: topFollow(topFrameUrl(options), interval),
    enabled,
  });
}

function LiveGroups({ state, setState, query }: TabProps & { query: ReturnType<typeof useLiveFrame> }) {
  const [history, setHistory] = useState<Frame[]>([]);
  useEffect(() => {
    if (query.data) setHistory(previous => appendFrame(previous, query.data, HISTORY_FRAMES));
  }, [query.data]);
  const trend = useMemo(() => cpuTrend(history.map(frame => ({ ...frame, groups: viewGroups(frame.groups, state) }))), [history, state]);
  return (
    <>
      <GroupsFilterBar
        view={state}
        onChange={setState}
        extra={[{ key: "net", kind: "boolean", label: "Network bytes (active flows)", value: state.net, onChange: net => setState({ net }) }]}
      />
      {query.isError && <InlineError title="Could not read the process groups" error={query.error} onRetry={() => void query.refetch()} retrying={query.isFetching} />}
      {query.isPending && <Loading label="Reading process groups…" />}
      {query.data && (
        <div className="flex min-h-[24rem] flex-1 flex-col">
          <GroupsTable groups={query.data.groups} view={state} onViewChange={setState} trend={trend} linkGroups cores={query.data.host?.cores} />
        </div>
      )}
    </>
  );
}

function RecordedRuns({ state, setState }: TabProps) {
  const query = useRunList(["top-runs"], { kind: PROCESS_GROUPS_KIND });
  if (query.isPending) return <Loading label="Loading recordings…" />;
  if (query.error && !query.data) return <InlineError title="Could not list the recordings" error={query.error} onRetry={() => void query.refetch()} retrying={query.isFetching} />;
  const runs = query.data?.runs ?? [];
  if (runs.length === 0) return (
    <DetailEmptyState
      label="No process groups recorded yet."
      description={<>Record them with <code>telltale top --record</code>, or arm the <code>{PROCESS_GROUPS_KIND}</code> trace on a host run.</>}
    />
  );
  const run = runs.find(candidate => candidate.runId === state.run) ?? runs[0]!;
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-auto">
      {query.error && <InlineError title="Could not refresh the recordings" error={query.error} onRetry={() => void query.refetch()} retrying={query.isFetching} />}
      <label className="flex items-center gap-2 text-sm">
        Recording
        <Select
          className="w-auto"
          value={run.runId}
          onChange={event => setState({ run: event.target.value })}
          options={runs.map(candidate => ({ value: candidate.runId, label: `${candidate.runId} (${candidate.status})` }))}
        />
      </label>
      <RecordedGroups key={run.runId} run={run} view={state} onViewChange={setState} />
    </div>
  );
}

/** The host's processes grouped by the tool that owns them: read live, or replayed from a recorded host run. */
export default function TopPage() {
  const [state, setState] = useTopState();
  const live = state.tab === "live";
  const query = useLiveFrame(state, live);
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3">
      <PageSlot name="nav">
        <h1 className="whitespace-nowrap text-sm font-semibold">Process groups</h1>
        <HelpTip label="process groups" help={GROUPS_HELP} placement="bottom" />
      </PageSlot>
      <PageSlot name="header">{live && query.data?.host && <HostStrip host={query.data.host} overhead={query.data.overhead} />}</PageSlot>
      <PageSlot name="actions">
        {live && query.data && <span className="text-sm text-muted-foreground">tick {query.data.tick} · {new Date(query.data.sampledAt).toLocaleTimeString()}</span>}
        <div className="ml-auto flex flex-wrap items-center gap-3">
          <Tabs tabs={TABS} value={state.tab} onChange={tab => setState({ tab: tab as TopTab })} />
          <RefreshControl minimumIntervalMs={live ? query.data?.polling?.minimumIntervalMs : undefined} />
        </div>
      </PageSlot>
      {live && <LiveGroups state={state} setState={setState} query={query} />}
      {state.tab === "recorded" && <RecordedRuns state={state} setState={setState} />}
      {state.tab === "rules" && <div className="min-h-0 flex-1 overflow-auto"><RulesPanel /></div>}
      {state.tab === "events" && <div className="min-h-0 flex-1 overflow-auto"><EventsPanel /></div>}
    </div>
  );
}
