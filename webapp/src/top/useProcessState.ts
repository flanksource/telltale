import { useHistoryRoute } from "@flanksource/clicky-ui/hooks";
import type { SortDir } from "./groups";
import { PROCESS_SORT_KEYS, type ProcessSortKey } from "./processes";

/** The process page's state, which lives in the URL: the filter, the sort and the process whose facets show beside the table. */
export interface ProcessState {
  q: string;
  sort: ProcessSortKey;
  dir: SortDir;
  /** The chosen process by its key (pid@start, or the bare pid where its start is unknown), so a pid another process reuses is not mistaken for it; none means the page's own. */
  key?: string | undefined;
}

const DEFAULT_PROCESS_STATE: ProcessState = { q: "", sort: "cpu", dir: "desc" };

// Prefixed so they stay clear of every other page's parameters.
const PARAMS = ["procQ", "procSort", "procDir", "procKey"];

const PROCESS_KEY = /^[1-9]\d*(@\d+)?$/;

/** The value of a parameter that names one of a fixed set; a name outside it is a bad URL and fails loudly. */
function oneOf<T extends string>(params: URLSearchParams, name: string, allowed: readonly T[], fallback: T): T {
  const value = params.get(name);
  if (value === null || value === "") return fallback;
  if (!(allowed as readonly string[]).includes(value)) throw new Error(`Unknown ${name} "${value}": expected one of ${allowed.join(", ")}`);
  return value as T;
}

function parseProcessRoute(_pathname: string, search: string): ProcessState {
  const params = new URLSearchParams(search);
  const key = params.get("procKey");
  if (key !== null && key !== "" && !PROCESS_KEY.test(key)) throw new Error(`Invalid procKey "${key}": expected <pid>@<start>, or a pid`);
  return {
    q: params.get("procQ") ?? "",
    sort: oneOf<ProcessSortKey>(params, "procSort", PROCESS_SORT_KEYS, DEFAULT_PROCESS_STATE.sort),
    dir: oneOf<SortDir>(params, "procDir", ["asc", "desc"], DEFAULT_PROCESS_STATE.dir),
    ...(key ? { key } : {}),
  };
}

/** The URL a state is written to: the location as it is now, with this state's parameters replaced. */
function buildProcessRoute(state: ProcessState): string {
  const { pathname, search: current, hash } = window.location;
  const params = new URLSearchParams(current);
  for (const name of PARAMS) params.delete(name);
  const entries: Array<[string, string | false | undefined]> = [
    ["procQ", state.q],
    ["procSort", state.sort !== DEFAULT_PROCESS_STATE.sort && state.sort],
    ["procDir", state.dir !== DEFAULT_PROCESS_STATE.dir && state.dir],
    ["procKey", state.key],
  ];
  for (const [name, value] of entries) if (value) params.set(name, value);
  const search = params.toString();
  return `${pathname}${search ? `?${search}` : ""}${hash}`;
}

export function useProcessState(): [ProcessState, (next: Partial<ProcessState>) => void] {
  const [state, navigate] = useHistoryRoute({ parse: parseProcessRoute, build: buildProcessRoute });
  return [state, next => navigate(next, { replace: true })];
}
