import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { recording, stubCaptureAgent, stubRoute } from "./captureTestkit";
import { renderJvmAt } from "./testAgent";

afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals(); localStorage.clear(); window.history.replaceState(null, "", "/"); });

const AGENT = "java/test";
const BASE = `/jvm/${encodeURIComponent(AGENT)}`;
const status = { "jvm.status": { allowMutation: true, instrumentation: true, patches: [] } };
const SCHEMA = { optionsSchema: { type: "object", properties: {} }, columns: [{ name: "kind", label: "Kind" }, { name: "class", label: "Class" }] };

function stubRecords(runs: ReturnType<typeof recording>[]) {
  stubCaptureAgent(AGENT, { ...status, "jvm.probes.list": { keys: [] } }, { runs });
  const queries: string[] = [];
  const next = globalThis.fetch;
  stubRoute("/api/traces/", ({ url }, options) => {
    if (!/\/traces\/[^/]+\/traces\/[^/]+\/records\?/.test(url)) return next(url, options);
    if ((options?.headers as Record<string, string> | undefined)?.Accept === "application/schema+json") return new Response(JSON.stringify(SCHEMA));
    queries.push(url);
    return new Response(JSON.stringify({ rows: [{ seq: 1, kind: "enter", class: `example.${url.split("/")[3]}`, method: "compute", frame: 1, threadId: 7 }], nextCursor: "" }));
  });
  return queries;
}

it("sends the records query when the records tab of a recording opens, without Search, and shows its rows", async () => {
  const queries = stubRecords([recording("alpha", AGENT, "jvm_notifications", "succeeded")]);
  renderJvmAt(`${BASE}/notifications?recording=alpha`);
  fireEvent.click(await screen.findByRole("tab", { name: "Query records" }));
  expect(await screen.findByText("example.alpha")).toBeInTheDocument();
  expect(queries).toHaveLength(1);
});

it("shows the call tree panel of a method capture on the same open, still running or not, and does not re-run by itself", async () => {
  const queries = stubRecords([recording("alpha", AGENT, "jvm_trace", "running")]);
  renderJvmAt(`${BASE}/traces?recording=alpha`);
  fireEvent.click(await screen.findByRole("tab", { name: "Records / call tree" }));
  expect(await screen.findByText("Method invocation")).toBeInTheDocument();
  await new Promise(resolve => setTimeout(resolve, 300));
  expect(queries).toHaveLength(1);
});

it("runs the query once for the recording switched to", async () => {
  const queries = stubRecords([recording("alpha", AGENT, "jvm_trace", "succeeded"), recording("beta", AGENT, "jvm_trace", "succeeded")]);
  renderJvmAt(`${BASE}/traces?recording=alpha`);
  fireEvent.click(await screen.findByRole("tab", { name: "Records / call tree" }));
  expect(await screen.findByText("example.alpha")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Open recording beta" }));
  await waitFor(() => expect(queries.filter(url => url.includes("/api/traces/beta/"))).toHaveLength(1));
  expect(await screen.findByText("example.beta")).toBeInTheDocument();
  expect(queries.filter(url => url.includes("/api/traces/alpha/"))).toHaveLength(1);
});
