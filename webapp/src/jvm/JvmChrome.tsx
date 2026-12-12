import { Combobox } from "@flanksource/clicky-ui/components";
import { Callout } from "@flanksource/clicky-ui/data";
import { useRouter } from "@flanksource/clicky-ui/rpc";
import { JvmStatusBar, summarisePatches, useJvmPatches, useJvmStatus } from "@flanksource/clicky-ui/jvm";
import { useAgents, type AgentInfo } from "../agents/api";
import { PageSlot } from "../layout/PageSlot";
import { jvmHref } from "./diagnostics";
import { RetryError } from "./RetryError";

const isJava = (agent: AgentInfo) => (agent.connected ? agent.runtime.lang : agent.known.runtime) === "java";

function AgentSwitcher({ agent, section }: { agent: string; section: string }) {
  const { navigate } = useRouter();
  const agents = useAgents(30_000);
  const ids = (agents.data ?? []).filter(isJava).map(info => info.agentId);
  const options = (ids.includes(agent) ? ids : [agent, ...ids]).map(id => ({ value: id, label: id }));
  return <>
    <Combobox ariaLabel="JVM agent" className="w-72 min-w-0" size="sm" required allowCustomValue={false} value={agent} options={options} loading={agents.isPending} invalid={agents.isError}
      onChange={id => { if (id && id !== agent) navigate(`/jvm/${encodeURIComponent(id)}/${section}`); }} />
    {agents.isError && <RetryError title="Agent list unavailable" query={agents} className="flex min-w-0 items-center gap-2" />}
  </>;
}

export function JvmChrome({ agent, section }: { agent: string; section: string }) {
  const { renderLink } = useRouter();
  const status = useJvmStatus();
  const arm = renderLink({ to: `/arm/${encodeURIComponent(agent)}`, className: "text-primary underline", children: "Arm capture" });
  return <>
    <PageSlot name="nav"><nav aria-label="Breadcrumb" className="flex min-w-0 items-center gap-2 text-sm">
      {renderLink({ to: "/agents", className: "shrink-0 text-primary underline", children: "Agents" })}
      <span aria-hidden className="text-muted-foreground">›</span>
      <AgentSwitcher agent={agent} section={section} />
      <span aria-hidden className="text-muted-foreground">›</span>
      <h1 className="shrink-0 text-sm font-semibold" aria-current="page">JVM diagnostics</h1>
    </nav></PageSlot>
    <PageSlot name="actions">
      {!status.data ? arm : <div className="min-w-0 flex-1 basis-full"><JvmStatusBar actions={arm} /></div>}
    </PageSlot>
  </>;
}

/** Above every tab while the JVM runs modified bytecode: a warning, a caution when a patch has no lease to restore it. */
export function PatchCallout({ agent }: { agent: string }) {
  const { renderLink } = useRouter();
  const patches = useJvmPatches();
  if (patches.isError) return <RetryError title="Patch register unavailable" query={patches} />;
  const { patched, unleased } = summarisePatches(patches.data ?? []);
  if (patched === 0) return null;
  return <Callout variant={unleased > 0 ? "caution" : "warning"} label={unleased > 0 ? "Patch without a lease" : "Patched bytecode"} className="my-0">
    {patched} {patched === 1 ? "class runs" : "classes run"} modified bytecode in this JVM{unleased > 0 ? `, ${unleased} without a lease that would restore ${unleased === 1 ? "it" : "them"}` : ""}.{" "}
    {renderLink({ to: jvmHref(agent, "patches", {}), className: "underline", children: "Review patches" })}
  </Callout>;
}
