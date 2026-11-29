import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { jvmKeys } from "@flanksource/clicky-ui/jvm";
import type { ReactNode } from "react";
import { afterEach, expect, it, vi } from "vitest";
import type { RunTraces, StartRequest } from "../traces/api";
import { deadlineKey, recentKey, recentTargets, recordedDeadline, rememberDeadline, StoredStateError } from "./captures";
import { useRecordings } from "./useRecordings";

afterEach(() => { vi.unstubAllGlobals(); localStorage.clear(); });

const STARTED_AT = "2026-11-26T10:00:00Z";
const started = (runId: string, kind = "jvm_trace"): RunTraces => ({ runId, mount: `/api/traces/${runId}`, dir: runId, status: "running", startedAt: STARTED_AT, captures: [{ kind, target: { seam: "agent", agent: "java/a" }, ref: { kind, stream: runId } }] });
const trace = (overrides: Partial<StartRequest> = {}): StartRequest => ({ duration: "30s", traces: { jvm_trace: { enabled: true, targets: [{ class: "example.Worker", method: "run", loader: "12ab" }] } }, ...overrides });

function setup({ kind = "jvm_trace", runs = [] as RunTraces[], failStop = "" } = {}) {
  const requests: Array<{ url: string; method: string }> = [];
  const listed = [...runs];
  vi.stubGlobal("fetch", vi.fn(async (url: string, options?: RequestInit) => {
    const method = options?.method ?? "GET";
    requests.push({ url, method });
    if (method === "DELETE") return failStop && url.endsWith(failStop) ? new Response("stop refused", { status: 500 }) : new Response(null, { status: 204 });
    if (method === "POST") listed.unshift(started("r2", kind));
    return new Response(JSON.stringify(method === "POST" ? listed[0] : { runs: listed }));
  }));
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
  return { requests, listed, queryClient, ...renderHook(() => useRecordings("java/a", kind), { wrapper }) };
}
const posts = (requests: Array<{ method: string }>) => requests.filter(request => request.method === "POST");

it("remembers the instrumented methods and when the capture was asked to end, once it starts", async () => {
  const { result } = setup();
  await waitFor(() => expect(result.current.query.isSuccess).toBe(true));
  act(() => result.current.start.mutate(trace()));
  await waitFor(() => expect(result.current.start.isSuccess).toBe(true));
  expect(recentTargets("java/a")).toEqual(["12ab|example.Worker#run"]);
  expect(recordedDeadline("java/a", "jvm_trace", "r2")).toBe(Date.parse(STARTED_AT) + 30_000);
  expect(result.current.bookkeeping).toBeUndefined();
});

it.each([
  ["a request without its method capture", { traces: {} }, "missing its jvm_trace capture"],
  ["a request without its targets", { traces: { jvm_trace: { enabled: true } } }, "missing its targets"],
  ["a target without its method", { traces: { jvm_trace: { enabled: true, targets: [{ class: "example.Worker" }] } } }, "Invalid method capture target"],
  ["a duration that is not a Go duration", { duration: "a while" }, 'Invalid duration "a while"'],
])("sends nothing for %s, so no capture is armed behind a reported failure", async (_, override, message) => {
  const { result, requests } = setup();
  await waitFor(() => expect(result.current.query.isSuccess).toBe(true));
  act(() => result.current.start.mutate(trace(override as Partial<StartRequest>)));
  await waitFor(() => expect(result.current.start.isError).toBe(true));
  expect(result.current.start.error?.message).toContain(message);
  expect(posts(requests)).toEqual([]);
});

it.each([
  ["recent methods", recentKey("java/a"), "{oops"],
  ["deadlines", deadlineKey("java/a", "jvm_trace"), '{"r1":"soon"}'],
])("keeps a started capture started when this browser cannot read its %s, and reports that on its own", async (_, key, corrupt) => {
  localStorage.setItem(key, corrupt);
  const { result, requests } = setup();
  await waitFor(() => expect(result.current.query.isSuccess).toBe(true));
  const onSuccess = vi.fn();
  act(() => result.current.start.mutate(trace(), { onSuccess }));
  await waitFor(() => expect(result.current.start.isSuccess).toBe(true));
  expect(posts(requests)).toHaveLength(1);
  expect(onSuccess).toHaveBeenCalledWith(expect.objectContaining({ runId: "r2" }), expect.anything(), undefined, expect.anything());
  expect(result.current.recordings.map(row => row.run.runId)).toEqual(["r2"]);
  expect(result.current.start.error).toBeNull();
  expect(result.current.bookkeeping).toBeInstanceOf(StoredStateError);
  expect((result.current.bookkeeping as StoredStateError).key).toBe(key);
  act(() => result.current.forgetBookkeeping());
  expect(result.current.bookkeeping).toBeUndefined();
});

it("refreshes the status and class-source queries of this agent only, when a recording stops", async () => {
  const { result, queryClient } = setup();
  const mine = jvmKeys("java/a");
  const theirs = jvmKeys("java/b");
  const seeded = [mine.status, mine.classSource("x.Y", "app"), theirs.status];
  for (const key of seeded) queryClient.setQueryData(key, []);
  await waitFor(() => expect(result.current.query.isSuccess).toBe(true));
  act(() => result.current.stop.mutate({ runId: "r1", mount: "/api/traces/r1" } as RunTraces));
  await waitFor(() => expect(result.current.stop.isSuccess).toBe(true));
  expect(seeded.map(key => queryClient.getQueryState(key)?.isInvalidated)).toEqual([true, true, false]);
});

it("refreshes the status of this agent when the list shows a running capture has ended by itself, and not before", async () => {
  const mine = jvmKeys("java/a");
  const { result, queryClient, listed } = setup({ runs: [started("live")] });
  await waitFor(() => expect(result.current.query.isSuccess).toBe(true));
  queryClient.setQueryData(mine.status, { instrumentation: true });
  await act(async () => { await result.current.query.refetch(); });
  expect(queryClient.getQueryState(mine.status)?.isInvalidated).toBe(false);
  listed[0] = { ...listed[0]!, status: "succeeded" };
  await act(async () => { await result.current.query.refetch(); });
  await waitFor(() => expect(queryClient.getQueryState(mine.status)?.isInvalidated).toBe(true));
});

it("says which run a failed stop was for", async () => {
  const { result } = setup({ failStop: "/api/traces/a" });
  await waitFor(() => expect(result.current.query.isSuccess).toBe(true));
  expect(result.current.stopFailure).toBeUndefined();
  act(() => result.current.stop.mutate({ runId: "a", mount: "/api/traces/a" } as RunTraces));
  await waitFor(() => expect(result.current.stopFailure?.runId).toBe("a"));
  expect(result.current.stopFailure?.error.message).toContain("stop refused");
  act(() => result.current.stop.mutate({ runId: "b", mount: "/api/traces/b" } as RunTraces));
  await waitFor(() => expect(result.current.stopFailure).toBeUndefined());
});

it("forgets the deadline of a run the list shows has ended or is gone, and keeps one that is still running", async () => {
  for (const runId of ["live", "ended", "gone"]) rememberDeadline({ agent: "java/a", kind: "jvm_trace", runId, startedAt: STARTED_AT, duration: "5m" });
  const { result } = setup({ runs: [started("live"), { ...started("ended"), status: "succeeded" }] });
  await waitFor(() => expect(result.current.query.isSuccess).toBe(true));
  await waitFor(() => expect(recordedDeadline("java/a", "jvm_trace", "ended")).toBeUndefined());
  expect(recordedDeadline("java/a", "jvm_trace", "gone")).toBeUndefined();
  expect(recordedDeadline("java/a", "jvm_trace", "live")).toBe(Date.parse(STARTED_AT) + 300_000);
});

it("reports deadlines it cannot read while pruning instead of ignoring them", async () => {
  localStorage.setItem(deadlineKey("java/a", "jvm_trace"), "[1");
  const { result } = setup();
  await waitFor(() => expect(result.current.bookkeeping).toBeInstanceOf(StoredStateError));
});
