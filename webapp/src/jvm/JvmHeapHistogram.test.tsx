import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { agentStub, renderJvmAt } from "./testAgent";

afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals(); window.history.replaceState(null, "", "/"); });

const AGENT = "java/test";
const HEAP = `/jvm/${encodeURIComponent(AGENT)}/heap`;
const stubAgent = agentStub(AGENT);
const status = { "jvm.status": { allowMutation: false, instrumentation: false } };
const histogram = { collectedAt: "2026-11-14T10:00:00Z", live: false, totalInstances: 14340, totalBytes: 1751776, matched: 2, rows: [
  { rank: 3, className: "example.Cache", instances: 40, bytes: 1048576 },
  { rank: 4, className: "example.Order", instances: 300, bytes: 7200, loader: "app" },
] };
const histogramCalls = (calls: { operation: string }[]) => calls.filter(call => call.operation === "jvm.heap.histogram");
const rowOrder = () => screen.getAllByText(/^example\./).map(cell => cell.textContent);

it("reads the histogram with the chosen top, class glob and liveness, and keeps the glob in the URL", async () => {
  const calls = stubAgent({ ...status, "jvm.heap.histogram": histogram });
  renderJvmAt(HEAP);
  fireEvent.change(await screen.findByLabelText("Rows"), { target: { value: "20" } });
  fireEvent.change(screen.getByLabelText("Class pattern"), { target: { value: "example.*" } });
  fireEvent.click(screen.getByLabelText(/Count only live objects/));
  fireEvent.click(screen.getByRole("button", { name: "Read histogram" }));
  await waitFor(() => expect(histogramCalls(calls)).toEqual([{ operation: "jvm.heap.histogram", params: { top: 20, classPattern: "example.*", live: true }, allowMutation: false }]));
  expect(await screen.findByText("example.Cache")).toBeInTheDocument();
  expect(screen.getByText("app")).toBeInTheDocument();
  expect(screen.getByText(/2 classes matched/)).toBeInTheDocument();
  expect(new URLSearchParams(window.location.search).get("classPattern")).toBe("example.*");
});

it("sends nothing until the operator reads, and restores the class glob from the URL", async () => {
  const calls = stubAgent({ ...status, "jvm.heap.histogram": histogram });
  renderJvmAt(`${HEAP}?classPattern=${encodeURIComponent("com.acme.*")}`);
  expect(await screen.findByLabelText("Class pattern")).toHaveValue("com.acme.*");
  expect(screen.getByText("No histogram yet")).toBeInTheDocument();
  await new Promise(resolve => setTimeout(resolve, 100));
  expect(histogramCalls(calls)).toEqual([]);
});

it("warns that live counting forces a full GC only while it is selected, without gating it as a mutation", async () => {
  const calls = stubAgent({ ...status, "jvm.heap.histogram": histogram });
  renderJvmAt(HEAP);
  const live = await screen.findByLabelText(/Count only live objects/);
  expect(screen.queryByText(/stop-the-world/)).toBeNull();
  fireEvent.click(live);
  expect(await screen.findByText(/forces a full garbage collection/)).toBeInTheDocument();
  expect(screen.getByText(/stop-the-world/)).toBeInTheDocument();
  fireEvent.click(live);
  expect(screen.queryByText(/stop-the-world/)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Read histogram" }));
  await waitFor(() => expect(histogramCalls(calls)).toHaveLength(1));
});

it("sorts the instance column by number, not by text", async () => {
  stubAgent({ ...status, "jvm.heap.histogram": histogram });
  renderJvmAt(HEAP);
  fireEvent.click(await screen.findByRole("button", { name: "Read histogram" }));
  await screen.findByText("example.Cache");
  expect(rowOrder()).toEqual(["example.Cache", "example.Order"]);
  expect(screen.getByRole("columnheader", { name: /Bytes/ })).toHaveAttribute("aria-sort", "descending");
  const header = screen.getByRole("columnheader", { name: /Instances/ });
  fireEvent.click(within(header).getByRole("button", { name: /Instances/ }));
  expect(rowOrder()).toEqual(["example.Cache", "example.Order"]);
  expect(screen.getByRole("columnheader", { name: /Instances/ })).toHaveAttribute("aria-sort", "ascending");
  fireEvent.click(within(header).getByRole("button", { name: /Instances/ }));
  expect(rowOrder()).toEqual(["example.Order", "example.Cache"]);
  expect(screen.getByRole("columnheader", { name: /Instances/ })).toHaveAttribute("aria-sort", "descending");
});

it("refuses a non-positive row count before calling the agent", async () => {
  const calls = stubAgent({ ...status, "jvm.heap.histogram": histogram });
  renderJvmAt(HEAP);
  fireEvent.change(await screen.findByLabelText("Rows"), { target: { value: "0" } });
  expect(screen.getByRole("button", { name: "Read histogram" })).toBeDisabled();
  expect(screen.getByText("Rows must be a positive whole number")).toBeInTheDocument();
  expect(histogramCalls(calls)).toEqual([]);
});

it("names a failed read with its message and retries it", async () => {
  let failing = true;
  const calls = stubAgent({ ...status, "jvm.heap.histogram": () => failing ? new Response("jcmd refused", { status: 500 }) : histogram });
  renderJvmAt(HEAP);
  fireEvent.click(await screen.findByRole("button", { name: "Read histogram" }));
  expect(await screen.findByText("Heap histogram unavailable")).toBeInTheDocument();
  expect(screen.getAllByRole("alert")).toHaveLength(1);
  failing = false;
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  expect(await screen.findByText("example.Cache")).toBeInTheDocument();
  expect(histogramCalls(calls)).toHaveLength(2);
});
