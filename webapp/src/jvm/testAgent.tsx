import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render } from "@testing-library/react";
import { RouterProvider, useBrowserRouter } from "@flanksource/clicky-ui/rpc";
import { vi } from "vitest";
import { APP_QUERY_DEFAULTS } from "../queryClient";
import { AppRoutes, matchRoute } from "../routes";
import { forgetInstrumentation } from "./api";

export interface AgentCall { operation: string; params: Record<string, unknown>; allowMutation: boolean }
export type AgentCalls = AgentCall[] & {
  /** Every call, by the agent id its URL named. */
  byAgent: Record<string, AgentCall[]>;
  /** Calls whose URL named an agent this stub does not serve, or arrived with a signal-less malformed path. */
  elsewhere: string[];
  /** The `signal` of every call's fetch, in order. */
  signals: Array<AbortSignal | undefined>;
};
type Reply = unknown | ((params: Record<string, unknown>) => unknown);

/** A reply is JSON, or a function of the params; a function may return a ready `Response` (an HTTP failure, say). */
function respond(reply: Reply, params: Record<string, unknown>): Response {
  const body = typeof reply === "function" ? reply(params) : reply;
  return body instanceof Response ? body : new Response(JSON.stringify(body));
}

/**
 * Stubs `fetch` as the given agents: `POST /api/agents/<encoded agent>/call` answers from `replies` by operation name
 * and records the request. A call to any other agent path answers 503 and is listed in `elsewhere`.
 */
export function agentStub(...agents: string[]) {
  return (replies: Record<string, Reply>, more: Record<string, unknown> = {}): AgentCalls => {
    forgetInstrumentation();
    const extra: Record<string, unknown> = { "/api/agents": [], ...more };
    const calls = Object.assign([] as AgentCall[], { byAgent: {} as Record<string, AgentCall[]>, elsewhere: [] as string[], signals: [] as Array<AbortSignal | undefined> });
    const paths = new Map(agents.map(agent => [`/api/agents/${encodeURIComponent(agent)}/call`, agent]));
    vi.stubGlobal("fetch", vi.fn(async (url: string, options?: RequestInit) => {
      if (url in extra) return respond(extra[url], {});
      if (!url.startsWith("/api/agents/") || !url.endsWith("/call")) return new Response(`no stub for ${url}`, { status: 503 });
      const agent = paths.get(url);
      if (!agent || !options?.body) { calls.elsewhere.push(url); return new Response(`no agent at ${url}`, { status: 503 }); }
      const call = JSON.parse(options.body as string) as AgentCall;
      calls.push(call);
      (calls.byAgent[agent] ??= []).push(call);
      calls.signals.push(options.signal ?? undefined);
      if (!(call.operation in replies)) return new Response(`no stub for ${call.operation}`, { status: 503 });
      return respond(replies[call.operation], call.params);
    }));
    return calls;
  };
}

/** The app's own routes with their failure boundary, so what the tests see is what a user gets, including what a tab switch remounts. */
function Routed() {
  const router = useBrowserRouter();
  return <RouterProvider adapter={router}><AppRoutes /></RouterProvider>;
}

/** The app's query defaults, retry rule included, except that a retry is not waited for. */
const TEST_QUERY_DEFAULTS = { queries: { ...APP_QUERY_DEFAULTS.queries, retryDelay: 0 }, mutations: { retry: false } };

/** The JVM page at `path`, routed through the application's `AppRoutes`. */
export function renderJvmAt(path: string) {
  if (matchRoute(path.split("?")[0]!).page !== "jvm") throw new Error(`Not a JVM route: ${path}`);
  window.history.replaceState(null, "", path);
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  return render(<QueryClientProvider client={new QueryClient({ defaultOptions: TEST_QUERY_DEFAULTS })}><Routed /></QueryClientProvider>);
}

export const mutations = (calls: AgentCall[]) => calls.filter(call => call.allowMutation);
