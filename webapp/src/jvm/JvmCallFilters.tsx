import { Button, Checkbox, Field, InputField, Select } from "@flanksource/clicky-ui/components";
import type { ProbeOptions, ValueMatch } from "./captures";

type Filters = Pick<ProbeOptions, "minCost" | "exceptionsOnly" | "match">;

const blankMatch: ValueMatch = { on: "arg", index: 0, path: "", op: "equals", value: "" };
const VALUE_OPTIONS = [{ value: "arg", label: "Argument" }, { value: "return", label: "Return value" }];
const OPERATOR_OPTIONS = ["equals", "contains", "regex"].map(value => ({ value, label: value }));

/** Which root calls the agent keeps; everything else is counted as filtered, not recorded. */
export function JvmCallFilters({ filters, error, onChange }: { filters: Filters; error: string | undefined; onChange: (next: Filters) => void }) {
  const setMatch = (position: number, patch: Partial<ValueMatch>) => onChange({ ...filters, match: filters.match.map((row, index) => index === position ? { ...row, ...patch } : row) });
  return <fieldset className="space-y-3"><legend className="mb-2 text-sm font-medium">Keep only calls</legend>
    <p className="text-xs text-muted-foreground">The agent holds each outermost call and keeps it, with everything nested in it, only when it passes every filter. The rest are counted as filtered.</p>
    <div className="flex flex-wrap items-end gap-4">
      <Field className="w-48" label="Minimum cost" htmlFor="call-filter-cost"><InputField id="call-filter-cost" placeholder="250ms" value={filters.minCost} onChange={minCost => onChange({ ...filters, minCost })} /></Field>
      <Checkbox checked={filters.exceptionsOnly} onChange={exceptionsOnly => onChange({ ...filters, exceptionsOnly })} label="Only calls that threw" />
    </div>
    {filters.match.map((row, position) => <div key={position} className="flex flex-wrap items-end gap-2" aria-label={`Match ${position + 1}`} role="group">
      <Field className="w-40" label="Value" htmlFor={`call-filter-on-${position}`}><Select id={`call-filter-on-${position}`} value={row.on} options={VALUE_OPTIONS} onChange={event => setMatch(position, { on: event.target.value as ValueMatch["on"] })} /></Field>
      {row.on === "arg" && <Field className="w-24" label="Index" htmlFor={`call-filter-index-${position}`}><InputField id={`call-filter-index-${position}`} type="number" min={0} value={String(row.index)} onChange={index => setMatch(position, { index: Number(index) })} /></Field>}
      <Field className="w-48" label="Path" htmlFor={`call-filter-path-${position}`}><InputField id={`call-filter-path-${position}`} placeholder="customer.name" value={row.path} onChange={path => setMatch(position, { path })} /></Field>
      <Field className="w-36" label="Operator" htmlFor={`call-filter-op-${position}`}><Select id={`call-filter-op-${position}`} value={row.op} options={OPERATOR_OPTIONS} onChange={event => setMatch(position, { op: event.target.value as ValueMatch["op"] })} /></Field>
      <Field className="w-48" label="Text" htmlFor={`call-filter-text-${position}`}><InputField id={`call-filter-text-${position}`} value={row.value} onChange={value => setMatch(position, { value })} /></Field>
      <Button type="button" variant="outline" aria-label={`Remove match ${position + 1}`} onClick={() => onChange({ ...filters, match: filters.match.filter((_, index) => index !== position) })}>Remove</Button>
    </div>)}
    <Button type="button" variant="outline" onClick={() => onChange({ ...filters, match: [...filters.match, blankMatch] })}>Add value match</Button>
    {error && <p className="text-xs text-destructive">{error}</p>}
  </fieldset>;
}
