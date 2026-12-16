import { afterEach, expect, it } from "vitest";
import { agentRecordings, deadlineKey, defaultProbeOptions, filterError, forgetStored, goDurationMs, methodCaptureRequest, pruneDeadlines, readMethodTargets, recentKey, recentTargets, recordedDeadline, rememberDeadline, rememberTargets, StoredStateError, writeMethodTargets } from "./captures";
import type { RunTraces, TraceEntry } from "../traces/api";

it("round trips multiple concrete method selections while preserving unrelated URL filters", () => {
  const targets = [{ class: "example.Worker", method: "compute(J)D", loader: "12ab" }, { class: "example.Service", method: "run*", loader: "" }];
  const search = writeMethodTargets("?opFilter=classes&class=old&method=old&loader=old", targets);
  expect(new URLSearchParams(search).get("opFilter")).toBe("classes");
  expect(new URLSearchParams(search).has("class")).toBe(false);
  expect(readMethodTargets(search)).toEqual(targets);
  expect(readMethodTargets("?class=example.Worker&method=compute(J)D&loader=12ab")).toEqual([targets[0]]);
});

it("rejects malformed target links and incomplete or grouped-loader mutations", () => {
  expect(() => readMethodTargets("?target=invalid")).toThrow("Invalid method target");
  for (const target of [{ class: "", method: "run", loader: "" }, { class: "example.Worker", method: "", loader: "" }, { class: "example.Worker", method: "run", loader: "~group" }]) {
    expect(() => methodCaptureRequest({ agent: "demo", targets: [target], options: defaultProbeOptions, duration: "5m", allowed: true })).toThrow();
  }
});

it("uses native capture parameters with explicit consent, duration and preserved overload identity", () => {
  const targets = [{ class: "example.Worker", method: "compute(J)D", loader: "12ab" }];
  expect(methodCaptureRequest({ agent: "java/demo", targets, options: { ...defaultProbeOptions, calls: true }, duration: "5m", allowed: true })).toEqual({
    duration: "5m", traces: { jvm_trace: { enabled: true, target: { seam: "agent", agent: "java/demo", allowMutation: true }, targets, args: true, return: true, exception: true, calls: true, platform: false, events: 1000, expand: 3, "arg-chars": 16384, gc: false, alloc: false } },
  });
});

it("sends root-call filters only when set, with a return match carrying no index", () => {
  const targets = [{ class: "example.Worker", method: "compute", loader: "" }];
  const options = { ...defaultProbeOptions, minCost: " 250ms ", exceptionsOnly: true, match: [
    { on: "arg" as const, index: 1, path: " customer.name ", op: "regex" as const, value: "^acme" },
    { on: "return" as const, index: 3, path: "", op: "contains" as const, value: "sent" },
  ] };
  expect(methodCaptureRequest({ agent: "demo", targets, options, duration: "5m", allowed: true }).traces?.jvm_trace).toMatchObject({
    minCost: "250ms", exceptionsOnly: true,
    match: [{ on: "arg", index: 1, path: "customer.name", op: "regex", value: "^acme" }, { on: "return", index: 0, op: "contains", value: "sent" }],
  });
  const unfiltered = methodCaptureRequest({ agent: "demo", targets, options: defaultProbeOptions, duration: "5m", allowed: true }).traces?.jvm_trace;
  for (const key of ["minCost", "exceptionsOnly", "match"]) expect(unfiltered).not.toHaveProperty(key);
});

it.each([
  [{ minCost: "fast" }, "Minimum cost"],
  [{ args: false, match: [{ on: "arg" as const, index: 0, path: "", op: "equals" as const, value: "x" }] }, "record arguments"],
  [{ return: false, match: [{ on: "return" as const, index: 0, path: "", op: "equals" as const, value: "x" }] }, "record return values"],
  [{ match: [{ on: "arg" as const, index: -1, path: "", op: "equals" as const, value: "x" }] }, "argument index"],
])("refuses a filter the agent could not evaluate: %o", (override, reason) => {
  const options = { ...defaultProbeOptions, ...override };
  expect(filterError(options)).toContain(reason);
  expect(() => methodCaptureRequest({ agent: "demo", targets: [{ class: "example.Worker", method: "compute", loader: "" }], options, duration: "5m", allowed: true })).toThrow(reason);
});

it("omits an unresolved optional loader so inline definition validation preserves the native target shape", () => {
  const request = methodCaptureRequest({ agent: "demo", targets: [{ class: "example.Worker", method: "compute", loader: "" }], options: defaultProbeOptions, duration: "5m", allowed: true });
  const entry = request.traces?.jvm_trace as TraceEntry | undefined;
  expect(entry?.targets).toEqual([{ class: "example.Worker", method: "compute" }]);
});

it("keeps recordings scoped to the selected JVM using persisted capture targets", () => {
  const runs: RunTraces[] = ["selected", "other", "unassigned"].map((id, index) => ({ runId: id, dir: id, mount: `/api/traces/${id}`, status: "succeeded", captures: [{ kind: "jvm_trace", ref: { kind: "jvm_trace", stream: id }, ...(index < 2 ? { target: { seam: "agent" as const, agent: index === 0 ? "java/demo" : "java/other" } } : {}) }] }));
  expect(agentRecordings(runs, "java/demo", "jvm_trace").map(row => row.run.runId)).toEqual(["selected"]);
  expect(agentRecordings(runs, "java/demo", "jvm_notifications")).toEqual([]);
});

afterEach(() => localStorage.clear());

it.each([["500ms", 500], ["30s", 30_000], ["5m", 300_000], ["1m30s", 90_000], ["2h", 7_200_000], ["1.5s", 1500]])("reads the Go duration %s as %i ms", (text, ms) => {
  expect(goDurationMs(text)).toBe(ms);
});

it.each(["", "soon", "5", "5 minutes", "-5m"])("refuses %j as a capture duration", text => {
  expect(() => goDurationMs(text)).toThrow("Invalid duration");
});

const startedAt = "2026-11-26T10:00:00Z";

it("remembers when a capture was asked to end, per agent, kind and run, and forgets the oldest past fifty", () => {
  rememberDeadline({ agent: "java/a", kind: "jvm_trace", runId: "r1", startedAt, duration: "5m" });
  expect(recordedDeadline("java/a", "jvm_trace", "r1")).toBe(Date.parse(startedAt) + 300_000);
  expect(recordedDeadline("java/a", "jvm_trace", "other")).toBeUndefined();
  expect(recordedDeadline("java/b", "jvm_trace", "r1")).toBeUndefined();
  expect(recordedDeadline("java/a", "jvm_notifications", "r1")).toBeUndefined();
  for (let index = 0; index < 55; index++) rememberDeadline({ agent: "java/a", kind: "jvm_trace", runId: `bulk${index}`, startedAt, duration: "1s" });
  expect(recordedDeadline("java/a", "jvm_trace", "r1")).toBeUndefined();
  expect(recordedDeadline("java/a", "jvm_trace", "bulk54")).toBe(Date.parse(startedAt) + 1000);
});

it("forgets the deadline of every run that is no longer running, and only of that kind", () => {
  rememberDeadline({ agent: "java/a", kind: "jvm_trace", runId: "live", startedAt, duration: "5m" });
  rememberDeadline({ agent: "java/a", kind: "jvm_trace", runId: "ended", startedAt, duration: "5m" });
  rememberDeadline({ agent: "java/a", kind: "jvm_notifications", runId: "ended", startedAt, duration: "5m" });
  pruneDeadlines("java/a", "jvm_trace", new Set(["live"]));
  expect(recordedDeadline("java/a", "jvm_trace", "live")).toBe(Date.parse(startedAt) + 300_000);
  expect(recordedDeadline("java/a", "jvm_trace", "ended")).toBeUndefined();
  expect(recordedDeadline("java/a", "jvm_notifications", "ended")).toBe(Date.parse(startedAt) + 300_000);
});

it("keeps the newest recently instrumented methods first, once each", () => {
  rememberTargets("java/a", [{ class: "example.A", method: "run", loader: "12ab" }]);
  rememberTargets("java/a", [{ class: "example.B", method: "run*", loader: "" }, { class: "example.A", method: "run", loader: "12ab" }]);
  expect(recentTargets("java/a")).toEqual(["|example.B#run*", "12ab|example.A#run"]);
  expect(recentTargets("java/b")).toEqual([]);
});

it.each([
  ["recent methods", recentKey("java/b"), '[1]', () => recentTargets("java/b")],
  ["recent methods that are not targets", recentKey("java/b"), '["nonsense"]', () => recentTargets("java/b")],
  ["recent methods that are not JSON", recentKey("java/b"), '{oops', () => recentTargets("java/b")],
  ["deadlines of the wrong shape", deadlineKey("java/b", "jvm_trace"), '{"r":"soon"}', () => recordedDeadline("java/b", "jvm_trace", "r")],
  ["deadlines that are not JSON", deadlineKey("java/b", "jvm_trace"), 'null,', () => recordedDeadline("java/b", "jvm_trace", "r")],
])("names the stored key of corrupt %s, which forgetting repairs", (_, key, stored, read) => {
  localStorage.setItem(key, stored);
  const error = (() => { try { read(); } catch (cause) { return cause; } })();
  expect(error).toBeInstanceOf(StoredStateError);
  expect((error as StoredStateError).key).toBe(key);
  expect((error as StoredStateError).message).toContain(key);
  forgetStored(key);
  expect(() => read()).not.toThrow();
});

it("does not write a target with nothing in it, so a blank row leaves no trace in the address", () => {
  expect(writeMethodTargets("?class=old&q=x", [{ class: "", method: "", loader: "" }])).toBe("q=x");
  expect(writeMethodTargets("", [{ class: "", method: "", loader: "" }, { class: "example.A", method: "run", loader: "" }])).toBe("target=%7Cexample.A%23run");
});
