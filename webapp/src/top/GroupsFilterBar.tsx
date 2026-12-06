import { FilterBar, type FilterBarFilter } from "@flanksource/clicky-ui/components";
import { GROUP_KINDS, SCOPES, type GroupKind, type Scope } from "./api";
import { GROUPINGS, GROUPING_LABELS, type GroupBy } from "./grouping";
import type { GroupsView } from "./groups";

function pick<T extends string>(allowed: readonly T[], value: string, name: string): T {
  if (!(allowed as readonly string[]).includes(value)) throw new Error(`${name} "${value}": expected one of ${allowed.join(", ")}`);
  return value as T;
}

const options = (values: readonly string[]) => values.map(value => ({ value, label: value }));

export interface GroupsFilterBarProps {
  view: GroupsView;
  onChange: (next: Partial<GroupsView>) => void;
  /** Filters of the page that hosts the bar, after the view's own. */
  extra?: FilterBarFilter[];
}

/** The text, grouping, kind, scope and "other processes" filters of a view; stays shown whatever the groups, so a filter that matches nothing can be undone. */
export function GroupsFilterBar({ view, onChange, extra = [] }: GroupsFilterBarProps) {
  const filters: FilterBarFilter[] = [
    {
      key: "groupBy", kind: "enum", label: "Group by", required: true, value: view.groupBy,
      options: GROUPINGS.map(by => ({ value: by, label: GROUPING_LABELS[by] })),
      onChange: value => onChange({ groupBy: pick<GroupBy>(GROUPINGS, value, "Group by") }),
    },
    {
      key: "kind", kind: "enum", label: "Kind", value: view.kind, options: options(GROUP_KINDS),
      onChange: value => onChange({ kind: value === "" ? "" : pick<GroupKind>(GROUP_KINDS, value, "Kind") }),
    },
    {
      key: "scope", kind: "enum", label: "Scope", value: view.scope, options: options(SCOPES),
      onChange: value => onChange({ scope: value === "" ? "" : pick<Scope>(SCOPES, value, "Scope") }),
    },
    { key: "showOther", kind: "boolean", label: "Show other processes", value: view.showOther, onChange: showOther => onChange({ showOther }) },
    ...extra,
  ];
  return (
    <FilterBar
      overflowMode="wrap"
      search={{ value: view.q, onChange: q => onChange({ q }), debounceMs: 0, ariaLabel: "Filter", placeholder: "Name, target, repo or command" }}
      filters={filters}
    />
  );
}
