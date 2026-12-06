import type { ProcessNodeRow, ProcessSampleRow, TopMetric } from "@flanksource/clicky-ui/data";
import { subscribeJSON, type EventSourceFactory } from "@flanksource/clicky-ui/hooks";
import { BASE_PATH, withBase } from "../base";

// The server lists, starts and stops runs at /api/traces (telltale.Handler),
// and serves each one's trace routes under its mount, /api/traces/<run id>
// (traceserve.Handler), both under the base a host mounts the viewer at.

/** The traces API under base. */
export function tracesEndpoint(base: string = BASE_PATH): string {
  return withBase("/api/traces", base);
}

export const TRACES_ENDPOINT = tracesEndpoint();

/** The mount of run's trace routes under the traces API at endpoint. */
export function runMount(run: string, endpoint: string = TRACES_ENDPOINT): string {
  return `${endpoint}/${encodeURIComponent(run)}`;
}

/** A window of a trace stream: the records after afterSeq through toSeq (0 = unbounded) of kind's stream. */
export interface TraceRef {
  kind: string;
  stream: string;
  afterSeq?: number;
  toSeq?: number;
}

/** The streams of a run's process capture. */
export interface ProcessTraceRefs {
  tree: TraceRef;
  samples: TraceRef;
  facets: TraceRef;
  stacks: TraceRef;
  goprof?: TraceRef;
}

/** One armed capture of a run, with its kind's summary of the stream once the run finished. */
export interface CaptureResult {
  kind: string;
  ref: TraceRef;
  summary?: Record<string, unknown>;
  target?: TraceTarget;
}

/** The files a run's command output was recorded to, by name within the run's directory (telltale.OutputRefs). */
export interface OutputRefs {
  stdout: string;
  stderr: string;
}

/** The trace definition a run was started from, as it was then (telltale.DefinitionRef). */
export interface DefinitionRef {
  name: string;
  resourceVersion?: string;
  spec: unknown;
}

export type RunStatus = "running" | "succeeded" | "failed" | "unfinished" | "standing";

/** One run as the browser reaches it (telltale.MountedRun). */
export interface RunTraces {
  runId: string;
  mount: string;
  dir: string;
  status: RunStatus;
  command?: string[];
  /** The process an attached run traced, in place of a command. */
  pid?: number;
  startedAt?: string;
  endedAt?: string;
  exitCode?: number;
  captures?: CaptureResult[];
  process?: ProcessTraceRefs;
  output?: OutputRefs;
  definition?: DefinitionRef;
  /** Set while the run is running, with the sessions a checkpoint names. */
  live?: { sessions: { tree: string; samples: string; stacks: string } };
  /** Why an unfinished run has nothing to read. */
  unavailable?: string;
  /** The checkpoints that failed, which fail the run. */
  checkpointErrors?: string[];
  /** Why a failed run could not end cleanly, such as a capture that failed to stop. */
  error?: string;
  /** A standing store served as a pseudo-run, such as the OTLP receiver: continuous, never stopped from here. */
  standing?: boolean;
}

/** Which runs a listing returns; empty fields keep every run. */
export interface RunFilter {
  q?: string;
  status?: RunStatus | "";
  kind?: string;
  limit?: number;
}

/** A field of a start request the server refused, at its JSON pointer ("" for the request as a whole). */
export interface StartFieldError {
  instancePath: string;
  message: string;
}

/** A start request the server refused field by field (HTTP 400). */
export class StartRunError extends Error {
  constructor(readonly errors: StartFieldError[]) {
    super(errors.map(error => (error.instancePath ? `${error.instancePath}: ` : "") + error.message).join("; "));
  }
}

/** The start form's JSON schema and the values it starts from (telltale.StartForm). */
export interface StartForm {
  schema: Record<string, unknown>;
  defaults: Record<string, unknown>;
}

/** Where a capture is armed. */
export interface TraceTarget {
  seam?: "self" | "agent" | "process" | "proxy" | "host" | "connection";
  pid?: number;
  agent?: string;
  selector?: Record<string, string>;
  wait?: boolean;
  allowMutation?: boolean;
}

/** What the run-wide process tree reads of each process (traces.TreeOptions). */
export interface TreeOptions {
  facets?: boolean;
  environment?: { keys?: string[]; prefixes?: string[] };
}

/** The execution fields of a run: what a saved definition leaves to each run of it. */
export interface RunExecution {
  pid?: number;
  duration?: string;
  every?: string;
  command?: string;
}

/** One capture of a kind in a start request: whether it is armed, where, and the kind's params. */
export interface TraceEntry {
  enabled?: boolean;
  target?: TraceTarget;
  [param: string]: unknown;
}

export interface StartRequest extends RunExecution, Record<string, unknown> {
  /** A saved trace definition to run, in place of inline traces. */
  definition?: string;
  tree?: TreeOptions;
  /** Per kind, one capture, or a list when the kind is armed more than once. */
  traces?: Record<string, TraceEntry | TraceEntry[]>;
}

export interface TracesStatus {
  runs: RunTraces[];
}

export type ProcessTraceNode = ProcessNodeRow;
export type ProcessSample = ProcessSampleRow;
export type TraceRecord = Record<string, unknown>;

export interface TraceExportFormat {
  name: string;
  ext: string;
  mime: string;
}

export interface TraceKindInfo {
  top?: { identity?: string[]; perSource?: boolean; metrics?: TopMetric[]; relation?: { column:string; target:string; label:string } };
  name: string;
  title: string;
  exportFormats: TraceExportFormat[];
}

// TraceStreamNotFound is a window whose stream has committed no record yet
// (or does not exist): the export answers 404.
export class TraceStreamNotFound extends Error {}

/** A refused request, carrying the HTTP status that refused it. */
export class HttpError extends Error {
  constructor(message: string, readonly status: number) { super(message); }
}

export async function failure(res: Response, what: string): Promise<HttpError> {
  const text = (await res.text()).trim();
  return new HttpError(`${what} failed (${res.status})${text ? `: ${text}` : ""}`, res.status);
}

const TRANSIENT_CLIENT_STATUSES: readonly number[] = [
  408, // the server gave up waiting for the request: sending it again can succeed
  429, // the server asks for the request again later
];
const MAX_RETRIES = 3;

/**
 * react-query `retry`, saying what is transient: a network failure (`fetch` rejects with a TypeError), an HTTP 5xx, 408 or 429.
 * Everything else is deterministic and fails the same way again, so it is not retried: any other 4xx, a validation error,
 * an abort, and the client's own refusals such as `InstrumentationNotAttachedError`.
 * A TypeError thrown by a bug is retried like a network failure, then surfaces after the last attempt.
 */
export function retryTransient(failureCount: number, error: Error): boolean {
  if (failureCount >= MAX_RETRIES) return false;
  if (error instanceof HttpError) return error.status >= 500 || TRANSIENT_CLIENT_STATUSES.includes(error.status);
  return error instanceof TypeError;
}

/** The run stores the server serves, newest first. */
export async function fetchTraceRuns(filter: RunFilter = {}): Promise<TracesStatus> {
  const query = runFilterQuery(filter);
  const res = await fetch(query ? `${TRACES_ENDPOINT}?${query}` : TRACES_ENDPOINT, { headers: { Accept: "application/json" } });
  if (!res.ok) throw await failure(res, "list trace runs");
  return res.json() as Promise<TracesStatus>;
}

/** The query string of filter's non-empty fields. */
export function runFilterQuery(filter: RunFilter): string {
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(filter)) if (value !== undefined && value !== "") params.set(key, String(value));
  return params.toString();
}

/** The start form: its schema and the values it starts from. */
export async function fetchStartForm(): Promise<StartForm> {
  const res = await fetch(`${TRACES_ENDPOINT}/start`, { headers: { Accept: "application/json" } });
  if (!res.ok) throw await failure(res, "load the start form");
  return res.json() as Promise<StartForm>;
}

/** Starts the run value (a StartRequest) describes; a refused request throws StartRunError. */
export async function startRun(value: StartRequest): Promise<RunTraces> {
  const res = await fetch(TRACES_ENDPOINT, {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json" },
    body: JSON.stringify(value),
  });
  if (res.status === 400) throw new StartRunError((await res.json() as { errors: StartFieldError[] }).errors);
  if (!res.ok) throw await failure(res, "start run");
  return res.json() as Promise<RunTraces>;
}

/** Stops a running run; it still records how it ended. */
export async function stopRun(run: RunTraces): Promise<void> {
  const res = await fetch(run.mount, { method: "DELETE" });
  if (!res.ok) throw await failure(res, "stop run");
}

function windowQuery(ref: TraceRef, extra: Record<string, string> = {}): string {
  const params = new URLSearchParams({ stream: ref.stream });
  if (ref.afterSeq) params.set("afterSeq", String(ref.afterSeq));
  if (ref.toSeq) params.set("toSeq", String(ref.toSeq));
  for (const [key, value] of Object.entries(extra)) params.set(key, value);
  return params.toString();
}

/** The download of ref's window in one of its kind's export formats. */
export function traceExportUrl(mount: string, ref: TraceRef, format: string): string {
  return `${mount}/api/v1/traces/${encodeURIComponent(ref.kind)}/export?${windowQuery(ref, { format })}`;
}

export function traceRecordsUrl(mount: string, ref: TraceRef, params: Record<string, string> = {}): string {
  return `${mount}/traces/${encodeURIComponent(ref.kind)}/records?${windowQuery(ref, params)}`;
}

interface FollowOptions {
  mount: string;
  ref: TraceRef;
  open?: EventSourceFactory;
  onRow: (row: TraceRecord) => void;
  onError: (error: Error) => void;
  onOpen: () => void;
  onEnd: () => void;
}

/** Native EventSource reconnects with Last-Event-ID; end closes a sealed capture. */
export function followTraceRecords({ mount, ref, open = url => new EventSource(url), onRow, onError, onOpen, onEnd }: FollowOptions): () => void {
  let last = ref.afterSeq ?? 0;
  return subscribeJSON<unknown>(open, traceRecordsUrl(mount, ref, { follow: "1" }), {
    onData: (row, id) => {
      if (!row || typeof row !== "object" || !("seq" in row) || typeof row.seq !== "number" || !Number.isSafeInteger(row.seq) || row.seq <= 0) {
        throw new Error(`follow ${ref.kind}: row has no valid seq`);
      }
      if (id !== String(row.seq)) throw new Error(`follow ${ref.kind}: event id does not match row seq`);
      if (row.seq <= last) return;
      onRow(row as TraceRecord);
      last = row.seq;
    },
    onOpen,
    onEnd,
    onError: error => onError(new Error(`follow ${ref.kind}: ${error.message}`)),
  });
}

/** Parses an NDJSON body: one record per non-empty line. */
export function parseNdjson(body: string): TraceRecord[] {
  return body.split("\n").filter(line => line.trim() !== "").map(line => JSON.parse(line) as TraceRecord);
}

/** The records of ref's window as its stream holds them: the NDJSON export. */
export async function fetchTraceRecords(mount: string, ref: TraceRef, signal?: AbortSignal): Promise<TraceRecord[]> {
  const res = await fetch(traceExportUrl(mount, ref, "ndjson"), signal ? { signal } : undefined);
  if (res.status === 404) throw new TraceStreamNotFound(`${ref.kind} stream ${ref.stream} has no records`);
  if (!res.ok) throw await failure(res, `export ${ref.kind} window`);
  return parseNdjson(await res.text());
}

/** The highest seq ref's stream has committed; 0 when it has none. */
export async function fetchLatestSeq(mount: string, ref: TraceRef, signal?: AbortSignal): Promise<number> {
  const query = new URLSearchParams({ stream: ref.stream });
  const res = await fetch(`${mount}/api/v1/traces/${encodeURIComponent(ref.kind)}/seq?${query}`, { headers: { Accept: "application/json" }, ...(signal ? { signal } : {}) });
  if (!res.ok) throw await failure(res, `read ${ref.kind} stream`);
  const body = await res.json() as { seq: number };
  return body.seq;
}

/** The trace kinds the store serves, with the formats each exports in. */
export async function fetchTraceKinds(mount: string): Promise<TraceKindInfo[]> {
  const res = await fetch(`${mount}/api/v1/traces/kinds`, { headers: { Accept: "application/json" } });
  if (!res.ok) throw await failure(res, "list trace kinds");
  return res.json() as Promise<TraceKindInfo[]>;
}

export interface CheckpointRequest {
  mount: string;
  session: string;
  /**
   * The kind's checkpoint params: `{key, transport, reason}` takes a stack dump
   * of one process on a `stacks` session, `{key}` forces a full facet reading
   * of one process on a `process_samples` session.
   */
  params: Record<string, string>;
}

/** Has the running session take a reading now, as its kind's checkpoint params describe it. */
export async function checkpointSession({ mount, session, params }: CheckpointRequest): Promise<void> {
  const res = await fetch(`${mount}/api/v1/sessions/${encodeURIComponent(session)}/checkpoint`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(params),
  });
  if (!res.ok) throw await failure(res, "checkpoint");
}
