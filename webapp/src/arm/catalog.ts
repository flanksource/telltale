import type { Agent, DeployedTarget } from "../agents/api";
import type { ConnectionInfo, DefinitionSummary } from "../definitions/api";
import type { ArmDraft, DraftError, Kind } from "./model";

/** What the wizard offers, as the server lists it. */
export interface ArmCatalog {
  kinds: Kind[];
  connections: ConnectionInfo[];
  definitions: DefinitionSummary[];
  agents: Agent[];
  deployed: DeployedTarget[];
  /** Set when the wizard arms captures for one agent only (/arm/<agent>): its id, which every capture targets. */
  scope?: string;
}

export interface StepProps {
  catalog: ArmCatalog;
  draft: ArmDraft;
  onChange: (next: ArmDraft) => void;
  /** Errors shown only once the step was left or a refusal sent the user back. */
  errors: DraftError[];
}

/** Only a capture that runs on an agent, with the agent as its one target. */
const onAgent = (kind: Kind): Kind => ({ ...kind, seams: ["agent"], defaultSeam: "agent" });

/**
 * The catalog narrowed to the one agent a page arms captures for: the kinds that agent can run (a connected
 * agent's advertised probes; every agent-capable kind for a deployed target, whose probes load when it connects),
 * run on that agent alone, with no saved definitions. A deployed target is armable only in the "deployed" state,
 * as AgentSelect and withOnlyAgent offer it. Anything else is a problem to show instead of a wizard.
 */
export function scopeToAgent(catalog: ArmCatalog, agent: string): { catalog: ArmCatalog } | { problem: string } {
  const connected = catalog.agents.find(candidate => candidate.agentId === agent);
  const target = catalog.deployed.find(candidate => candidate.target === agent);
  if (!connected && !target) return { problem: `Agent ${agent} is not connected and is not a deployed target.` };
  if (!connected && target!.state !== "deployed") {
    return { problem: `Deployed target ${agent} is ${target!.state}${target!.error ? `: ${target!.error}` : ""}. Only a deployed target can be armed.` };
  }
  const runnable = catalog.kinds.filter(kind => kind.seams.includes("agent") && (!connected || connected.probes.some(probe => probe.name === kind.name)));
  if (runnable.length === 0) return { problem: `Agent ${agent} advertises no probe this server can arm.` };
  return {
    catalog: {
      ...catalog,
      kinds: runnable.map(onAgent),
      definitions: [],
      agents: connected ? [connected] : [],
      deployed: connected ? [] : [target!],
      scope: agent,
    },
  };
}

export const errorAt = (errors: DraftError[], path: string) => errors.find(error => error.instancePath === path)?.message;

export function connectionsFor(types: string[], connections: ConnectionInfo[]): ConnectionInfo[] {
  return types.length ? connections.filter(connection => types.includes(connection.type)) : connections;
}
