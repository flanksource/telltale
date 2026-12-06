import { Checkbox, Field, InputField, SegmentedControl, Select } from "@flanksource/clicky-ui/components";
import type { ProbeOptions } from "./captures";

type Change = (next: ProbeOptions) => void;

const RECORD = {
  args: { label: "Arguments" }, return: { label: "Return value" }, exception: { label: "Exceptions" }, calls: { label: "Nested calls" },
  platform: { label: "Platform calls", note: "Includes JDK calls; can generate many events." },
  gc: { label: "GC counters", note: "Process-wide collection count and pause deltas during each call." },
  alloc: { label: "Allocation counters", note: "Bytes allocated by the calling thread during each call." },
} as const;
const EVENT_LIMITS = [1, 10, 100, 1000, 2147483647].map(value => ({ value: String(value), label: value === 2147483647 ? "Until duration ends" : String(value) }));
const EXPAND_LEVELS = Array.from({ length: 10 }, (_, index) => ({ value: String(index + 1), label: `${index + 1} levels` }));
const STRING_LIMITS = [1024, 4096, 16384, 65536].map(value => ({ value: String(value), label: String(value) }));
const MODES = [{ id: "watch", label: "Watch values" }, { id: "trace", label: "Trace nested calls" }];

export function ProbeMode({ options, onChange }: { options: ProbeOptions; onChange: Change }) {
  return <div className="space-y-2"><h3 className="text-sm font-medium">Mode</h3>
    <SegmentedControl aria-label="Instrumentation mode" value={options.calls ? "trace" : "watch"} options={MODES} onChange={mode => onChange({ ...options, calls: mode === "trace", args: mode === "watch", return: mode === "watch", platform: false })} />
  </div>;
}

export function ProbeToggles({ options, onChange }: { options: ProbeOptions; onChange: Change }) {
  return <fieldset className="flex flex-col gap-2"><legend className="mb-2 text-sm font-medium">What to record</legend>
    {(Object.keys(RECORD) as Array<keyof typeof RECORD>).map(key => {
      const { label, note } = RECORD[key] as { label: string; note?: string };
      return <Checkbox key={key} checked={options[key]} disabled={key === "platform" && !options.calls}
        label={<span>{label}{note && <span className="block text-xs text-muted-foreground">{note}</span>}</span>}
        onChange={value => onChange({ ...options, [key]: value, ...(key === "calls" && !value ? { platform: false } : {}) })} />;
    })}
  </fieldset>;
}

export function ProbeLimits({ options, onChange }: { options: ProbeOptions; onChange: Change }) {
  return <fieldset className="space-y-3"><legend className="mb-2 text-sm font-medium">Limits</legend>
    <Field label="Stop after calls" htmlFor="probe-events"><Select id="probe-events" value={String(options.events)} options={EVENT_LIMITS} onChange={event => onChange({ ...options, events: Number(event.target.value) })} /></Field>
    <Field label="Expand values" htmlFor="probe-expand"><Select id="probe-expand" value={String(options.expand)} options={EXPAND_LEVELS} onChange={event => onChange({ ...options, expand: Number(event.target.value) })} /></Field>
    <Field label="String character limit" htmlFor="probe-chars"><Select id="probe-chars" value={String(options.chars)} options={STRING_LIMITS} onChange={event => onChange({ ...options, chars: Number(event.target.value) })} /></Field>
  </fieldset>;
}

export function CaptureDuration({ duration, error, onChange }: { duration: string; error: string | undefined; onChange: (duration: string) => void }) {
  return <Field label="Capture duration" htmlFor="probe-duration" required {...(error ? { error } : { helper: "For example, 30s or 5m. Original bytecode returns when the capture stops, reaches its budget or its duration ends. Closing this page leaves the server-owned capture running." })}>
    <InputField id="probe-duration" required invalid={!!error} value={duration} onChange={onChange} />
  </Field>;
}
