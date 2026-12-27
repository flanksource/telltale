import { useState } from "react";
import { InputField, Select, defineFormExtension, type FieldTypeProps } from "@flanksource/clicky-ui/components";

const UNITS = [
  { value: "ms", label: "ms", nanos: 1e6 },
  { value: "s", label: "seconds", nanos: 1e9 },
  { value: "m", label: "minutes", nanos: 60e9 },
  { value: "h", label: "hours", nanos: 3600e9 },
] as const;
type Unit = (typeof UNITS)[number]["value"];

const GO_UNITS: Record<string, number> = { ns: 1, us: 1e3, "µs": 1e3, ms: 1e6, s: 1e9, m: 60e9, h: 3600e9 };
const GO_DURATION = /^(?:\d+(?:\.\d+)?(?:ns|us|µs|ms|s|m|h))+$/;

/**
 * A Go duration as an amount and a picker unit: 250ms stays 250 ms, while one the picker cannot show as typed,
 * such as 1m30s, becomes an amount in the largest unit that holds it whole (90 s). Undefined when it is not a duration.
 */
export function parseDuration(text: string): { amount: string; unit: Unit } | undefined {
  if (!GO_DURATION.test(text)) return undefined;
  const single = /^(\d+(?:\.\d+)?)(ms|s|m|h)$/.exec(text);
  if (single) return { amount: single[1]!, unit: single[2] as Unit };
  const nanos = [...text.matchAll(/(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)/g)].reduce((sum, [, value, unit]) => sum + Number(value) * GO_UNITS[unit!]!, 0);
  const whole = [...UNITS].reverse().find(unit => Number.isInteger(nanos / unit.nanos)) ?? UNITS[0];
  return { amount: String(nanos / whole.nanos), unit: whole.value };
}

/** A number and a unit for a schema string with `format: "duration"`, stored as a Go duration such as 250ms. */
function DurationPicker({ field, value, onChange, fieldId, readOnly }: FieldTypeProps) {
  const text = typeof value === "string" ? value : "";
  const parsed = parseDuration(text);
  const [unit, setUnit] = useState<Unit>(parsed?.unit ?? "ms");
  const amount = parsed?.amount ?? "";
  const shownUnit = parsed?.unit ?? unit;
  const commit = (next: string, nextUnit: Unit) => onChange(next.trim() === "" ? undefined : `${next.trim()}${nextUnit}`);
  return (
    <div className="flex items-center gap-2">
      <InputField
        id={fieldId}
        type="number"
        min={0}
        step="any"
        aria-label={`${field.label} amount`}
        className="w-28"
        value={amount}
        disabled={readOnly}
        invalid={text !== "" && !parsed}
        title={text !== "" && !parsed ? `${text} is not a duration such as 250ms` : undefined}
        onChange={next => commit(next, shownUnit)}
      />
      <Select
        aria-label={`${field.label} unit`}
        className="w-28"
        value={shownUnit}
        disabled={readOnly}
        options={UNITS.map(({ value: option, label }) => ({ value: option, label }))}
        onChange={event => {
          const nextUnit = event.target.value as Unit;
          setUnit(nextUnit);
          if (amount !== "") commit(amount, nextUnit);
        }}
      />
    </div>
  );
}

/** Renders `format: "duration"` schema strings, such as a capture's minimum duration, as a duration picker. */
export const durationFormExtension = defineFormExtension({ name: "telltale-duration", formats: { duration: DurationPicker } });
