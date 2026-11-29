import { useState } from "react";
import { Button, DetailEmptyState, Loading } from "@flanksource/clicky-ui/components";
import { Badge, DataTable, StatusDot, type DataTableColumn } from "@flanksource/clicky-ui/data";
import { UiWarningTriangle } from "@flanksource/clicky-ui/icons";
import { InlineError, useRouter } from "@flanksource/clicky-ui/rpc";
import { useAgents, type AgentInfo } from "../agents/api";
import { DeployAgentDialog } from "../agents/DeployAgentDialog";
import { PageSlot } from "../layout/PageSlot";

type AgentRow = AgentInfo & Record<string, unknown>;

const runtimeOf = (agent: AgentInfo) => (agent.connected ? agent.runtime.lang : agent.known.runtime);
const serviceOf = (agent: AgentInfo) => (agent.connected ? agent.service : agent.known.names?.[0]);
const attributesOf = (agent: AgentInfo) => Object.entries({ ...agent.resource, ...(agent.connected ? agent.labels : {}) });

function groupAgents(agents: AgentInfo[]): Map<string, AgentInfo[]> {
  const groups = new Map<string, AgentInfo[]>();
  for (const agent of agents) groups.set(agent.group, [...(groups.get(agent.group) ?? []), agent]);
  return groups;
}

function agentColumns({ navigate, renderLink }: Pick<ReturnType<typeof useRouter>, "navigate" | "renderLink">): DataTableColumn<AgentRow>[] {
  const open = (path: string, agent: AgentInfo) => navigate(`/${path}/${encodeURIComponent(agent.agentId)}`);
  return [
    { key: "agentId", label: "Agent", grow: true, minWidth: 220, render: (_, agent) => <code className="break-all text-xs">{agent.agentId}</code> },
    { key: "runtime", label: "Runtime", accessor: agent => runtimeOf(agent), render: (_, agent) => <span>{runtimeOf(agent)}{agent.connected && ` ${agent.runtime.version}`}</span> },
    { key: "service", label: "Service", accessor: agent => serviceOf(agent), render: (_, agent) => serviceOf(agent) ?? <span className="text-muted-foreground">-</span> },
    {
      key: "state", label: "State", minWidth: 200,
      render: (_, agent) => (
        <div className="flex min-w-0 flex-col gap-1">
          {agent.connected
            ? <StatusDot status="success" label="Connected" />
            : <StatusDot status="warning" label="Not connected" />}
          {!agent.connected && agent.known.state && <span className="text-xs text-muted-foreground">{agent.known.state}</span>}
          {!agent.connected && agent.known.endpoint && <code className="break-all text-xs text-muted-foreground">{agent.known.endpoint}</code>}
          {agent.connected && agent.warnings?.map(warning => <Badge key={warning} tone="warning" icon={UiWarningTriangle} wrap>{warning}</Badge>)}
        </div>
      ),
    },
    {
      key: "probes", label: "Probes", grow: true, minWidth: 220,
      render: (_, agent) => agent.connected
        ? <div className="flex flex-wrap gap-x-3 gap-y-1">
          {agent.probes.map(probe => renderLink({
            key: probe.name,
            to: `/arm/${encodeURIComponent(agent.agentId)}/${encodeURIComponent(probe.name)}`,
            className: "inline-flex items-center gap-1 hover:underline",
            title: probe.mutates ? "Arm this capture; it changes runtime settings, so mutation must be enabled in the capture target" : "Arm this capture",
            children: <>
              <Badge size="sm" variant="outline">{probe.title || probe.name}</Badge>
              <code className="text-[11px] text-muted-foreground">{probe.name}</code>
              {probe.mutates && <Badge size="xs" tone="warning" icon={UiWarningTriangle}>changes runtime settings</Badge>}
            </>,
          }))}
          {agent.probes.length === 0 && <span className="text-xs text-muted-foreground">No probes advertised</span>}
        </div>
        : <span className="text-xs text-muted-foreground">Probes load when this target connects</span>,
    },
    {
      key: "attributes", label: "Attributes", grow: true, minWidth: 200,
      render: (_, agent) => <div className="flex flex-wrap gap-1">{attributesOf(agent).map(([key, value]) => <Badge key={key} size="xs" variant="outline" tone="neutral">{key}: {value}</Badge>)}</div>,
    },
    {
      key: "actions", label: "Actions", align: "right",
      render: (_, agent) => (
        <div className="flex flex-wrap justify-end gap-1">
          {agent.connected && <Button size="sm" variant="outline" onClick={() => open("arm", agent)}>Arm capture</Button>}
          {runtimeOf(agent) === "java" && <Button size="sm" variant="outline" onClick={() => open("jvm", agent)}>JVM diagnostics</Button>}
        </div>
      ),
    },
  ];
}

export default function AgentsPage() {
  const { navigate, renderLink } = useRouter();
  const agents = useAgents();
  const [deploying, setDeploying] = useState(false);
  const groups = groupAgents(agents.data ?? []);
  const connected = (agents.data ?? []).filter(agent => agent.connected).length;
  const columns = agentColumns({ navigate, renderLink });
  // One new agent opens its JVM diagnostics; several deployed targets stay listed here.
  const deployed = (ids: string[]) => {
    if (ids.length === 1) navigate(`/jvm/${encodeURIComponent(ids[0]!)}`);
  };
  return <div className="flex h-full min-h-0 flex-col gap-3">
    <PageSlot name="nav"><h1 className="whitespace-nowrap text-sm font-semibold" title="Connected agents and saved deployed targets, grouped by namespace, cloud, or host">Agents</h1></PageSlot>
    <PageSlot name="actions">
      <span className="text-sm text-muted-foreground">{agents.data ? `${agents.data.length} ${agents.data.length === 1 ? "agent" : "agents"} · ${connected} connected` : ""}</span>
      <div className="ml-auto flex flex-wrap gap-2">
        <Button size="sm" onClick={() => setDeploying(true)}>Deploy an agent</Button>
        <Button size="sm" variant="outline" onClick={() => void agents.refetch()} disabled={agents.isFetching}>Refresh</Button>
      </div>
    </PageSlot>
    {deploying && <DeployAgentDialog open onClose={() => setDeploying(false)} onDeployed={deployed} />}
    {agents.isPending && <Loading variant="centered" label="Loading agents…" />}
    {agents.error && <InlineError title="Could not list the agents" error={agents.error} retrying={agents.isFetching} onRetry={() => void agents.refetch()} />}
    {agents.data?.length === 0 && (
      <DetailEmptyState
        label="No agents found."
        description={<>
          <Button variant="link" className="h-auto p-0 text-xs" onClick={() => setDeploying(true)}>Deploy the Java agent</Button> into a JVM on this host or into Kubernetes pods, or connect an instrumented application to this Telltale server.
        </>}
      />
    )}
    <div className="min-h-0 flex-1 space-y-4 overflow-auto">
      {[...groups].map(([group, entries]) => <section key={group} className="space-y-2" aria-label={group}>
        <h2 className="break-words text-sm font-semibold">{group}</h2>
        <DataTable<AgentRow> data={entries as AgentRow[]} columns={columns} getRowId={agent => agent.agentId} showFullscreenControl={false} />
      </section>)}
    </div>
  </div>;
}
