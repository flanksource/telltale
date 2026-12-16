import { useState } from "react";
import { Button, Field, Panel, Select } from "@flanksource/clicky-ui/components";
import { Callout } from "@flanksource/clicky-ui/data";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import { defaultProbeOptions, filterError, goDurationMs, methodCaptureRequest, readMethodTargets, recentTargets, type MethodTarget, type ProbeOptions } from "./captures";
import { CaptureDuration, ProbeLimits, ProbeMode, ProbeToggles } from "./InstrumentOptions";
import { InstrumentationGate } from "./InstrumentationGate";
import { JvmCallFilters } from "./JvmCallFilters";
import { JvmCaptureResults } from "./JvmCaptureResults";
import { JvmMethodTargets } from "./JvmMethodTargets";
import { useSearchState } from "./state";
import { StoredStateNotice } from "./StoredStateNotice";
import { useMethodTargets } from "./useMethodTargets";
import { useMutationConsent } from "./useMutationConsent";
import { useRecordings } from "./useRecordings";

const KEYS = ["recording"] as const;
/** The `recording` that says none is selected, so a capture that is armed is not selected for the operator. */
const NO_RECORDING = "none";

function durationError(duration: string): string | undefined {
  try { goDurationMs(duration); return undefined; } catch (error) { return (error as Error).message; }
}

const complete = (targets: MethodTarget[]) => targets.length > 0 && targets.every(row => row.class.trim() && row.method.trim() && !row.loader.startsWith("~"));

function RecentMethods({ agent, onPick }: { agent: string; onPick: (targets: MethodTarget[]) => void }) {
  const [, rerender] = useState(0);
  let recent: string[];
  try { recent = recentTargets(agent); } catch (error) { return <StoredStateNotice title="Recent methods unavailable" error={error} onForgotten={() => rerender(count => count + 1)} />; }
  if (recent.length === 0) return null;
  return <Field label="Recent methods" htmlFor="recent-methods">
    <Select id="recent-methods" value="" options={[{ value: "", label: "Choose a recent method" }, ...recent.map(value => ({ value, label: value }))]} onChange={event => event.target.value && onPick(readMethodTargets(`?${new URLSearchParams({ target: event.target.value })}`))} />
  </Field>;
}

function IdleExplanation() {
  return <Callout variant="note" label="What instrumenting does" className="my-0">
    Instrumenting rewrites the selected methods inside the running JVM so they report their arguments, return values, exceptions and timings. They still run their original bodies, and the original bytecode returns when the capture stops, reaches its event budget or its duration ends. It affects every application in this JVM.
  </Callout>;
}

type Recordings = ReturnType<typeof useRecordings>;

type Targets = { targets: MethodTarget[]; setTargets: (targets: MethodTarget[]) => void };

function InstrumentForm({ agent, recordings, targets, setTargets, onStarted }: Targets & { agent: string; recordings: Recordings; onStarted: (runId: string) => void }) {
  const [options, setOptions] = useState<ProbeOptions>(defaultProbeOptions);
  const [duration, setDuration] = useState("5m");
  const consent = useMutationConsent("Allow method instrumentation");
  const { start } = recordings;
  const invalidFilter = filterError(options);
  const invalidDuration = durationError(duration);
  const canSubmit = consent.allowed && !invalidFilter && !invalidDuration && complete(targets) && !start.isPending;
  return <form className="space-y-4" onSubmit={event => {
    event.preventDefault();
    if (!canSubmit) return;
    start.mutate(methodCaptureRequest({ agent, targets, options, duration, allowed: consent.allowed }), { onSuccess: run => onStarted(run.runId) });
  }}>
    <RecentMethods agent={agent} onPick={setTargets} />
    <JvmMethodTargets agent={agent} targets={targets} onChange={setTargets} />
    <ProbeMode options={options} onChange={setOptions} />
    <div className="grid gap-4 md:grid-cols-3">
      <ProbeToggles options={options} onChange={setOptions} />
      <ProbeLimits options={options} onChange={setOptions} />
      <fieldset className="space-y-3"><legend className="mb-2 text-sm font-medium">Automatic restore</legend><CaptureDuration duration={duration} error={invalidDuration} onChange={setDuration} />{consent.gate}</fieldset>
    </div>
    <JvmCallFilters filters={options} error={invalidFilter} onChange={filters => setOptions(current => ({ ...current, ...filters }))} />
    {start.error && <InlineError title="Could not start the capture" error={start.error} />}
    <div className="flex flex-wrap items-center justify-between gap-3 border-t pt-3"><p className="text-xs text-muted-foreground">Methods run their original bodies and report values and timings.</p><Button type="submit" disabled={!canSubmit} loading={start.isPending}>{targets.length > 1 ? `Instrument ${targets.length} methods` : "Instrument method"}</Button></div>
  </form>;
}

function InstrumentConfiguration({ agent, recordings, armed, onStarted }: { agent: string; recordings: Recordings; armed: boolean; onStarted: (runId: string) => void }) {
  const { targets, setTargets, invalid, dropInvalid } = useMethodTargets();
  return <div className="space-y-4">
    {!armed && <IdleExplanation />}
    {recordings.bookkeeping !== undefined && <StoredStateNotice title="The capture is running, but this browser could not remember it" error={recordings.bookkeeping} onForgotten={recordings.forgetBookkeeping} />}
    {invalid !== undefined ? <div className="space-y-2"><InlineError title="A method in the address cannot be read" error={invalid} /><Button type="button" size="sm" variant="outline" onClick={dropInvalid}>Drop the method from the address</Button></div>
      : <InstrumentationGate agent={agent} what="Instrument"><InstrumentForm agent={agent} recordings={recordings} targets={targets} setTargets={setTargets} onStarted={onStarted} /></InstrumentationGate>}
  </div>;
}

export function JvmInstrument({ agent }: { agent: string }) {
  const [url, change] = useSearchState(KEYS, KEYS);
  const selected = url.recording ?? "";
  const recordings = useRecordings(agent, "jvm_trace");
  const { query, stop, stoppingId, stopFailure } = recordings;
  const active = selected === NO_RECORDING ? undefined : selected ? recordings.recordings.find(row => row.run.runId === selected) : recordings.recordings.find(row => row.run.status === "running");
  const options = [{ value: NO_RECORDING, label: "Choose a recorded capture" }, ...recordings.recordings.map(row => ({ value: row.run.runId, label: `${row.run.runId} · ${row.run.status}` }))];
  const results = <Panel title="Recorded method events"><div className="flex h-[32rem] min-h-0 flex-col overflow-hidden"><JvmCaptureResults agent={agent} recording={active} stop={run => stop.mutate(run)} stopping={stoppingId === active?.run.runId} stopFailure={stopFailure} /></div></Panel>;
  return <div className="flex min-w-0 flex-col gap-3">
    <p className="text-sm text-muted-foreground">Instrument methods without compiling replacement source. Targets stay in the URL so you can reload or share this selection.</p>
    <Field label="Recorded capture" htmlFor="recorded-capture">
      <Select id="recorded-capture" value={active?.run.runId ?? NO_RECORDING} options={options} onChange={event => change({ recording: event.target.value })} />
    </Field>
    {query.error && <InlineError title="Recordings unavailable" error={query.error} onRetry={() => void query.refetch()} retrying={query.isFetching} />}
    {active && results}
    <Panel title="Method instrumentation"><InstrumentConfiguration agent={agent} recordings={recordings} armed={active?.run.status === "running"} onStarted={recording => change({ recording })} /></Panel>
    {!active && results}
  </div>;
}
