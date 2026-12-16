import { useEffect, useRef, useState } from "react";
import { Button, Checkbox, Field, InputField, Loading } from "@flanksource/clicky-ui/components";
import { Callout } from "@flanksource/clicky-ui/data";
import { useJvm } from "@flanksource/clicky-ui/jvm";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import { useQueryClient } from "@tanstack/react-query";
import { failure } from "../traces/api";
import { goDurationMs } from "./captures";
import { WithInstrumentation } from "./InstrumentationGate";
import { useSearchState } from "./state";

const KEYS = ["snapshotJfr", "snapshotDuration", "snapshotHistogram"] as const;
const MAX_JFR_MS = 300_000;

function validJfrDuration(duration: string) {
  try { const ms = goDurationMs(duration); return ms > 0 && ms <= MAX_JFR_MS; } catch { return false; }
}

type Download = { url: string; partial: boolean };

/** A JVM without instrumentation gets it from the collector's class loader and telemetry reads, whatever `allowMutation` says: the operator agrees to that first. */
function AttachNotice({ allowMutation, acknowledged, onAcknowledge }: { allowMutation: boolean; acknowledged: boolean; onAcknowledge: (acknowledged: boolean) => void }) {
  return <Callout variant="warning" label="Creating the bundle attaches instrumentation" className="my-0">
    <div className="space-y-2">
      <p>This JVM has no instrumentation attached. Collecting the bundle reads its class loaders and telemetry, which loads the Telltale agent into the running JVM through a helper JDK process, and affects every application in it.</p>
      {!allowMutation && <p>This agent is configured read-only (<code>allowMutation: false</code>), and creating the bundle still attaches instrumentation.</p>}
      <Checkbox checked={acknowledged} label="Load the instrumentation agent into this JVM" onChange={onAcknowledge} />
    </div>
  </Callout>;
}

function SnapshotForm({ agent, attached, allowMutation }: { agent: string; attached: boolean; allowMutation: boolean }) {
  const [url, change] = useSearchState(KEYS);
  const { keys } = useJvm();
  const queryClient = useQueryClient();
  const jfr = url.snapshotJfr === "true";
  const histogram = url.snapshotHistogram === "true";
  const duration = url.snapshotDuration ?? "30s";
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<unknown>();
  const [cancelled, setCancelled] = useState(false);
  const [acknowledged, setAcknowledged] = useState(false);
  const [download, setDownload] = useState<Download>();
  const controller = useRef<AbortController | undefined>(undefined);
  useEffect(() => () => controller.current?.abort(), []);
  useEffect(() => () => { if (download) URL.revokeObjectURL(download.url); }, [download]);
  async function collect() {
    const abort = new AbortController();
    controller.current = abort;
    setPending(true); setError(undefined); setCancelled(false); setDownload(undefined);
    try {
      const response = await fetch("/api/v1/jvm/snapshot", {
        method: "POST", headers: { "Content-Type": "application/json" }, signal: abort.signal,
        body: JSON.stringify({ agent, ...(jfr ? { jfr: duration } : {}), heapHistogram: histogram }),
      });
      if (!response.ok) throw await failure(response, "Collect JVM snapshot");
      setDownload({ url: URL.createObjectURL(await response.blob()), partial: response.headers.get("X-Telltale-Snapshot-Status") === "partial" });
    } catch (cause) { if (abort.signal.aborted) setCancelled(true); else setError(cause); }
    // Collecting reads class loaders and telemetry, which attaches instrumentation: the status, and the guard and gates that follow it, must see that now rather than at the next poll.
    finally { setPending(false); controller.current = undefined; void queryClient.invalidateQueries({ queryKey: keys.status }); }
  }
  const validDuration = validJfrDuration(duration);
  return <form className="space-y-4" onSubmit={event => { event.preventDefault(); void collect(); }}>
    <p className="text-sm">Collect OS/JVM settings, system properties, environment, resource usage and limits, metrics, thread dump, class loaders, logging levels and diagnostic status for agent <code>{agent}</code>. Known secrets are masked.</p>
    <div className="flex flex-col gap-3">
      <Checkbox checked={jfr} disabled={pending} label="Include JFR profiling" onChange={value => change({ ...url, snapshotJfr: value ? "true" : "" })} />
      <Checkbox checked={histogram} disabled={pending} label="Include heap histogram" onChange={value => change({ ...url, snapshotHistogram: value ? "true" : "" })} />
    </div>
    {jfr && <Field label="Recording duration" htmlFor="snapshot-duration" error={validDuration ? undefined : "Enter a positive duration, such as 30s (maximum 5m)."}><InputField id="snapshot-duration" value={duration} disabled={pending} invalid={!validDuration} onChange={value => change({ ...url, snapshotDuration: value })} /></Field>}
    {histogram && <Callout variant="warning" label="Heap inspection may pause the JVM" className="my-0">Counts all objects, including unreachable objects. Cancelling cannot interrupt a native heap walk already in progress.</Callout>}
    {!attached && <AttachNotice allowMutation={allowMutation} acknowledged={acknowledged} onAcknowledge={setAcknowledged} />}
    <div className="flex gap-2"><Button type="submit" disabled={pending || (jfr && !validDuration) || (!attached && !acknowledged)} loading={pending}>Create support bundle</Button>{pending && <Button type="button" variant="outline" onClick={() => controller.current?.abort()}>Cancel</Button>}</div>
    {pending && <Loading label={`Collecting diagnostic evidence${jfr ? ` and ${duration} of profiling` : ""}…`} />}
    {cancelled && <p role="status" className="text-sm text-muted-foreground">Snapshot cancelled.</p>}
    {error !== undefined && <InlineError title="Snapshot failed" error={error} />}
    {download && <div className="space-y-2">
      {download.partial ? <Callout variant="warning" label="Partial bundle" className="my-0">Some collectors failed. See summary.md for details.</Callout> : <p role="status" className="text-sm">Support bundle ready.</p>}
      <a className="text-primary underline" href={download.url} download="telltale-jvm-snapshot.zip">Download support ZIP</a>
    </div>}
  </form>;
}

/** A support bundle of this JVM. Its collectors read class loaders and telemetry, which attach instrumentation to a JVM that has none: without it the form says so and asks first. */
export function JvmSnapshot({ agent }: { agent: string }) {
  return <div className="space-y-3"><h2 className="text-sm font-semibold">Support snapshot</h2><WithInstrumentation>{jvm => <SnapshotForm agent={agent} {...jvm} />}</WithInstrumentation></div>;
}
