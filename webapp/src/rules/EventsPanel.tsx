import { useMemo } from "react";
import { Callout, DataTable, type DataTableColumn } from "@flanksource/clicky-ui/data";
import { appendTailRows } from "@flanksource/clicky-ui/hooks";
import { useRefreshInterval } from "../monitoring/RefreshControl";
import { fetchRuleEvents, ruleEventsOperation, type EventFilters, type RuleEvent } from "./api";
import { useSnapshotQuery } from "../monitoring/useSnapshotQuery";
import { useDebouncedFilters, useRuleConfig, useRuleFilters, useRulesStatus } from "./useRules";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import { RulesStatus, StateBadge } from "./RuleStatus";
import { EventDetail } from "./EventDetail";
import { EventsFilterBar } from "./EventsFilterBar";
import { toEventRows, type EventRow } from "./eventRows";
import { useSeenValues } from "./useSeenValues";

const columns: DataTableColumn<EventRow>[] = [
  { key: "at", label: "Time", kind: "timestamp", sortable: true },
  { key: "rule", label: "Rule", sortable: true },
  { key: "group", label: "Group", grow: true, cellClassName: "break-all" },
  { key: "incident", label: "Incident", render: (_, row) => <code className="block max-w-40 truncate" title={row.incident}>{row.incident}</code> },
  { key: "kind", label: "Event" },
  { key: "outcome", label: "Outcome", render: (_, row) => <StateBadge state={row.outcome} /> },
  { key: "mode", label: "Mode" },
  { key: "step", label: "Step", align: "right" },
];
const clearedFilters = { rule: "", group: "", incident: "", since: "", limit: "100", selectedEvent: "" };

export function EventsPanel() {
  const status = useRulesStatus();
  const config = useRuleConfig(status.data);
  const interval = useRefreshInterval();
  const [filters, setFilters] = useRuleFilters();
  const criteria = useMemo<EventFilters>(() => ({ rule: filters.rule, group: filters.group, incident: filters.incident, since: filters.since, limit: filters.limit }), [filters.rule, filters.group, filters.incident, filters.since, filters.limit]);
  const debounced = useDebouncedFilters(criteria);
  const query = useSnapshotQuery<RuleEvent[], { events: RuleEvent[]; reset?: boolean }>({
    key: ["rules-events", debounced], read: ({ signal }) => fetchRuleEvents(debounced, signal), enabled: status.data?.enabled === true,
    stream: interval === false ? null : `/api/rules${ruleEventsOperation(debounced, true)}`,
    merge: (previous, { events, reset }) => reset ? events : appendTailRows(previous ?? [], events, { limit: Number(debounced.limit) }).rows,
  });
  const rows = useMemo(() => toEventRows(query.data ?? []), [query.data]);
  const incidents = status.data?.incidents ?? [];
  const groups = useSeenValues([...incidents.map(incident => incident.group), ...rows.map(row => row.group)]);
  const incidentIds = useSeenValues([...incidents.map(incident => incident.id), ...rows.map(row => row.incident)]);
  const options = { rules: config.data?.config.rules.map(rule => rule.name) ?? [], groups, incidents: incidentIds };
  const selected = filters.selectedEvent;
  return <div className="space-y-3">
    <RulesStatus query={status} />
    <EventsFilterBar filters={filters} options={options} onChange={setFilters} onClear={() => setFilters(clearedFilters)} />
    {config.isError && <InlineError title="Could not read the rule configuration" error={config.error} onRetry={() => void config.refetch()} retrying={config.isFetching} />}
    {query.error && <InlineError title="Could not read the rule events" error={query.error} onRetry={() => void query.refetch()} retrying={query.isFetching} />}
    {status.data?.enabled && <>
      <p className="text-xs text-muted-foreground">Latest {filters.limit} matching events · newest first · {rows.length} shown</p>
      <DataTable
        data={rows} columns={columns} getRowId={row => row.id} loading={query.isPending} emptyMessage={query.isError ? "Event history unavailable. Retry above." : "No events match these filters."}
        scrollContainerClassName="max-h-[32rem]" showFullscreenControl={false}
        detailStyle="row" expandedRowIds={selected ? [selected] : []} onExpandedRowIdsChange={ids => setFilters({ selectedEvent: ids.find(id => id !== selected) ?? "" })}
        renderExpandedRow={row => <EventDetail event={row.event} />}
      />
    </>}
    {query.isSuccess && selected && !rows.some(row => row.id === selected) && <Callout variant="warning" label="Event not loaded">The selected event is outside the loaded history. Increase the event limit or clear the filters.</Callout>}
  </div>;
}
