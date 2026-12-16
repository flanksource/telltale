import { Button } from "@flanksource/clicky-ui/components";
import { Callout, DataTable, CodeBlock, type DataTableColumn } from "@flanksource/clicky-ui/data";
import { useRefreshInterval } from "../monitoring/RefreshControl";
import { useSnapshotQuery } from "../monitoring/useSnapshotQuery";
import { fetchRules, type RulePreview } from "./api";
import { useRuleConfig, useRuleFilters, useRulesStatus } from "./useRules";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import { RulesStatus, StateBadge } from "./RuleStatus";
import { RuleDetail } from "./RuleDetail";

type RuleRow = { name: string; scope: string; trigger: string; hold: string; state: string; matches: number; incidents: number };

function openRuleEvents(rule: string) {
  const params = new URLSearchParams(window.location.search);
  params.set("rulesRule", rule);
  params.delete("rulesEvent");
  params.set("topTab", "events");
  window.history.pushState(null, "", `${window.location.pathname}?${params}`);
  window.dispatchEvent(new PopStateEvent("popstate"));
}

export function RulesPanel() {
  const status = useRulesStatus();
  const config = useRuleConfig(status.data);
  const interval = useRefreshInterval();
  const [filters, setFilters] = useRuleFilters();
  const preview = useSnapshotQuery({ key: ["rules-preview"], read: ({ signal }) => fetchRules<RulePreview[]>("/preview", signal), enabled: status.data?.enabled === true, stream: interval === false ? null : "/api/rules/preview?follow=1" });
  const rows: RuleRow[] = (config.data?.config.rules ?? []).map(rule => {
    const incidents = status.data?.incidents.filter(incident => incident.rule === rule.name && incident.state !== "closed") ?? [];
    const readings = preview.data?.filter(item => item.rule === rule.name);
    const matches = readings?.filter(item => item.matched).length ?? 0;
    const state = status.data?.error || preview.isError ? "error" : incidents.find(incident => incident.state === "breached")?.state || incidents[0]?.state || (matches > 0 ? "matching" : !readings?.some(item => item.known) ? "unknown" : "clear");
    return { name: rule.name, scope: rule.groupBy, trigger: rule.match, hold: rule.for, state, matches, incidents: incidents.length };
  });
  const columns: DataTableColumn<RuleRow>[] = [
    { key: "name", label: "Rule", render: (_, row) => <Button variant="link" size="xs" className="h-auto p-0 font-medium" onClick={() => setFilters({ rule: row.name })}>{row.name}</Button> },
    { key: "scope", label: "Scope" },
    { key: "trigger", label: "Trigger", grow: true, minWidth: 200, render: (_, row) => <CodeBlock language="cel" source={row.trigger} inline /> },
    { key: "hold", label: "Hold" },
    { key: "state", label: "State", render: (_, row) => <StateBadge state={row.state} /> },
    { key: "matches", label: "Matches", align: "right" },
    { key: "incidents", label: "Incidents", align: "right" },
  ];
  const selected = filters.rule ? config.data?.config.rules.find(rule => rule.name === filters.rule) : config.data?.config.rules[0];
  return <div className="space-y-4">
    <RulesStatus query={status} />
    {config.isError && <InlineError title="Could not read the rule configuration" error={config.error} onRetry={() => void config.refetch()} retrying={config.isFetching} />}
    {preview.error && <InlineError title="Could not read the live rule preview" error={preview.error} onRetry={() => void preview.refetch()} retrying={preview.isFetching} />}
    {status.data?.enabled && <DataTable data={rows} columns={columns} getRowId={row => row.name} loading={config.isPending} emptyMessage="No rules configured." scrollContainerClassName="max-h-72" showFullscreenControl={false} />}
    {config.data && filters.rule && !selected && <Callout variant="warning" label="Rule not configured">Rule {filters.rule} is not configured. Select an available rule above.</Callout>}
    {selected && <RuleDetail rule={selected} previews={preview.data?.filter(item => item.rule === selected.name) ?? []} incidents={status.data?.incidents.filter(incident => incident.rule === selected.name) ?? []} previewLoading={preview.isPending} previewError={preview.error?.message} onEvents={() => openRuleEvents(selected.name)} />}
  </div>;
}
