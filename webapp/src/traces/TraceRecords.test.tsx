import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import { RouterProvider, useMemoryRouter } from "@flanksource/clicky-ui/rpc";
import { useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { TraceRecords } from "./TraceRecords";

afterEach(() => { vi.unstubAllGlobals(); window.history.replaceState(null, "", "/"); });

const SCHEMA = { optionsSchema: { type: "object", properties: {} }, columns: [{ name: "kind", label: "Kind" }, { name: "class", label: "Class" }] };
const ROWS = [{ seq: 1, kind: "enter", class: "example.Worker", method: "compute", frame: 1, threadId: 7 }];

function stubTraces() {
  const records: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, options?: RequestInit) => {
    if ((options?.headers as Record<string, string> | undefined)?.Accept === "application/schema+json") return new Response(JSON.stringify(SCHEMA));
    records.push(url);
    return new Response(JSON.stringify({ rows: ROWS, nextCursor: "" }));
  }));
  return records;
}

function Harness({ run, stream, kind, runOnMount }: { run: string; stream: string; kind: string; runOnMount?: boolean }) {
  const router = useMemoryRouter("/");
  const [client] = useState(() => new QueryClient({ defaultOptions: { queries: { retry: false } } }));
  return <QueryClientProvider client={client}><RouterProvider adapter={router}><div style={{ height: 600 }}><TraceRecords run={run} kind={kind} stream={stream} {...(runOnMount === undefined ? {} : { runOnMount })} /></div></RouterProvider></QueryClientProvider>;
}

it("sends the records query once on mount without a click when asked to, and shows the rows", async () => {
  const records = stubTraces();
  render(<Harness run="run-1" kind="http" stream="s-1" runOnMount />);
  expect(await screen.findByText("example.Worker")).toBeInTheDocument();
  expect(records).toHaveLength(1);
  expect(new URL(records[0]!, "http://localhost").searchParams.get("q")).toBe("");
});

it("waits for Search when it is not asked to run on mount", async () => {
  const records = stubTraces();
  render(<Harness run="run-1" kind="http" stream="s-1" />);
  await screen.findByRole("button", { name: "Run" });
  await new Promise(resolve => setTimeout(resolve, 100));
  expect(records).toEqual([]);
});

it("shows the call tree panel of a jvm_trace capture without a click", async () => {
  stubTraces();
  render(<Harness run="run-1" kind="jvm_trace" stream="s-1" runOnMount />);
  expect(await screen.findByText("Method invocation")).toBeInTheDocument();
  expect(screen.getByRole("combobox", { name: "Call to load" })).toBeInTheDocument();
});

it("runs once for each recording it is shown for, and not again while the same one stays", async () => {
  const records = stubTraces();
  const { rerender } = render(<Harness run="run-1" kind="http" stream="s-1" runOnMount />);
  await waitFor(() => expect(records).toHaveLength(1));
  rerender(<Harness run="run-1" kind="http" stream="s-1" runOnMount />);
  await new Promise(resolve => setTimeout(resolve, 100));
  expect(records).toHaveLength(1);
  rerender(<Harness run="run-2" kind="http" stream="s-2" runOnMount />);
  await waitFor(() => expect(records).toHaveLength(2));
  expect(records[1]).toContain("/api/traces/run-2/");
  await new Promise(resolve => setTimeout(resolve, 100));
  expect(records).toHaveLength(2);
});
