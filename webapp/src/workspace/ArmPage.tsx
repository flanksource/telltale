import { useMemo, useRef, useState } from "react";
import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { Loading } from "@flanksource/clicky-ui/components";
import { FlanksourceIcon } from "@flanksource/clicky-ui/connections";
import { Callout } from "@flanksource/clicky-ui/data";
import { UiCode2 } from "@flanksource/clicky-ui/icons";
import { InlineError, useRouter } from "@flanksource/clicky-ui/rpc";
import { isConnectedAgent, useAgents, useDeployedTargets, type AgentInfo } from "../agents/api";
import { ArmWizard } from "../arm/ArmWizard";
import { scopeToAgent, type ArmCatalog } from "../arm/catalog";
import { EMPTY_DRAFT, agentCapturesDraft, agentProbeDraft, readKinds } from "../arm/model";
import { useConnections, useDefinitions } from "../definitions/api";
import { captureParameters, selectedParameters } from "../jvm/api";
import { PageSlot } from "../layout/PageSlot";
import { fetchStartForm } from "../traces/api";

const INTRO = "Choose what to record and where each capture runs: a connected agent, a saved connection, a local proxy or process. Deploy an agent from any agent picker when none is connected.";

function Chrome({ agent, probe, info, deployedPod }: { agent?: string; probe?: string; info?: AgentInfo; deployedPod?: string }) {
  const { renderLink } = useRouter();
  const heading = <h1 className="whitespace-nowrap text-sm font-semibold" aria-current={agent ? "page" : undefined}>Arm captures</h1>;
  const service = info?.connected ? info.service : info?.known.names?.[0];
  const name = info?.resource["process.executable.name"] || service || info?.resource["service.name"] || deployedPod || agent;
  const runtime = (info?.connected ? info.runtime.lang : info?.known.runtime) || (deployedPod ? "java" : undefined);
  const runtimeLabel = runtime === "go" ? "Go SDK" : runtime === "java" ? "Java agent" : runtime;
  const agentCrumb = <>
    {runtimeLabel && <span role="img" aria-label={runtimeLabel} title={runtimeLabel} className="inline-flex shrink-0">
      {runtime === "go" || runtime === "java" ? <FlanksourceIcon name={runtime} size={16} /> : <UiCode2 className="size-4" />}
    </span>}
    <span className="truncate">{name}</span>
  </>;
  return <>
    <PageSlot name="nav">{agent ? <nav aria-label="Breadcrumb" className="flex min-w-0 items-center gap-2 text-sm">
      {renderLink({ to: "/agents", className: "shrink-0 text-primary underline", children: "Agents" })}
      <span aria-hidden className="text-muted-foreground">›</span>
      {probe
        ? renderLink({ to: `/arm/${encodeURIComponent(agent)}`, className: "inline-flex min-w-0 items-center gap-1.5 text-primary underline", title: name, children: agentCrumb })
        : <span className="inline-flex min-w-0 items-center gap-1.5 text-muted-foreground" title={name}>{agentCrumb}</span>}
      <span aria-hidden className="text-muted-foreground">›</span>
      {heading}
    </nav> : heading}</PageSlot>
    <PageSlot name="actions"><p className="min-w-0 break-all text-sm text-muted-foreground">{agent ? `Every capture added here runs on ${agent}.` : INTRO}</p></PageSlot>
  </>;
}

type Scoped = { catalog: ArmCatalog } | { problem: string };

/** What the page can arm: the whole catalog, or the one agent's. A probe the agent does not run is a problem too. */
function scopeOf(catalog: ArmCatalog, agent: string | undefined, probe: string | undefined): Scoped {
  if (!agent) return { catalog };
  const scoped = scopeToAgent(catalog, agent);
  if ("problem" in scoped || !probe || scoped.catalog.kinds.some(kind => kind.name === probe)) return scoped;
  return { problem: `Agent ${agent} does not run the ${probe} capture.` };
}

/**
 * The wizard, which the operator may be halfway through: whether the agent can be armed at all is decided once, on the
 * first load. After that a poll that no longer lists the agent keeps the wizard (and the draft) mounted, on the last
 * catalog that did, with a notice.
 */
function Body({ catalog, agent, probe }: { catalog: ArmCatalog; agent: string | undefined; probe: string | undefined }) {
  const { navigate } = useRouter();
  const scoped = scopeOf(catalog, agent, probe);
  const [refusal] = useState(() => ("problem" in scoped ? scoped.problem : undefined));
  const lastScoped = useRef<ArmCatalog | undefined>(undefined);
  if ("catalog" in scoped) lastScoped.current = scoped.catalog;
  if (refusal !== undefined) return <InlineError title="Cannot arm captures" error={refusal} />;
  const armable = lastScoped.current!;
  const initial = !agent ? EMPTY_DRAFT : probe ? agentProbeDraft(armable.kinds, agent, probe, captureParameters(probe, selectedParameters(window.location.search))) : agentCapturesDraft();
  return <>
    {"problem" in scoped && <Callout variant="warning" title="The agent is not available right now">
      <p>{scoped.problem} Your captures are kept; the run can start once the agent is back.</p>
    </Callout>}
    <ArmWizard key={`${agent}:${probe}`} catalog={armable} initial={initial} {...(agent ? { initialStep: "captures" as const } : {})} onStarted={run => navigate(`/?run=${encodeURIComponent(run.runId)}`)} />
  </>;
}

/** A query that failed with nothing to show yet; a failed refetch of data already read is not one. */
const firstLoadFailure = (queries: UseQueryResult[]) => queries.find(query => query.isLoadingError);

/** /arm, /arm/<agent> with captures to add for that agent, and /arm/<agent>/<probe> with that capture armed. */
export default function ArmPage({ agent, probe }: { agent?: string; probe?: string }) {
  const form = useQuery({ queryKey: ["trace-start-form"], queryFn: fetchStartForm, retry: false, staleTime: Infinity });
  const connections = useConnections();
  const definitions = useDefinitions();
  const agents = useAgents();
  const kinds = useMemo(() => (form.data ? readKinds(form.data) : undefined), [form.data]);
  const deployed = useDeployedTargets();
  const queries = [form, connections, definitions, agents, deployed];
  const failed = firstLoadFailure(queries);
  const background = queries.find(query => query.isRefetchError);
  const loading = queries.some(query => query.isPending);
  const catalog: ArmCatalog | undefined = kinds && !loading
    ? { kinds, connections: connections.data ?? [], definitions: definitions.data ?? [], agents: (agents.data ?? []).filter(isConnectedAgent), deployed: deployed.data ?? [] }
    : undefined;
  return <div className="flex h-full min-h-0 flex-col gap-3">
    <Chrome agent={agent} probe={probe} info={agents.data?.find(info => info.agentId === agent)} deployedPod={deployed.data?.find(target => target.target === agent)?.pod} />
    {failed?.error && <InlineError title="Could not load the arming form" error={failed.error} retrying={failed.isFetching} onRetry={() => void failed.refetch()} />}
    {!failed && !catalog && <Loading variant="centered" label="Loading the arming form…" />}
    {!failed && background && <InlineError title="Could not refresh the arming form's data" error={background.error} retrying={background.isFetching} onRetry={() => void background.refetch()} />}
    {!failed && catalog && <div className="min-h-0 flex-1 overflow-auto"><Body catalog={catalog} agent={agent} probe={probe} /></div>}
  </div>;
}
