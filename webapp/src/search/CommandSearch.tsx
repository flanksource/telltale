import { useEffect, useState } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { CommandPalette, CommandPaletteTrigger } from "@flanksource/clicky-ui/components";
import { InlineError, useRouter } from "@flanksource/clicky-ui/rpc";
import { agentKeys, fetchAgents, isConnectedAgent } from "../agents/api";
import { JVM_SECTIONS } from "../jvm/section-list";
import { fetchTopProcesses } from "../top/api";
import { fetchTraceRuns } from "../traces/api";
import { useSetupState } from "../setup/api";
import { searchGroups } from "./commands";

const SEARCH_DEBOUNCE_MS = 150;
const AGENTS_STALE_MS = 30_000;

function useDebounced(value: string, ms: number): string {
  const [debounced, setDebounced] = useState(value);
  useEffect(() => {
    const timer = setTimeout(() => setDebounced(value), ms);
    return () => clearTimeout(timer);
  }, [value, ms]);
  return debounced;
}

/** ⌘K search over the pages, each connected Java agent's JVM tabs, the live processes, by name, command or pid, and the trace runs, by id, command, pid, status or capture kind. */
export function CommandSearch() {
  const { navigate } = useRouter();
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const text = useDebounced(query.trim(), SEARCH_DEBOUNCE_MS);
  const processes = useQuery({
    queryKey: ["top-search", text],
    queryFn: ({ signal }) => fetchTopProcesses({ q: text }, signal),
    enabled: open && text !== "",
    retry: false,
    placeholderData: keepPreviousData,
  });
  const runs = useQuery({ queryKey: ["trace-runs", {}], queryFn: () => fetchTraceRuns(), enabled: open, retry: false });
  // Listing agents makes the server discover and dial local agent endpoints, so a list read in the last
  // AGENTS_STALE_MS (the JVM page's own poll period) serves every open of the palette; the Agents page keeps the same cache fresh.
  const agents = useQuery({ queryKey: agentKeys.connected, queryFn: fetchAgents, enabled: open, staleTime: AGENTS_STALE_MS, retry: false });
  const hasJava = agents.data?.some(agent => isConnectedAgent(agent) && agent.runtime.lang === "java") ?? false;
  const setup = useSetupState({ enabled: open }).data?.enabled === true;
  const failures = [
    { title: "Could not search the processes", query: processes },
    { title: "Could not list the trace runs", query: runs },
    { title: "Could not list the agents, so no JVM tabs are offered", query: agents },
  ].filter(failure => failure.query.error);
  return (
    <>
      <CommandPaletteTrigger onClick={() => setOpen(true)} open={open} label="Search pages, JVM tabs, processes, pids and trace runs…" />
      <CommandPalette
        open={open}
        onOpenChange={setOpen}
        query={query}
        onQueryChange={setQuery}
        placeholder="A page, a JVM tab, a process name, command or pid, or a trace run…"
        loading={runs.isPending || (text !== "" && processes.isPending)}
        groups={searchGroups({
          query,
          setup,
          ...(text && processes.data ? { processes: processes.data.processes } : {}),
          ...(runs.data ? { runs: runs.data.runs } : {}),
          ...(agents.data ? { agents: agents.data } : {}),
          ...(hasJava ? { jvmTabs: JVM_SECTIONS } : {}),
          navigate,
        })}
        footer={failures.length > 0
          ? <div className="space-y-2">{failures.map(({ title, query }) => <InlineError key={title} title={title} error={query.error} retrying={query.isFetching} onRetry={() => void query.refetch()} />)}</div>
          : "↑↓ navigate · ↵ open · esc close"}
      />
    </>
  );
}
