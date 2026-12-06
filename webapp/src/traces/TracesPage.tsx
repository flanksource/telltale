import { useEffect, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Button, Combobox, DetailEmptyState, Loading } from "@flanksource/clicky-ui/components";
import { Badge } from "@flanksource/clicky-ui/data";
import { InlineError, useRouter } from "@flanksource/clicky-ui/rpc";
import { stopRun, type RunTraces } from "./api";
import { TracesPanel } from "./TracesPanel";
import { PageSlot } from "../layout/PageSlot";
import { useRunList } from "./useRunList";

const readSelectedRun = () => new URLSearchParams(window.location.search).get("run") ?? undefined;

// The viewer's selected run lives in the URL as ?run=, next to parameters other panels own.
function useSelectedRun(): [string | undefined, (run: string) => void] {
  const [run, setRun] = useState(readSelectedRun);
  // Navigation, such as the ⌘K search selecting a run, changes the URL under the mounted page.
  useEffect(() => {
    const follow = () => setRun(readSelectedRun());
    window.addEventListener("popstate", follow);
    return () => window.removeEventListener("popstate", follow);
  }, []);
  useEffect(() => {
    const params = new URLSearchParams(window.location.search);
    if (run) params.set("run", run); else params.delete("run");
    const search = params.toString();
    window.history.replaceState(null, "", `${window.location.pathname}${search ? `?${search}` : ""}${window.location.hash}`);
  }, [run]);
  return [run, setRun];
}

function RunSummary({ run, readOnly = false }: { run: RunTraces; readOnly?: boolean }) {
  const queryClient = useQueryClient();
  const { renderLink } = useRouter();
  const stop = useMutation({
    mutationFn: () => stopRun(run),
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: ["trace-runs"] }),
  });
  // A host run traces the host, not a command or a pid, and is live while it is running (it has no live sessions).
  const hostRun = !run.standing && !run.pid && !run.command?.length;
  const running = !!run.standing || !!run.live || (hostRun && run.status === "running");
  const command = <code className="break-all whitespace-normal">{run.standing ? "standing store" : run.pid ? `pid ${run.pid}` : hostRun ? "host run" : run.command?.join(" ")}</code>;
  // The read-only viewer serves no definitions page, so it names no link to one.
  const definition = !readOnly && run.definition && renderLink({
    to: `/definitions/${encodeURIComponent(run.definition.name)}`, className: "text-primary underline",
    children: `Definition ${run.definition.name}`,
  });
  const errors = [
    ...(run.error ? [{ title: "The run could not end cleanly", error: run.error }] : []),
    ...(run.checkpointErrors ?? []).map(error => ({ title: "A checkpoint failed", error })),
  ];
  const failed = errors.length ? (
    <div className="space-y-2">
      {errors.map(({ title, error }, index) => <InlineError key={index} title={title} error={error} />)}
    </div>
  ) : null;
  if (!running) {
    return (
      <div className="space-y-1">
        <p className="flex flex-wrap items-center gap-x-3 text-sm text-muted-foreground"><span>{command} {run.pid ? "attached run ended" : hostRun ? "ended" : `exited with code ${run.exitCode}`}</span>{definition}</p>
        {failed}
      </div>
    );
  }
  return (
    <div className="flex flex-wrap items-center gap-3 text-sm">
      <span role="status"><Badge size="sm" tone="info" clickToCopy={false}>running</Badge></span>
      {command}
      {definition}
      {!readOnly && !run.standing && <Button type="button" size="sm" variant="outline" disabled={stop.isPending} onClick={() => stop.mutate()}>Stop</Button>}
      {stop.error && <InlineError title="Could not stop the run" error={stop.error} />}
    </div>
  );
}

export function RunDetail({ run, readOnly = false }: { run: RunTraces; readOnly?: boolean }) {
  if (run.unavailable) return <div role="alert"><DetailEmptyState label="This run cannot be shown" description={run.unavailable} /></div>;
  return <TracesPanel run={run} readOnly={readOnly} summary={<RunSummary run={run} readOnly={readOnly} />} />;
}

/** The runs the server holds, newest first: the selected one's captures and processes, live while it runs. */
export default function TracesPage() {
  const [selected, select] = useSelectedRun();
  const result = useRunList(["viewer-run"]);
  if (result.isPending) return <Loading variant="centered" label="Loading trace run…" />;
  if (result.error && !result.data) return <InlineError title="Could not list the trace runs" error={result.error} retrying={result.isFetching} onRetry={() => void result.refetch()} />;
  const runs = result.data?.runs ?? [];
  const run = runs.find(candidate => candidate.runId === selected) ?? runs[0];
  if (!run) return <DetailEmptyState label="The viewer has no trace run." />;
  return <div className="flex h-full min-h-0 flex-col gap-3">
    {result.error && <InlineError title="Could not refresh the trace runs" error={result.error} onRetry={() => void result.refetch()} />}
    <PageSlot name="nav">
      <div className="flex min-w-0 items-center gap-3">
        <h1 className="truncate text-sm font-semibold">Recorded trace run</h1>
        {runs.length > 1 && <Combobox ariaLabel="Run" required allowCustomValue={false} className="w-72 max-w-full" value={run.runId} onChange={select}
          options={runs.map(candidate => ({ value: candidate.runId, label: `${candidate.runId} (${candidate.status})` }))} />}
      </div>
    </PageSlot>
    <RunDetail key={run.runId} run={run} readOnly />
  </div>;
}
