import type { JsonSchemaObject } from "@flanksource/clicky-ui/components";
import { failure } from "../traces/api";

export interface Operation {
  name: string;
  title: string;
  description: string;
  paramsSchema: JsonSchemaObject;
  resultSchema: JsonSchemaObject;
  mutates: boolean;
  extension?: string;
}

export async function catalog(agent: string): Promise<Operation[]> {
  const response = await fetch(`/api/agents/${encodeURIComponent(agent)}/catalog`);
  if (!response.ok) throw await failure(response, "Load JVM operations");
  return response.json() as Promise<Operation[]>;
}

export interface CallOptions { allowMutation?: boolean; signal?: AbortSignal | undefined }

/**
 * Operations whose Java handler calls `InstrumentationService.instrumentation()`, which ATTACHES the instrumentation
 * agent to a JVM that has none: it launches a helper JDK process that loads the agent into the running JVM, whatever
 * the operation's scope says (most are `READ`). Verified against `Diagnostics.java` (`index()`, `loader(p)`, the
 * `jvm.telemetry` and `jvm.classes.patches` registrations) and `ClassOperations.java` (`index()`, `liveBytecode`).
 * `jvm.probes.*` are not listed: they only load the agent class and fail when it is absent.
 * A value says when the operation attaches: always, or only when it is given a `loader`.
 *
 * THIS PROTECTION IS CLIENT-SIDE ONLY, and covers only operations sent through `call()` below (so the shared client, the
 * generic Operations form and the compile preview). The server does not enforce it and does not treat attaching as a mutation.
 * It does not cover: a capture run started through the trace API, the CLI or the arm wizard (the Java agent's observer captures
 * `http`, `http_top`, `sql`, `sql_top`, `jms`, `jms_top` and `spans` call `InstrumentationService.instrumentation()` in
 * `ObserverCapture.java` before the mutation check in `Diagnostics.capture`, so arming one attaches the agent with no prompt), nor any
 * other client of `POST /api/agents/:agent/call`. `attachInstrumentation` is the one deliberate attach made from this UI's `call()` path.
  */
const ATTACHING_OPERATIONS: Record<string, (params: Record<string, unknown>) => boolean> = {
  "jvm.loaders": () => true,
  "jvm.classes": () => true,
  "jvm.classes.source": () => true,
  "jvm.classes.bytecode": () => true,
  "jvm.classes.compile": () => true,
  "jvm.classes.patch": () => true,
  "jvm.classes.instrument": () => true,
  "jvm.classes.restore": () => true,
  "jvm.classes.lease": () => true,
  "jvm.classes.patches": () => true,
  "jvm.telemetry": () => true,
  "jvm.groovy.eval": params => params.loader !== undefined,
  "jvm.ognl.eval": params => params.loader !== undefined,
};

/** Whether sending `operation` with `params` would attach the instrumentation agent to the JVM. */
export const attachesInstrumentation = (operation: string, params: Record<string, unknown>) => ATTACHING_OPERATIONS[operation]?.(params) === true;

export class InstrumentationNotAttachedError extends Error {
  constructor(readonly operation: string) {
    super(`${operation} needs instrumentation, and instrumentation is not attached to this JVM: sending it would attach the agent. Attach instrumentation first.`);
  }
}

/** What `jvm.status` last said about each agent's instrumentation; unknown until a status read. */
const instrumentation = new Map<string, boolean>();

/** Forgets every agent's recorded instrumentation (tests start each stubbed agent from "unknown"). */
export const forgetInstrumentation = () => instrumentation.clear();

async function send(agent: string, operation: string, params: Record<string, unknown>, { allowMutation = false, signal }: CallOptions): Promise<unknown> {
  const response = await fetch(`/api/agents/${encodeURIComponent(agent)}/call`, {
    method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ operation, params, allowMutation }), ...(signal ? { signal } : {}),
  });
  if (!response.ok) throw await failure(response, operation);
  return response.json() as Promise<unknown>;
}

/**
 * One operation on an agent. It refuses (InstrumentationNotAttachedError) an operation that would attach instrumentation
 * while the agent's last `jvm.status` said `instrumentation: false`; only `attachInstrumentation` may do that.
 */
export async function call(agent: string, operation: string, params: Record<string, unknown>, options: CallOptions = {}): Promise<unknown> {
  if (instrumentation.get(agent) === false && attachesInstrumentation(operation, params)) throw new InstrumentationNotAttachedError(operation);
  const result = await send(agent, operation, params, options);
  if (operation === "jvm.status" && result && typeof result === "object" && "instrumentation" in result && typeof result.instrumentation === "boolean") instrumentation.set(agent, result.instrumentation);
  return result;
}

/**
 * The one deliberate way to attach the instrumentation agent: reading the class loaders is the lightest operation whose
 * handler attaches. It changes the JVM, so it is sent as a mutation; the caller must have the operator's consent.
 */
export async function attachInstrumentation(agent: string): Promise<void> {
  await send(agent, "jvm.loaders", {}, { allowMutation: true });
  instrumentation.set(agent, true);
}

export function selectedParameters(search: string): Record<string, string> {
  const params = new URLSearchParams(search);
  return Object.fromEntries(["class", "method", "loader", "objectName", "query", "pattern", "key"].flatMap(key => params.has(key) ? [[key, params.get(key)!]] : []));
}

export function persistParameters(value: Record<string, unknown>) {
  const params = new URLSearchParams(window.location.search);
  for (const key of ["class", "method", "loader", "objectName", "query", "pattern", "key"]) {
    if (typeof value[key] === "string" && value[key]) params.set(key, value[key]); else params.delete(key);
  }
  persistSearch(params.toString());
}

function persistSearch(search: string) {
  window.history.replaceState(null, "", `${window.location.pathname}${search ? `?${search}` : ""}`);
  window.dispatchEvent(new PopStateEvent("popstate"));
}

export function captureParameters(kind: string | undefined, selection: Record<string, string>): Record<string, unknown> {
  if (kind === "jvm_trace" && selection.class) return { targets: [{ class: selection.class, method: selection.method ?? "*", ...(selection.loader ? { loader: selection.loader } : {}) }] };
  if (kind === "jvm_redefine") return Object.fromEntries(Object.entries(selection).filter(([key]) => ["class", "method", "loader"].includes(key)));
  if (kind === "jvm_ognl" && selection.loader) return { loader: selection.loader };
  if (kind === "jvm_notifications" && selection.objectName) return { mbean: selection.objectName };
  return {};
}

export async function extensionFile(file: File): Promise<string> {
  if (file.size > 16 * 1024 * 1024) throw new Error("Extension exceeds 16 MiB");
  const bytes = new Uint8Array(await file.arrayBuffer());
  let text = "";
  for (let start = 0; start < bytes.length; start += 8192) text += String.fromCharCode(...bytes.subarray(start, start + 8192));
  return btoa(text);
}
