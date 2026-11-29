import { useEffect, useState } from "react";
import { Button, FilterBar, type FilterBarFilter } from "@flanksource/clicky-ui/components";
import { Callout } from "@flanksource/clicky-ui/data";
import { sinceInstant } from "./rangeSince";
import type { RuleViewState } from "./useRules";

export type EventFilterOptions = { rules: string[]; groups: string[]; incidents: string[] };
const LIMITS = ["25", "100", "500", "1000"];

const optionsOf = (values: string[], selected: string) => [...new Set([...values, selected].filter(Boolean))].sort().map(value => ({ value }));

function lookup({ key, label, values, selected, allowCustomValue = false, onChange }: { key: string; label: string; values: string[]; selected: string; allowCustomValue?: boolean; onChange: (value: string) => void }): FilterBarFilter {
  return { key, kind: "lookup", label, value: selected, options: optionsOf(values, selected), onChange, placeholder: "Any", allowCustomValue };
}

type Props = { filters: RuleViewState; options: EventFilterOptions; timeZone?: string; onChange: (patch: Partial<RuleViewState>) => void; onClear: () => void };

export function EventsFilterBar({ filters, options, timeZone, onChange, onClear }: Props) {
  const [rangeError, setRangeError] = useState("");
  const criteria = JSON.stringify([filters.rule, filters.group, filters.incident, filters.since, filters.limit]);
  useEffect(() => { setRangeError(""); }, [criteria]);
  const applyStart = (from: string) => {
    try {
      const since = sinceInstant(from, new Date());
      setRangeError("");
      onChange({ since });
    } catch (error) {
      setRangeError(error instanceof Error ? error.message : String(error));
    }
  };
  const filterList: FilterBarFilter[] = [
    lookup({ key: "rule", label: "Rule", values: options.rules, selected: filters.rule, allowCustomValue: true, onChange: rule => onChange({ rule }) }),
    lookup({ key: "group", label: "Group", values: options.groups, selected: filters.group, allowCustomValue: true, onChange: group => onChange({ group }) }),
    lookup({ key: "incident", label: "Incident", values: options.incidents, selected: filters.incident, allowCustomValue: true, onChange: incident => onChange({ incident }) }),
    { key: "limit", kind: "enum", label: "Limit", required: true, value: filters.limit, options: [...new Set([...LIMITS, filters.limit])].map(value => ({ value })), onChange: limit => onChange({ limit }) },
  ];
  return <>
    <FilterBar
      overflowMode="wrap"
      filters={filterList}
      timeRange={{ from: filters.since, to: filters.since ? "now" : "", onApply: applyStart, startOnly: true, timeEnabled: true, presets: ["min", "hr", "day", "wk+"], emptyLabel: "Any time", ...(timeZone ? { timeZone } : {}) }}
      trailing={<Button variant="outline" size="sm" onClick={() => { setRangeError(""); onClear(); }}>Clear filters</Button>}
    />
    {rangeError && <Callout variant="warning" label="Time range not applied">{rangeError}</Callout>}
  </>;
}
