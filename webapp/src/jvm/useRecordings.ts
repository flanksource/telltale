import { useEffect, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { jvmKeys } from "@flanksource/clicky-ui/jvm";
import { startRun, stopRun, type RunTraces, type StartRequest } from "../traces/api";
import { useRunList } from "../traces/useRunList";
import { agentRecordings, goDurationMs, pruneDeadlines, rememberDeadline, rememberTargets, type MethodTarget } from "./captures";

function submittedTargets(request: StartRequest): MethodTarget[] {
  const captures = request.traces?.jvm_trace;
  if (!captures) throw new Error("Method capture request is missing its jvm_trace capture");
  return [captures].flat().flatMap(capture => {
    if (!Array.isArray(capture.targets)) throw new Error("Method capture request is missing its targets");
    return capture.targets.map((row: unknown) => {
      if (!row || typeof row !== "object" || !("class" in row) || typeof row.class !== "string" || !("method" in row) || typeof row.method !== "string" || ("loader" in row && typeof row.loader !== "string")) throw new Error("Invalid method capture target");
      return { class: row.class, method: row.method, loader: "loader" in row ? row.loader as string : "" };
    });
  });
}

/** What can be wrong with a request is found before it is sent: a capture that is armed cannot be taken back by a later check. */
function validated(kind: string, request: StartRequest): StartRequest {
  if (kind === "jvm_trace") submittedTargets(request);
  if (request.duration) goDurationMs(request.duration);
  return request;
}

/**
 * The recordings of `kind` made against `agent`, with the mutations that start and stop one. Selecting a recording is the caller's URL state.
 * `bookkeeping` is what this browser could not remember about a recording that did start; it never fails the start.
 */
export function useRecordings(agent: string, kind: string) {
  const client = useQueryClient();
  const queryKey = ["trace-runs", "jvm", agent, kind];
  const query = useRunList(queryKey, { kind, limit: 0 });
  const recordings = agentRecordings(query.data?.runs ?? [], agent, kind);
  const [bookkeeping, setBookkeeping] = useState<unknown>();
  const runs = query.data?.runs;
  const refreshJvm = () => {
    const keys = jvmKeys(agent);
    void client.invalidateQueries({ queryKey: keys.classSources });
    void client.invalidateQueries({ queryKey: keys.status });
  };
  const refresh = () => {
    void client.invalidateQueries({ queryKey: ["trace-runs"] });
    refreshJvm();
  };
  const wasRunning = useRef<Set<string> | undefined>(undefined);
  useEffect(() => {
    if (!runs) return;
    const running = new Set(runs.filter(run => run.status === "running").map(run => run.runId));
    // A capture that ends by itself restores the bytecode it patched, which only the status shows.
    if (wasRunning.current && [...wasRunning.current].some(runId => !running.has(runId))) refreshJvm();
    wasRunning.current = running;
    try { pruneDeadlines(agent, kind, running); } catch (error) { setBookkeeping(error); }
  }, [agent, kind, runs]);
  const start = useMutation({
    mutationFn: (request: StartRequest) => startRun(validated(kind, request)),
    onSuccess: (run, request) => {
      client.setQueryData(queryKey, (old: { runs: RunTraces[] } | undefined) => ({ runs: [run, ...(old?.runs ?? []).filter(item => item.runId !== run.runId)] }));
      refresh();
      try {
        if (kind === "jvm_trace") rememberTargets(agent, submittedTargets(request));
        if (request.duration) rememberDeadline({ agent, kind, runId: run.runId, startedAt: run.startedAt, duration: request.duration });
      } catch (error) { setBookkeeping(error); }
    },
  });
  const stop = useMutation({ mutationFn: stopRun, onSettled: refresh });
  const stopFailure = stop.error && stop.variables ? { runId: stop.variables.runId, error: stop.error } : undefined;
  const stoppingId = stop.isPending ? stop.variables?.runId : undefined;
  return { query, recordings, start, stop, stoppingId, stopFailure, bookkeeping, forgetBookkeeping: () => setBookkeeping(undefined) };
}
