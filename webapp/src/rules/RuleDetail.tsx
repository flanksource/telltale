import { Button, Section } from "@flanksource/clicky-ui/components";
import { CodeBlock, DataTable, JsonView, type DataTableColumn } from "@flanksource/clicky-ui/data";
import { formatBytes } from "../top/groups";
import { HookLabel, StateBadge } from "./RuleStatus";
import type { Incident, Rule, RulePreview } from "./api";
import { TargetsView } from "./TargetsView";

type PreviewRow = { key: string; group: string; match: string; cores: number | null; cpu: number | null; rss: number; targets: string; error: string };
const previewColumns: DataTableColumn<PreviewRow>[] = [
  { key: "group", label: "Group", sortable: true, grow: true },
  { key: "match", label: "Match", render: (_, row) => <StateBadge state={row.match} /> },
  { key: "cores", label: "Cores", align: "right", render: (_, row) => row.cores === null ? "Unknown" : row.cores.toFixed(2) },
  { key: "cpu", label: "Host CPU", align: "right", render: (_, row) => row.cpu === null ? "Unknown" : `${row.cpu.toFixed(1)}%` },
  { key: "rss", label: "RSS", align: "right", render: (_, row) => formatBytes(row.rss) },
  { key: "targets", label: "Targets", grow: true, cellClassName: "break-words" },
  { key: "error", label: "Error", grow: true, cellClassName: "text-destructive whitespace-normal" },
];

function RuleSteps({ rule }: { rule: Rule }) {
  return <Section title="Escalation steps" collapsible={false}>
    <ol className="grid gap-3 md:grid-cols-2">
      {rule.steps.map((step, index) => <li key={index} className="min-w-0">
        <Section title={<>{index + 1}. <HookLabel hook={step.hook} /></>} summary={`wait ${step.wait} · timeout ${step.hook.timeout || "10s"}`} collapsible={false}>
          <CodeBlock language="cel" source={step.hook.targets} />
        </Section>
      </li>)}
    </ol>
  </Section>;
}

function RuleIncidents({ rule, incidents }: { rule: Rule; incidents: Incident[] }) {
  return <Section title="Incidents" collapsible={false} summary={`${incidents.length} open or recent`}>
    <ul className="space-y-2">
      {incidents.map(incident => <li key={incident.id} className="flex flex-wrap items-center gap-2 text-sm">
        <StateBadge state={incident.state} /><code className="break-all">{incident.group}</code>
        <span>{incident.step >= rule.steps.length ? "Steps complete" : `Step ${incident.step + 1} of ${rule.steps.length}`}</span>
        {incident.error && <span className="text-destructive">{incident.error}</span>}
      </li>)}
    </ul>
  </Section>;
}

function previewRows(previews: RulePreview[]): PreviewRow[] {
  return previews.filter(item => !(item.error && item.group.members.length === 0)).map(item => ({
    key: item.group.key, group: item.group.name || item.group.key, match: item.error ? "error" : !item.known ? "unknown" : item.matched ? "matching" : "clear",
    cores: item.group.cores, cpu: item.group.cpu, rss: item.group.rss,
    targets: item.steps.map((step, index) => `${index + 1}: ${step.targets.processes?.length ?? 0} processes, ${step.targets.sessions?.length ?? 0} sessions`).join("; "),
    error: [item.error, ...item.steps.map(step => step.error)].filter(Boolean).join("; "),
  }));
}

function PreviewTable({ previews, loading, error }: { previews: RulePreview[]; loading: boolean; error: string | undefined }) {
  const unattributed = previews.filter(item => item.error && item.group.members.length === 0);
  return <Section title="Live target preview" collapsible={false} summary="Previewing never executes hooks">
    <div className="space-y-2">
      <p className="text-xs text-muted-foreground">CPU is percent of total host capacity. Open a group row to inspect exact targets.</p>
      <DataTable data={previewRows(previews)} columns={previewColumns} getRowId={row => row.key} loading={loading} emptyMessage={error ? "Preview unavailable. Retry above." : "No attributed groups for this rule."} scrollContainerClassName="max-h-80" showFullscreenControl={false} renderExpandedRow={row => <div className="space-y-4 p-3">{previews.find(item => item.group.key === row.key)?.steps.map((step, index) => <div key={index} className="space-y-2"><h5 className="font-medium">Step {index + 1} · <HookLabel hook={step.hook} /></h5><TargetsView targets={step.targets} /></div>)}</div>} />
      {unattributed.length > 0 && <Section title={`${unattributed.length} groups missing attribution`} defaultOpen={false}>
        <ul className="max-h-40 space-y-1 overflow-auto text-sm">{unattributed.map(item => <li key={item.group.key} className="break-all">{item.group.name || item.group.key}: {item.error}</li>)}</ul>
      </Section>}
    </div>
  </Section>;
}

export function RuleDetail({ rule, previews, incidents, onEvents, previewLoading, previewError }: { rule: Rule; previews: RulePreview[]; incidents: Incident[]; onEvents: () => void; previewLoading: boolean; previewError: string | undefined }) {
  return (
    <section aria-label={`Rule ${rule.name}`} className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-3"><h3 className="text-base font-semibold">{rule.name}</h3><Button size="sm" variant="outline" onClick={onEvents}>View events for {rule.name}</Button></div>
      <div className="grid gap-3 md:grid-cols-2">
        <Section title="Trigger" summary={`held for ${rule.for}`} collapsible={false}><CodeBlock language="cel" source={rule.match} /></Section>
        <Section title="Recovery" summary={`held for ${rule.recoverFor}`} collapsible={false}><CodeBlock language="cel" source={rule.recover || `!(${rule.match})`} /></Section>
      </div>
      <RuleSteps rule={rule} />
      {incidents.length > 0 && <RuleIncidents rule={rule} incidents={incidents} />}
      <PreviewTable previews={previews} loading={previewLoading} error={previewError} />
      <Section title="Rule configuration" defaultOpen={false}><JsonView data={rule} /></Section>
    </section>
  );
}
