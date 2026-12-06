import { useMemo, useState } from "react";
import { DetailEmptyState, Tabs } from "@flanksource/clicky-ui/components";
import { TraceFeed } from "@flanksource/clicky-ui/data";
import { useEventSourceFactory } from "@flanksource/clicky-ui/hooks";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import { traceFeedSource } from "../traces/feed";
import type { RunTraces } from "../traces/api";
import { TraceRecords } from "../traces/TraceRecords";
import type { Recording } from "./captures";
import { RecordingHeader } from "./RecordingHeader";

/** `stopFailure` is the last failed stop and the run it was for; it is shown under that run only. */
export function JvmCaptureResults({ agent, recording, stop, stopping, stopFailure }: { agent: string; recording?: Recording; stop: (run: RunTraces) => void; stopping: boolean; stopFailure: { runId: string; error: Error } | undefined }) {
  const open = useEventSourceFactory();
  const [view, setView] = useState("live");
  const mount = recording?.run.mount;
  const kind = recording?.capture.kind;
  const source = useMemo(() => {
    if (!mount || !kind) return undefined;
    const feed = traceFeedSource(mount, open);
    return { loadPage: ((request, signal) => feed.loadPage({ ...request, kind }, signal)) as typeof feed.loadPage, follow: ((request) => feed.follow!({ ...request, kind })) as NonNullable<typeof feed.follow> };
  }, [mount, kind, open]);
  if (!recording || !source) return <DetailEmptyState label="Select a recording or start a capture." description="Events stay available after the capture stops." />;
  const { run, capture } = recording;
  const live = run.status === "running";
  return <div className="flex h-full min-h-0 min-w-0 flex-col gap-3">
    <RecordingHeader agent={agent} kind={capture.kind} run={run} stopping={stopping} onStop={() => stop(run)} />
    {stopFailure?.runId === run.runId && <InlineError title="Could not stop the capture" error={stopFailure.error} />}
    {run.error && <InlineError title="The capture failed" error={run.error} />}
    <Tabs tabs={[{ id: "live", label: "Event stream" }, { id: "records", label: capture.kind === "jvm_trace" ? "Records / call tree" : "Query records" }]} value={view} onChange={setView} />
    <div className={`min-h-0 min-w-0 flex-1 ${view === "live" ? "overflow-hidden" : "overflow-auto"}`}>
      {view === "live"
        ? <TraceFeed key={run.runId} kinds={[capture.kind]} loadPage={source.loadPage} presentation="ansi" {...(live && source.follow ? { follow: source.follow } : {})} />
        : <div className="h-full min-h-[64rem]"><TraceRecords key={capture.ref.stream} run={run.runId} kind={capture.kind} stream={capture.ref.stream} runOnMount /></div>}
    </div>
  </div>;
}
