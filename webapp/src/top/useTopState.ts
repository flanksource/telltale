import { useHistoryRoute } from "@flanksource/clicky-ui/hooks";
import { GROUP_KINDS, SCOPES, type GroupKind, type Scope } from "./api";
import { DEFAULT_VIEW, SORT_KEYS, type GroupsView, type SortDir, type SortKey } from "./groups";
import { GROUPINGS, type GroupBy } from "./grouping";

export type TopTab = "live" | "recorded" | "rules" | "events";

/** The process groups panel's state, which lives in the URL: the tab, the view, the network choice and the selected recording. */
export interface TopState extends GroupsView {
  tab: TopTab;
  /** Read each process's network bytes (live only). */
  net: boolean;
  run?: string;
}

// The parameters are prefixed so they stay clear of the trace runs' own (q, status, kind, run).
const PARAMS = ["topTab", "topQ", "topKind", "topScope", "topOther", "topSort", "topDir", "topNet", "topRun", "topGroupBy"];

const TABS: readonly string[] = ["live", "recorded", "rules", "events"];

/** The value of a parameter that names one of a fixed set; a name outside it is a bad URL and fails loudly. */
function oneOf<T extends string>(params: URLSearchParams, name: string, allowed: readonly T[], fallback: T): T {
  const value = params.get(name);
  if (value === null || value === "") return fallback;
  if (!(allowed as readonly string[]).includes(value)) throw new Error(`Unknown ${name} "${value}": expected one of ${allowed.join(", ")}`);
  return value as T;
}

function parseTopRoute(_pathname: string, search: string): TopState {
  const params = new URLSearchParams(search);
  const run = params.get("topRun");
  return {
    groupBy: oneOf<GroupBy>(params, "topGroupBy", GROUPINGS, "tree"),
    tab: oneOf(params, "topTab", TABS, "live") as TopTab,
    q: params.get("topQ") ?? "",
    kind: oneOf<GroupKind | "">(params, "topKind", GROUP_KINDS, ""),
    scope: oneOf<Scope | "">(params, "topScope", SCOPES, ""),
    showOther: params.get("topOther") === "1",
    sort: oneOf<SortKey>(params, "topSort", SORT_KEYS, DEFAULT_VIEW.sort),
    dir: oneOf<SortDir>(params, "topDir", ["asc", "desc"], DEFAULT_VIEW.dir),
    net: params.get("topNet") === "1",
    ...(run ? { run } : {}),
  };
}

/** The URL parameters of the choices that differ from the defaults. */
function topParams(state: TopState): Array<[string, string]> {
  const entries: Array<[string, string | false]> = [
    ["topTab", state.tab !== "live" && state.tab],
    ["topQ", state.q],
    ["topKind", state.kind],
    ["topScope", state.scope],
    ["topOther", state.showOther && "1"],
    ["topSort", state.sort !== DEFAULT_VIEW.sort && state.sort],
    ["topDir", state.dir !== DEFAULT_VIEW.dir && state.dir],
    ["topNet", state.net && "1"],
    ["topRun", state.run ?? ""],
    ["topGroupBy", state.groupBy !== "tree" && state.groupBy],
  ];
  return entries.filter((entry): entry is [string, string] => !!entry[1]);
}

/**
 * The URL a state is written to: the location as it is now, so what other writers put there since this state was read
 * (the rules panels push their own parameters without a popstate) survives, with this state's parameters replaced.
 */
function buildTopRoute(state: TopState): string {
  const { pathname, search: current, hash } = window.location;
  const params = new URLSearchParams(current);
  for (const name of PARAMS) params.delete(name);
  for (const [name, value] of topParams(state)) params.set(name, value);
  const search = params.toString();
  return `${pathname}${search ? `?${search}` : ""}${hash}`;
}

export function useTopState(): [TopState, (next: Partial<TopState>) => void] {
  const [state, navigate] = useHistoryRoute({ parse: parseTopRoute, build: buildTopRoute });
  return [state, next => navigate(next, { replace: true })];
}
