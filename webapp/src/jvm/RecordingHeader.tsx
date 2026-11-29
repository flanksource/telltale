import { useEffect, useState } from "react";
import { Button } from "@flanksource/clicky-ui/components";
import { Badge, Callout } from "@flanksource/clicky-ui/data";
import { useRouter } from "@flanksource/clicky-ui/rpc";
import { formatDuration } from "@flanksource/clicky-ui/utils";
import type { RunTraces } from "../traces/api";
import { recordedDeadline } from "./captures";
import { StoredStateNotice } from "./StoredStateNotice";

const STATUS_TONE = { running: "info", succeeded: "success", failed: "danger", unfinished: "warning", standing: "neutral" } as const;

export const statusTone = (status: RunTraces["status"]) => STATUS_TONE[status];

function useSecondTicker() {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);
  return now;
}

/** How long past its duration a capture may still be listed as running: the server restores the bytecode and the list follows a moment later. */
const ENDING_GRACE_MS = 20_000;

function deadlineText(deadline: number, now: number) {
  if (deadline > now) return `ends in ${formatDuration(deadline - now)}`;
  if (now - deadline <= ENDING_GRACE_MS) return "reached its duration and is being ended";
  return `was due to end ${formatDuration(now - deadline)} ago and is still running`;
}

function Timing({ agent, kind, run }: { agent: string; kind: string; run: RunTraces }) {
  const now = useSecondTicker();
  const [, rerender] = useState(0);
  const started = run.startedAt ? Date.parse(run.startedAt) : undefined;
  let deadline: number | undefined;
  let unreadable: unknown;
  try { deadline = recordedDeadline(agent, kind, run.runId); } catch (error) { unreadable = error; }
  return <div className="tabular-nums">
    {started !== undefined && <>recording for {formatDuration(Math.max(0, now - started))}</>}
    {deadline !== undefined && <>{started !== undefined ? " · " : ""}{deadlineText(deadline, now)}</>}
    {unreadable !== undefined && <StoredStateNotice title="When this capture ends is unknown" error={unreadable} onForgotten={() => rerender(count => count + 1)} />}
  </div>;
}

/** An armed capture is a Callout with its elapsed time, the time left when this browser set one, Stop and the link to the run; an ended one is a plain row. */
export function RecordingHeader({ agent, kind, run, stopping, onStop }: { agent: string; kind: string; run: RunTraces; stopping: boolean; onStop: () => void }) {
  const { renderLink } = useRouter();
  const open = renderLink({ to: `/?run=${encodeURIComponent(run.runId)}`, children: "Open full run", className: "underline" });
  if (run.status !== "running") {
    return <div className="flex flex-wrap items-center gap-3 text-sm"><strong className="break-all font-mono">{run.runId}</strong><Badge size="sm" tone={statusTone(run.status)} clickToCopy={false}>{run.status}</Badge>{open}</div>;
  }
  return <Callout variant="note" badge="recording" label={run.runId} className="my-0">
    <div className="flex flex-wrap items-center gap-3 text-sm">
      <Timing agent={agent} kind={kind} run={run} />
      <Button type="button" size="sm" variant="outline" disabled={stopping} loading={stopping} onClick={onStop}>{kind === "jvm_trace" ? "Stop and restore" : "Stop recording"}</Button>
      {open}
    </div>
  </Callout>;
}
