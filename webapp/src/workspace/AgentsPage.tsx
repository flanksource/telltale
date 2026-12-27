import { useState, type ReactNode } from "react";
import { Button, DetailEmptyState, Loading } from "@flanksource/clicky-ui/components";
import { Badge, StatusDot } from "@flanksource/clicky-ui/data";
import { UiBox, UiCode2, UiDesktop, UiK8sPod, UiLink, UiNamespace, UiServerProcess, UiTag, UiWarningTriangle } from "@flanksource/clicky-ui/icons";
import { InlineError, useRouter } from "@flanksource/clicky-ui/rpc";
import { useAgents, type AgentInfo } from "../agents/api";
import { DeployAgentDialog } from "../agents/DeployAgentDialog";
import { PageSlot } from "../layout/PageSlot";

const runtimeOf = (agent: AgentInfo) => (agent.connected ? agent.runtime.lang : agent.known.runtime);
const serviceOf = (agent: AgentInfo) => (agent.connected ? agent.service : agent.known.names?.[0]);

/** Resource attributes shown as an icon fact, in order. */
const ICON_ATTRIBUTES: { key: string; label: string; icon: IconComponent }[] = [
  { key: "process.pid", label: "PID", icon: UiServerProcess },
  { key: "host.name", label: "Host", icon: UiDesktop },
  { key: "k8s.namespace.name", label: "Namespace", icon: UiNamespace },
  { key: "k8s.pod.name", label: "Pod", icon: UiK8sPod },
  { key: "k8s.container.name", label: "Container", icon: UiBox },
];
/** Attributes the card already says some other way: the service, runtime and target id. */
const SHOWN_ELSEWHERE = new Set(["service.name", "process.runtime.name", "process.runtime.version", "telltale.target.id", "telltale.deployer", ...ICON_ATTRIBUTES.map(attribute => attribute.key)]);

type IconComponent = typeof UiServerProcess;

function Fact({ icon: Icon, label, title, children }: { icon: IconComponent; label: string; title?: string; children: ReactNode }) {
  return <span data-fact={label} title={title ?? label} className="inline-flex min-w-0 items-center gap-1 text-xs text-muted-foreground">
    <Icon aria-hidden className="size-3.5 shrink-0" />
    <span className="truncate">{children}</span>
  </span>;
}

/** The second row of a card: runtime, where it runs, and the rest of its attributes folded into one tag. */
function AgentFacts({ agent }: { agent: AgentInfo }) {
  const runtime = runtimeOf(agent);
  const others = Object.entries({ ...agent.resource, ...(agent.connected ? agent.labels : {}) }).filter(([key]) => !SHOWN_ELSEWHERE.has(key));
  return <div className="flex flex-wrap items-center gap-x-4 gap-y-1 pl-7">
    {runtime && <Fact icon={UiCode2} label="Runtime">{runtime}{agent.connected && agent.runtime.version && ` ${agent.runtime.version}`}</Fact>}
    {ICON_ATTRIBUTES.map(({ key, label, icon }) => agent.resource[key] !== undefined && <Fact key={key} icon={icon} label={label} title={`${label}: ${agent.resource[key]}`}>{String(agent.resource[key])}</Fact>)}
    {!agent.connected && agent.known.endpoint && <Fact icon={UiLink} label="Endpoint">{agent.known.endpoint}</Fact>}
    {agent.connected && agent.warnings?.map(warning => <Badge key={warning} size="xs" tone="warning" icon={UiWarningTriangle}>{warning}</Badge>)}
    {others.length > 0 && <Fact icon={UiTag} label="Other attributes" title={others.map(([key, value]) => `${key}: ${value}`).join("\n")}>+{others.length}</Fact>}
  </div>;
}

function groupAgents(agents: AgentInfo[]): Map<string, AgentInfo[]> {
  const groups = new Map<string, AgentInfo[]>();
  for (const agent of agents) groups.set(agent.group, [...(groups.get(agent.group) ?? []), agent]);
  return groups;
}

/** One agent in two rows: what it is and what can be done with it, then the facts about where it runs. */
function AgentCard({ agent }: { agent: AgentInfo }) {
  const { navigate } = useRouter();
  const id = encodeURIComponent(agent.agentId);
  const service = serviceOf(agent);
  const runtime = runtimeOf(agent);
  const inPod = agent.resource["k8s.pod.name"] !== undefined || agent.agentId.startsWith("deployer/");
  const TypeIcon = inPod ? UiK8sPod : UiServerProcess;
  return <article aria-label={agent.agentId} className={`space-y-1 border-l-2 px-3 py-2 hover:bg-muted/30 ${agent.connected ? "border-l-emerald-400" : "border-l-amber-400"}`}>
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
      <span title={inPod ? "Kubernetes pod" : "Process"} className="inline-flex"><TypeIcon aria-hidden className="size-4 shrink-0 text-muted-foreground" /></span>
      <div className="flex min-w-0 flex-1 items-baseline gap-2">
        <h3 className="truncate text-sm font-medium">{service || agent.agentId}</h3>
        {service && service !== agent.agentId && agent.agentId !== String(agent.resource["process.pid"]) && <code className="truncate text-xs text-muted-foreground">{agent.agentId}</code>}
      </div>
      <StatusDot status={agent.connected ? "success" : "warning"} label={agent.connected ? "Connected" : "Not connected"} />
      {!agent.connected && agent.known.state && <span className="text-xs text-muted-foreground">{agent.known.state}</span>}
      {agent.connected && <Button size="sm" variant="outline" onClick={() => navigate(`/arm/${id}`)}>Arm capture</Button>}
      {runtime === "java" && <Button size="sm" variant="outline" onClick={() => navigate(`/jvm/${id}`)}>JVM diagnostics</Button>}
    </div>
    <AgentFacts agent={agent} />
  </article>;
}

export default function AgentsPage() {
  const { navigate } = useRouter();
  const agents = useAgents();
  const [deploying, setDeploying] = useState(false);
  const groups = groupAgents(agents.data ?? []);
  const connected = (agents.data ?? []).filter(agent => agent.connected).length;
  // One new agent opens its JVM diagnostics; several deployed targets stay listed here.
  const deployed = (ids: string[]) => {
    if (ids.length === 1) navigate(`/jvm/${encodeURIComponent(ids[0]!)}`);
  };
  return <div className="flex h-full min-h-0 min-w-0 flex-col gap-3">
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
      {[...groups].map(([group, entries]) => <section key={group} className="overflow-hidden rounded-lg border border-border" aria-label={group}>
        <header className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-border bg-muted/40 px-3 py-2">
          <h2 className="break-words text-sm font-semibold">{group}</h2>
          <span className="text-xs text-muted-foreground">{entries.filter(agent => agent.connected).length}/{entries.length} connected</span>
        </header>
        <div className="divide-y divide-border">{entries.map(agent => <AgentCard key={agent.agentId} agent={agent} />)}</div>
      </section>)}
    </div>
  </div>;
}
