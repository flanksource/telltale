import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { recording, stubCaptureAgent, type CaptureStub } from "./captureTestkit";
import { deadlineKey, recentKey } from "./captures";
import { renderJvmAt } from "./testAgent";

afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals(); localStorage.clear(); window.history.replaceState(null, "", "/"); });

const AGENT = "java/test";
const BASE = `/jvm/${encodeURIComponent(AGENT)}`;
const TARGET = "class=example.Worker&method=compute(J)D&loader=12ab";
const status = { "jvm.status": { allowMutation: true, instrumentation: true, patches: [] } };
const lookups = { "jvm.loaders": [{ hash: "12ab", label: "Application", classCount: 1 }], "jvm.classes": { total: 1, offset: 0, limit: 100, classes: [{ name: "example.Worker", loader: "12ab" }] } };
const search = () => new URLSearchParams(window.location.search);
const starts = (calls: CaptureStub) => calls.traces.filter(request => request.method === "POST");
const sources = (calls: CaptureStub) => calls.filter(call => call.operation === "jvm.classes.source").map(call => call.params.class);

it("keeps a capture that started selected when this browser cannot remember it, says so on its own, and arms it once", async () => {
  localStorage.setItem(deadlineKey(AGENT, "jvm_trace"), "{oops");
  const calls = stubCaptureAgent(AGENT, { ...status, ...lookups }, { started: recording("fresh", AGENT) });
  renderJvmAt(`${BASE}/instrument?${TARGET}`);
  fireEvent.click(await screen.findByRole("checkbox", { name: "Allow method instrumentation" }));
  const start = await screen.findByRole("button", { name: "Instrument method" });
  await waitFor(() => expect(start).toBeEnabled());
  fireEvent.click(start);
  await waitFor(() => expect(search().get("recording")).toBe("fresh"));
  expect(starts(calls)).toHaveLength(1);
  expect(screen.queryByText("Could not start the capture")).toBeNull();
  expect((await screen.findAllByText("The capture is running, but this browser could not remember it")).length).toBeGreaterThan(0);
});

it("can forget unreadable remembered captures, after which the notice goes away", async () => {
  localStorage.setItem(deadlineKey(AGENT, "jvm_trace"), "{oops");
  stubCaptureAgent(AGENT, { ...status, ...lookups }, { runs: [recording("armed", AGENT)] });
  renderJvmAt(`${BASE}/instrument?${TARGET}&recording=armed`);
  expect(await screen.findByText("When this capture ends is unknown")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Stop and restore" })).toBeInTheDocument();
  fireEvent.click(screen.getAllByRole("button", { name: "Forget what this browser kept" })[0]!);
  await waitFor(() => expect(screen.queryByText("When this capture ends is unknown")).toBeNull());
  expect(localStorage.getItem(deadlineKey(AGENT, "jvm_trace"))).toBeNull();
});

it("shows a malformed method in the address inside the tab, names it, and drops it on request", async () => {
  stubCaptureAgent(AGENT, { ...status, ...lookups });
  renderJvmAt(`${BASE}/instrument?target=garbage&q=keep`);
  expect(await screen.findByText("A method in the address cannot be read")).toBeInTheDocument();
  expect(screen.getByText(/Invalid method target: garbage/)).toBeInTheDocument();
  expect(screen.getAllByRole("tab").length).toBe(14);
  expect(screen.queryByRole("button", { name: "Instrument method" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Drop the method from the address" }));
  expect(await screen.findByRole("button", { name: "Instrument method" })).toBeInTheDocument();
  expect(search().has("target")).toBe(false);
  expect(search().get("q")).toBe("keep");
});

it("shows corrupt recent methods inside the tab and forgets them on request", async () => {
  localStorage.setItem(recentKey(AGENT), '["not a target"]');
  stubCaptureAgent(AGENT, { ...status, ...lookups });
  renderJvmAt(`${BASE}/instrument?${TARGET}`);
  expect(await screen.findByText("Recent methods unavailable")).toBeInTheDocument();
  expect(screen.getAllByText(new RegExp(recentKey(AGENT).replace(/[.*+?^${}()|[\]\\/]/g, "\\$&"))).length).toBeGreaterThan(0);
  expect(screen.getByRole("button", { name: "Instrument method" })).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Forget what this browser kept" }));
  await waitFor(() => expect(screen.queryByText("Recent methods unavailable")).toBeNull());
  expect(localStorage.getItem(recentKey(AGENT))).toBeNull();
});

it("shows a stop that failed under the run it was for only", async () => {
  stubCaptureAgent(AGENT, { ...status }, { runs: [recording("alpha", AGENT), recording("beta", AGENT)], failStop: "alpha" });
  renderJvmAt(`${BASE}/traces`);
  fireEvent.click(await screen.findByRole("button", { name: "Open recording alpha" }));
  fireEvent.click(await screen.findByRole("button", { name: "Stop and restore" }));
  expect(await screen.findByText("Could not stop the capture")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Open recording beta" }));
  await waitFor(() => expect(screen.getByRole("row", { name: /beta/ })).toHaveAttribute("aria-selected", "true"));
  expect(screen.queryByText("Could not stop the capture")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Open recording alpha" }));
  expect(await screen.findByText("Could not stop the capture")).toBeInTheDocument();
});

it("lets the operator deselect a recording while one is running", async () => {
  stubCaptureAgent(AGENT, { ...status, ...lookups }, { runs: [recording("armed", AGENT)] });
  renderJvmAt(`${BASE}/instrument?${TARGET}`);
  expect(await screen.findByRole("button", { name: "Stop and restore" })).toBeInTheDocument();
  fireEvent.change(screen.getByRole("combobox", { name: /Recorded capture/ }), { target: { value: "none" } });
  expect(await screen.findByText("What instrumenting does")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Stop and restore" })).toBeNull();
  expect(screen.getByRole("combobox", { name: /Recorded capture/ })).toHaveValue("none");
  expect(search().get("recording")).toBe("none");
});

it("says what it knows when a capture is past its deadline and the server has not ended it", async () => {
  stubCaptureAgent(AGENT, { ...status, ...lookups }, { runs: [recording("late", AGENT, "jvm_trace", "running", new Date(Date.now() - 600_000).toISOString())] });
  localStorage.setItem(deadlineKey(AGENT, "jvm_trace"), JSON.stringify({ late: Date.now() - 120_000 }));
  renderJvmAt(`${BASE}/instrument?${TARGET}&recording=late`);
  expect(await screen.findByText(/was due to end 2(\.\d+)? min ago and is still running/)).toBeInTheDocument();
  expect(screen.queryByText(/stopping/)).toBeNull();
});

it("does not claim a capture is overdue in the seconds the server needs to end one that reached its duration", async () => {
  stubCaptureAgent(AGENT, { ...status, ...lookups }, { runs: [recording("just", AGENT, "jvm_trace", "running", new Date(Date.now() - 60_000).toISOString())] });
  localStorage.setItem(deadlineKey(AGENT, "jvm_trace"), JSON.stringify({ just: Date.now() - 3_000 }));
  renderJvmAt(`${BASE}/instrument?${TARGET}&recording=just`);
  expect(await screen.findByText(/reached its duration and is being ended/)).toBeInTheDocument();
  expect(screen.queryByText(/still running/)).toBeNull();
});

it("shows the armed recording, with its Stop, before the long form that armed it", async () => {
  stubCaptureAgent(AGENT, { ...status, ...lookups }, { runs: [recording("armed", AGENT)] });
  renderJvmAt(`${BASE}/instrument?${TARGET}&recording=armed`);
  const stop = await screen.findByRole("button", { name: "Stop and restore" });
  const form = screen.getByRole("button", { name: "Instrument method" });
  expect(stop.compareDocumentPosition(form) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
});

it("drops the deadline of a recording once the server lists it as ended", async () => {
  localStorage.setItem(deadlineKey(AGENT, "jvm_trace"), JSON.stringify({ done: Date.now() + 60_000, gone: Date.now() + 60_000 }));
  stubCaptureAgent(AGENT, { ...status, "jvm.probes.list": { keys: [] } }, { runs: [recording("done", AGENT, "jvm_trace", "succeeded")] });
  renderJvmAt(`${BASE}/traces`);
  await screen.findByRole("button", { name: "Open recording done" });
  await waitFor(() => expect(JSON.parse(localStorage.getItem(deadlineKey(AGENT, "jvm_trace")) ?? "{}")).toEqual({}));
});

it("keeps each method's own overload lookup and class search when an earlier method is removed", async () => {
  const calls = stubCaptureAgent(AGENT, { ...status, ...lookups, "jvm.classes.source": { class: "example.A", loader: "12ab", source: "", methods: [{ name: "a", descriptor: "()V", line: 1, endLine: 2 }], sourceLineNumbers: [], decompiler: "x", digest: "d" } });
  renderJvmAt(`${BASE}/instrument?target=${encodeURIComponent("12ab|example.A#a")}&target=${encodeURIComponent("12ab|example.B#b")}`);
  fireEvent.click(await screen.findByRole("button", { name: "Load overloads of method 1" }));
  await waitFor(() => expect(sources(calls)).toEqual(["example.A"]));
  fireEvent.click(screen.getByRole("button", { name: "Remove method 1" }));
  await screen.findByRole("combobox", { name: "Class 1" });
  expect(screen.getByRole("combobox", { name: "Class 1" })).toHaveValue("example.B");
  expect(screen.queryByRole("combobox", { name: /Overload/ })).toBeNull();
  await new Promise(resolve => setTimeout(resolve, 100));
  expect(sources(calls)).toEqual(["example.A"]);
});
