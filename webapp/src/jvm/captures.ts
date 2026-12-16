import type { CaptureResult, RunTraces, StartRequest } from "../traces/api";

export interface MethodTarget { class: string; method: string; loader: string }
/** One predicate on a root call's rendered argument (by index) or return value, optionally inside it by a dotted path. */
export interface ValueMatch { on: "arg" | "return"; index: number; path: string; op: "equals" | "contains" | "regex"; value: string }
export interface ProbeOptions { args: boolean; return: boolean; exception: boolean; calls: boolean; platform: boolean; events: number; expand: number; chars: number; gc: boolean; alloc: boolean; minCost: string; exceptionsOnly: boolean; match: ValueMatch[] }
export const defaultProbeOptions: ProbeOptions = { args: true, return: true, exception: true, calls: false, platform: false, events: 1000, expand: 3, chars: 16384, gc: false, alloc: false, minCost: "", exceptionsOnly: false, match: [] };

const goDuration = /^(\d+(\.\d+)?(ns|us|µs|ms|s|m|h))+$/;

/** Why the root-call filters cannot be sent as they are, or undefined when they can. */
export function filterError(options: ProbeOptions): string | undefined {
  if (options.minCost.trim() && !goDuration.test(options.minCost.trim())) return `Minimum cost must be a duration such as 250ms or 1m30s, got "${options.minCost}"`;
  for (const [position, match] of options.match.entries()) {
    const row = `Match ${position + 1}`;
    if (match.on === "arg" && !options.args) return `${row} tests an argument, so record arguments`;
    if (match.on === "return" && !options.return) return `${row} tests the return value, so record return values`;
    if (match.on === "arg" && (!Number.isInteger(match.index) || match.index < 0)) return `${row} needs a non-negative argument index`;
  }
  return undefined;
}

function nativeFilters({ minCost, exceptionsOnly, match }: Pick<ProbeOptions, "minCost" | "exceptionsOnly" | "match">) {
  return {
    ...(minCost.trim() ? { minCost: minCost.trim() } : {}),
    ...(exceptionsOnly ? { exceptionsOnly } : {}),
    ...(match.length ? { match: match.map(({ path, index, ...row }) => ({ ...row, index: row.on === "arg" ? index : 0, ...(path.trim() ? { path: path.trim() } : {}) })) } : {}),
  };
}
export interface Recording { run: RunTraces; capture: CaptureResult }

const TARGET = /^([^|]*)\|([^#]*)#(.*)$/;
const blankTarget = (row: MethodTarget) => !row.class && !row.method && !row.loader;

export function readMethodTargets(search: string): MethodTarget[] {
  const params = new URLSearchParams(search);
  const rows = params.getAll("target").map(value => {
    const match = TARGET.exec(value);
    if (!match) throw new Error(`Invalid method target: ${value}`);
    return { loader: match[1]!, class: match[2]!, method: match[3]! };
  });
  if (rows.length) return rows;
  return [{ class: params.get("class") ?? "", loader: params.get("loader") ?? "", method: params.get("method") ?? "" }];
}

/** The search with its method parameters replaced by `targets`; targets with nothing in them are not written. */
export function writeMethodTargets(search: string, targets: MethodTarget[]): string {
  const params = new URLSearchParams(search);
  for (const key of ["target", "class", "method", "loader"]) params.delete(key);
  for (const row of targets.filter(row => !blankTarget(row))) params.append("target", `${row.loader}|${row.class}#${row.method}`);
  return params.toString();
}

export function methodCaptureRequest({ agent, targets, options, duration, allowed }: { agent: string; targets: MethodTarget[]; options: ProbeOptions; duration: string; allowed: boolean }): StartRequest {
  if (!agent || !allowed) throw new Error("Allow instrumentation before starting a capture");
  if (!duration.trim()) throw new Error("A capture duration is required");
  if (!targets.length || targets.length > 8 || targets.some(row => !row.class.trim() || !row.method.trim() || row.loader.startsWith("~"))) throw new Error("Choose one to eight complete methods with concrete class loaders");
  const invalid = filterError(options);
  if (invalid) throw new Error(invalid);
  const { chars, minCost, exceptionsOnly, match, ...native } = options;
  return { duration, traces: { jvm_trace: { enabled: true, target: { seam: "agent", agent, allowMutation: allowed }, targets: targets.map(row => ({ class: row.class.trim(), method: row.method.trim(), ...(row.loader ? { loader: row.loader } : {}) })), ...native, "arg-chars": chars, ...nativeFilters({ minCost, exceptionsOnly, match }) } } };
}

export function agentRecordings(runs: RunTraces[], agent: string, kind: string): Recording[] {
  return runs.flatMap(run => (run.captures ?? []).filter(capture => capture.kind === kind && (capture.target?.agent === agent || (capture.target?.seam === "agent" && capture.target.pid !== undefined && String(capture.target.pid) === agent))).map(capture => ({ run, capture })));
}

export const recentKey = (agent: string) => `telltale.jvm.${agent}.recent-targets`;
export const deadlineKey = (agent: string, kind: string) => `telltale.jvm.${agent}.${kind}.capture-deadlines`;
const REMEMBERED = 50;

/** Something this browser remembers, which cannot be read back. `key` is what to forget to start over. */
export class StoredStateError extends Error {
  constructor(readonly key: string, readonly what: string, cause: unknown) {
    super(`${what} (kept in this browser as ${key}) cannot be read: ${cause instanceof Error ? cause.message : String(cause)}`);
  }
}

export const forgetStored = (key: string) => localStorage.removeItem(key);

function readStored<T>(key: string, what: string, empty: T, valid: (value: unknown) => value is T): T {
  const raw = localStorage.getItem(key);
  if (raw === null) return empty;
  let value: unknown;
  try { value = JSON.parse(raw); } catch (cause) { throw new StoredStateError(key, what, cause); }
  if (!valid(value)) throw new StoredStateError(key, what, new Error("it does not have the expected shape"));
  return value;
}

const isRecentList = (value: unknown): value is string[] => Array.isArray(value) && value.every(entry => typeof entry === "string" && TARGET.test(entry));
const isDeadlines = (value: unknown): value is Record<string, number> => !!value && typeof value === "object" && !Array.isArray(value) && Object.values(value).every(entry => typeof entry === "number");

/** The methods this browser last instrumented on `agent`, as `loader|class#method`, newest first. */
export function recentTargets(agent: string): string[] {
  return readStored(recentKey(agent), "The recently instrumented methods", [], isRecentList);
}

export function rememberTargets(agent: string, targets: MethodTarget[]) {
  const added = targets.map(row => `${row.loader}|${row.class}#${row.method}`);
  localStorage.setItem(recentKey(agent), JSON.stringify([...new Set([...added, ...recentTargets(agent)])].slice(0, 25)));
}

const GO_DURATION_UNITS_MS = { ns: 1e-6, us: 1e-3, "µs": 1e-3, ms: 1, s: 1000, m: 60_000, h: 3_600_000 } as const;

/** The milliseconds of a Go duration such as `5m` or `1m30s`. */
export function goDurationMs(duration: string): number {
  const text = duration.trim();
  if (!goDuration.test(text)) throw new Error(`Invalid duration "${duration}"; use a Go duration such as 30s or 5m`);
  return [...text.matchAll(/(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)/g)].reduce((total, [, amount, unit]) => total + Number(amount) * GO_DURATION_UNITS_MS[unit as keyof typeof GO_DURATION_UNITS_MS], 0);
}

function deadlines(agent: string, kind: string): Record<string, number> {
  return readStored(deadlineKey(agent, kind), "The capture deadlines", {}, isDeadlines);
}

/** The run API does not report when a capture will end, so the browser that started it keeps the deadline it asked for. */
export function rememberDeadline({ agent, kind, runId, startedAt, duration }: { agent: string; kind: string; runId: string; startedAt: string | undefined; duration: string }) {
  const kept = Object.entries(deadlines(agent, kind)).slice(-(REMEMBERED - 1));
  const start = startedAt ? Date.parse(startedAt) : Date.now();
  localStorage.setItem(deadlineKey(agent, kind), JSON.stringify(Object.fromEntries([...kept, [runId, start + goDurationMs(duration)]])));
}

/** When this browser asked `runId` to end, as epoch milliseconds, or undefined when it did not start it. */
export function recordedDeadline(agent: string, kind: string, runId: string): number | undefined {
  return deadlines(agent, kind)[runId];
}

/** Forgets the deadline of every run that is not in `running`: a run that ended or was deleted has none to wait for. */
export function pruneDeadlines(agent: string, kind: string, running: ReadonlySet<string>) {
  const stored = deadlines(agent, kind);
  const kept = Object.entries(stored).filter(([runId]) => running.has(runId));
  if (kept.length !== Object.keys(stored).length) localStorage.setItem(deadlineKey(agent, kind), JSON.stringify(Object.fromEntries(kept)));
}
