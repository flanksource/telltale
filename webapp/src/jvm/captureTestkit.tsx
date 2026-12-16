import { vi } from "vitest";
import type { RunTraces } from "../traces/api";
import { agentStub, type AgentCalls } from "./testAgent";

export interface RouteRequest { url: string; method: string; body?: unknown }
export type CaptureStub = AgentCalls & { traces: RouteRequest[] };

type Reply = unknown | ((params: Record<string, unknown>) => unknown);

/** Answers requests whose URL starts with `prefix` from `handler`, and every other request from the fetch already stubbed. */
export function stubRoute(prefix: string, handler: (request: RouteRequest, options: RequestInit | undefined) => Response | Promise<Response>): RouteRequest[] {
  const requests: RouteRequest[] = [];
  const next = globalThis.fetch;
  vi.stubGlobal("fetch", vi.fn(async (url: string, options?: RequestInit) => {
    if (!url.startsWith(prefix)) return next(url, options);
    const request = { url, method: options?.method ?? "GET", ...(options?.body ? { body: JSON.parse(options.body as string) as unknown } : {}) };
    requests.push(request);
    return handler(request, options);
  }));
  return requests;
}

/** A recorded method capture of `agent`, as `/api/traces` lists it. */
export function recording(runId: string, agent: string, kind = "jvm_trace", status = "running", startedAt = new Date().toISOString()): RunTraces {
  return { runId, dir: runId, mount: `/api/traces/${runId}`, status: status as RunTraces["status"], startedAt, captures: [{ kind, target: { seam: "agent", agent }, ref: { kind, stream: `${runId}-stream` } }] };
}

/**
 * The agent stub of `agentStub`, plus the server's traces API: `GET /api/traces` lists `runs`, `POST` answers with
 * `started` and DELETE answers 204, or 500 for the run named `failStop`. Every traces request is recorded in `traces`.
 */
export function stubCaptureAgent(agent: string, replies: Record<string, Reply>, { runs = [], started, more = {}, failStop = "" }: { runs?: RunTraces[]; started?: RunTraces; more?: Record<string, unknown>; failStop?: string } = {}): CaptureStub {
  const calls = agentStub(agent)(replies, more);
  const traces = stubRoute("/api/traces", ({ url, method }) => {
    if (method === "DELETE") return failStop && url.endsWith(`/${failStop}`) ? new Response("stop refused", { status: 500 }) : new Response(null, { status: 204 });
    if (method === "POST") return new Response(JSON.stringify(started));
    if (url.includes("/records")) return new Response(JSON.stringify({ rows: [], nextCursor: "" }));
    return new Response(JSON.stringify({ runs }));
  });
  return Object.assign(calls, { traces });
}
