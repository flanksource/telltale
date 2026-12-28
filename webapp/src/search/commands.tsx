import type { CommandGroup, CommandItem } from "@flanksource/clicky-ui/components";
import { UiActivity, UiStack, UiTerminal } from "@flanksource/clicky-ui/icons";
import { isConnectedAgent, type AgentInfo } from "../agents/api";
import { pageSections } from "../layout/pages";
import type { RunTraces } from "../traces/api";
import type { ProcessSample } from "../top/api";

// The pure side of the ⌘K search: the palette's groups for a query, the pages,
// the JVM tabs of each connected Java agent, the live processes the server
// matched and the trace runs it holds.

export const PROCESS_LIMIT = 8;
export const PROGRAM_LIMIT = 5;
export const RUN_LIMIT = 8;
/** Tabs shown per Java agent before anything is typed; typing searches all of them. */
const JVM_IDLE_LIMIT = 4;

/** One tab of the JVM diagnostics page: `/jvm/<agent>/<slug>`, as `JVM_SECTIONS` lists them. */
export interface JvmTab {
  slug: string;
  label: string;
  icon: CommandItem["icon"];
}

export interface SearchSources {
  query: string;
  /** The live processes whose name, command or pid holds the query; undefined until they are read. */
  processes?: ProcessSample[];
  runs?: RunTraces[];
  /** The agents the server lists; the connected Java ones get a command per JVM tab once `jvmTabs` is known. */
  agents?: AgentInfo[];
  jvmTabs?: readonly JvmTab[];
  /** The server says that setup is enabled, so it is a page to go to. */
  setup?: boolean;
  navigate: (to: string) => void;
}

function pageGroup(navigate: (to: string) => void, setup: boolean): CommandGroup {
  return {
    id: "pages",
    heading: "Pages",
    items: pageSections(setup).flatMap(section => section.items).map(page => ({ id: `page:${page.to}`, label: page.label, icon: page.icon, keywords: [...page.keywords], onSelect: () => navigate(page.to) })),
  };
}

function jvmGroups({ agents, jvmTabs, query, navigate }: Pick<SearchSources, "agents" | "jvmTabs" | "navigate"> & { query: string }): CommandGroup[] {
  if (!agents || !jvmTabs) return [];
  return agents.filter(isConnectedAgent).filter(agent => agent.runtime.lang === "java").map(agent => ({
    id: `jvm:${agent.agentId}`,
    heading: `JVM · ${agent.service || agent.agentId}`,
    ...(query === "" ? { limit: JVM_IDLE_LIMIT } : {}),
    items: jvmTabs.map(tab => ({
      id: `jvm:${agent.agentId}:${tab.slug}`,
      label: tab.label,
      icon: tab.icon,
      description: `${agent.service ? `${agent.service} · ` : ""}${agent.agentId}`,
      keywords: ["jvm", "java", agent.service, agent.agentId].filter(Boolean),
      onSelect: () => navigate(`/jvm/${encodeURIComponent(agent.agentId)}/${tab.slug}`),
    })),
  }));
}

/** Where the overview selects a run. */
export function runPath(runId: string): string {
  return `/?${new URLSearchParams({ run: runId })}`;
}

function runItem(run: RunTraces, navigate: (to: string) => void): CommandItem {
  const target = run.command?.join(" ") ?? (run.pid ? `pid ${run.pid}` : undefined);
  return {
    id: `run:${run.runId}`,
    label: run.runId,
    icon: UiActivity,
    ...(target ? { description: target } : {}),
    keywords: [run.status, ...(run.pid ? [String(run.pid)] : []), ...(run.captures ?? []).map(capture => capture.kind)],
    trailing: <span className="text-xs text-muted-foreground">{run.status}</span>,
    onSelect: () => navigate(runPath(run.runId)),
  };
}

function programItems(processes: ProcessSample[], navigate: (to: string) => void): CommandItem[] {
  const byName = new Map<string, ProcessSample[]>();
  for (const process of processes) byName.set(process.name, [...(byName.get(process.name) ?? []), process]);
  return [...byName.entries()].map(([name, members]) => ({
    id: `program:${name}`,
    label: name,
    icon: UiStack,
    description: `${members.length} ${members.length === 1 ? "process" : "processes"}`,
    keywords: members.flatMap(member => [String(member.pid), member.command]),
    onSelect: () => navigate(`/top/${encodeURIComponent(name)}`),
  }));
}

/** The palette's groups: a typed pid no live process has, the live processes and programs matching the query, and the trace runs. */
export function searchGroups({ query, processes, runs, agents, jvmTabs, setup = false, navigate }: SearchSources): CommandGroup[] {
  const text = query.trim();
  const groups: CommandGroup[] = [];
  if (/^\d+$/.test(text) && !processes?.some(process => String(process.pid) === text)) {
    groups.push({
      id: "pid",
      heading: "Process id",
      items: [{ id: `pid:${text}`, label: `Process ${text}`, icon: UiTerminal, description: "and the processes under it", keywords: [text], onSelect: () => navigate(`/top/${text}`) }],
    });
  }
  groups.push(pageGroup(navigate, setup), ...jvmGroups({ agents, jvmTabs, query: text, navigate }));
  if (text && processes) {
    groups.push({
      id: "processes",
      heading: "Processes",
      limit: PROCESS_LIMIT,
      items: processes.map(process => ({
        id: `process:${process.pid}`,
        label: process.name,
        icon: UiTerminal,
        description: `pid ${process.pid} · ${process.command}`,
        keywords: [String(process.pid)],
        onSelect: () => navigate(`/top/${process.pid}`),
      })),
    });
    groups.push({ id: "programs", heading: "Programs", limit: PROGRAM_LIMIT, items: programItems(processes, navigate) });
  }
  if (runs) groups.push({ id: "runs", heading: "Trace runs", limit: RUN_LIMIT, items: runs.map(run => runItem(run, navigate)) });
  return groups;
}
