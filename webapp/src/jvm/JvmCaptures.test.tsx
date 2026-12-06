import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { recording, stubCaptureAgent, type CaptureStub } from "./captureTestkit";
import { deadlineKey } from "./captures";
import { mutations, renderJvmAt } from "./testAgent";

afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals(); localStorage.clear(); window.history.replaceState(null, "", "/"); });

const AGENT = "java/test";
const BASE = `/jvm/${encodeURIComponent(AGENT)}`;
const TARGET = "class=example.Worker&method=compute(J)D&loader=12ab";
const status = (allowMutation: boolean, instrumentation = true) => ({ "jvm.status": { allowMutation, instrumentation, patches: [] } });
const lookups = { "jvm.loaders": [{ hash: "12ab", label: "Application", classCount: 1 }], "jvm.classes": { total: 1, offset: 0, limit: 100, classes: [{ name: "example.Worker", loader: "12ab" }] } };
const MBEAN_LABEL = /^MBean object name or pattern/;
const search = () => new URLSearchParams(window.location.search);
const operations = (calls: { operation: string }[]) => calls.map(call => call.operation);
const starts = (calls: CaptureStub) => calls.traces.filter(request => request.method === "POST");

const consentToInstrument = async () => fireEvent.click(await screen.findByRole("checkbox", { name: "Allow method instrumentation" }));

it("instruments the selected overload only with consent, and keeps the new recording in the URL", async () => {
  const calls = stubCaptureAgent(AGENT, { ...status(true), ...lookups }, { started: recording("recording", AGENT) });
  renderJvmAt(`${BASE}/instrument?${TARGET}`);
  const start = await screen.findByRole("button", { name: "Instrument method" });
  expect(start).toBeDisabled();
  await consentToInstrument();
  await waitFor(() => expect(start).toBeEnabled());
  fireEvent.click(screen.getByRole("button", { name: "Add method" }));
  fireEvent.click(screen.getByRole("button", { name: "Remove method 2" }));
  expect(starts(calls)).toEqual([]);
  fireEvent.click(start);
  await waitFor(() => expect(starts(calls)).toHaveLength(1));
  expect(starts(calls)[0]!.body).toMatchObject({ duration: "5m", traces: { jvm_trace: { enabled: true, target: { seam: "agent", agent: AGENT, allowMutation: true }, targets: [{ class: "example.Worker", method: "compute(J)D", loader: "12ab" }] } } });
  await waitFor(() => expect(search().get("recording")).toBe("recording"));
  expect(search().getAll("target")).toEqual(["12ab|example.Worker#compute(J)D"]);
});

it("keeps the loader choice and the instrumented method in the recent methods of this agent", async () => {
  stubCaptureAgent(AGENT, { ...status(true), ...lookups }, { started: recording("recording", AGENT) });
  renderJvmAt(`${BASE}/instrument?${TARGET}`);
  await consentToInstrument();
  const start = await screen.findByRole("button", { name: "Instrument method" });
  await waitFor(() => expect(start).toBeEnabled());
  fireEvent.click(start);
  await waitFor(() => expect(JSON.parse(localStorage.getItem(`telltale.jvm.${AGENT}.recent-targets`) ?? "[]")).toEqual(["12ab|example.Worker#compute(J)D"]));
});

it("sends no capture when the agent forbids runtime changes, and offers no consent box", async () => {
  const calls = stubCaptureAgent(AGENT, { ...status(false), ...lookups }, { started: recording("recording", AGENT) });
  renderJvmAt(`${BASE}/instrument?${TARGET}`);
  expect(await screen.findByText(/Runtime changes are disabled for this JVM/)).toBeInTheDocument();
  expect(screen.queryByRole("checkbox", { name: "Allow method instrumentation" })).toBeNull();
  const start = screen.getByRole("button", { name: "Instrument method" });
  expect(start).toBeDisabled();
  fireEvent.submit(start.closest("form")!);
  await new Promise(resolve => setTimeout(resolve, 50));
  expect(starts(calls)).toEqual([]);
});

it("sends no capture while the operator has not consented, even when submitted", async () => {
  const calls = stubCaptureAgent(AGENT, { ...status(true), ...lookups }, { started: recording("recording", AGENT) });
  renderJvmAt(`${BASE}/instrument?${TARGET}`);
  const start = await screen.findByRole("button", { name: "Instrument method" });
  await screen.findByRole("checkbox", { name: "Allow method instrumentation" });
  expect(start).toBeDisabled();
  fireEvent.submit(start.closest("form")!);
  await new Promise(resolve => setTimeout(resolve, 50));
  expect(starts(calls)).toEqual([]);
});

it("asks a JVM without instrumentation for nothing, and attaches it only after consent", async () => {
  let instrumented = false;
  const calls = stubCaptureAgent(AGENT, { "jvm.status": () => ({ allowMutation: true, instrumentation: instrumented, patches: [] }), "jvm.loaders": () => { instrumented = true; return lookups["jvm.loaders"]; }, "jvm.classes": lookups["jvm.classes"] });
  renderJvmAt(`${BASE}/instrument?${TARGET}`);
  expect(await screen.findByText("Instrument needs instrumentation")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Instrument method" })).toBeNull();
  await new Promise(resolve => setTimeout(resolve, 100));
  expect(operations(calls).filter(operation => operation !== "jvm.status")).toEqual([]);
  const attach = screen.getByRole("button", { name: "Attach instrumentation" });
  expect(attach).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox", { name: "Allow attaching instrumentation" }));
  fireEvent.click(attach);
  expect(await screen.findByRole("button", { name: "Instrument method" })).toBeInTheDocument();
  expect(mutations(calls)).toEqual([{ operation: "jvm.loaders", params: {}, allowMutation: true }]);
  expect(operations(calls).filter(operation => operation === "jvm.status").length).toBeGreaterThan(1);
  expect(screen.queryByText("Instrument needs instrumentation")).toBeNull();
});

it("keeps the attach gate in place and shows the agent's error when attaching fails", async () => {
  const calls = stubCaptureAgent(AGENT, { "jvm.status": { allowMutation: true, instrumentation: false, patches: [] }, "jvm.loaders": () => new Response("helper JDK not found", { status: 500 }) });
  renderJvmAt(`${BASE}/instrument?${TARGET}`);
  await screen.findByText("Instrument needs instrumentation");
  fireEvent.click(screen.getByRole("checkbox", { name: "Allow attaching instrumentation" }));
  fireEvent.click(screen.getByRole("button", { name: "Attach instrumentation" }));
  expect(await screen.findByText("Could not attach instrumentation")).toBeInTheDocument();
  expect(screen.getAllByText(/helper JDK not found/).length).toBeGreaterThan(0);
  expect(screen.getByText("Instrument needs instrumentation")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Instrument method" })).toBeNull();
  expect(mutations(calls)).toEqual([{ operation: "jvm.loaders", params: {}, allowMutation: true }]);
});

it("explains what instrumenting does while no recording is armed", async () => {
  stubCaptureAgent(AGENT, { ...status(true), ...lookups }, { runs: [recording("done", AGENT, "jvm_trace", "succeeded")] });
  renderJvmAt(`${BASE}/instrument?${TARGET}&recording=done`);
  expect(await screen.findByText("What instrumenting does")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Stop and restore" })).toBeNull();
});

it("shows an armed recording as a callout with its elapsed time, the time left, Stop and a link to the run", async () => {
  const running = recording("armed", AGENT, "jvm_trace", "running", new Date(Date.now() - 65_000).toISOString());
  const calls = stubCaptureAgent(AGENT, { ...status(true), ...lookups }, { runs: [running] });
  localStorage.setItem(deadlineKey(AGENT, "jvm_trace"), JSON.stringify({ armed: Date.now() + 5 * 60_000 }));
  renderJvmAt(`${BASE}/instrument?${TARGET}&recording=armed`);
  expect(await screen.findByText("recording")).toBeInTheDocument();
  expect(screen.getByText(/recording for 1\.\d+ min · ends in [45](\.\d+)? min/)).toBeInTheDocument();
  expect(screen.queryByText("What instrumenting does")).toBeNull();
  expect(screen.getByRole("link", { name: "Open full run" })).toHaveAttribute("href", "/?run=armed");
  fireEvent.click(screen.getByRole("button", { name: "Stop and restore" }));
  await waitFor(() => expect(calls.traces.filter(request => request.method === "DELETE").map(request => request.url)).toEqual(["/api/traces/armed"]));
});

it("shows a capture that is still armed after a reload, without the recording in the URL", async () => {
  stubCaptureAgent(AGENT, { ...status(true), ...lookups }, { runs: [recording("older", AGENT, "jvm_trace", "succeeded"), recording("armed", AGENT)] });
  renderJvmAt(`${BASE}/instrument?${TARGET}`);
  expect(await screen.findByRole("button", { name: "Stop and restore" })).toBeInTheDocument();
  expect(screen.queryByText("What instrumenting does")).toBeNull();
  expect(screen.getByRole("combobox", { name: /Recorded capture/ })).toHaveValue("armed");
  expect(search().has("recording")).toBe(false);
});

it("sends the root-call filters from the instrument form and blocks a match it cannot evaluate", async () => {
  const calls = stubCaptureAgent(AGENT, { ...status(true), ...lookups }, { started: recording("filtered", AGENT) });
  renderJvmAt(`${BASE}/instrument?class=example.Worker&method=compute&loader=12ab`);
  await consentToInstrument();
  fireEvent.change(await screen.findByLabelText("Minimum cost"), { target: { value: "250ms" } });
  fireEvent.click(screen.getByRole("button", { name: "Add value match" }));
  const match = screen.getByRole("group", { name: "Match 1" });
  fireEvent.change(within(match).getByLabelText("Text"), { target: { value: "SubmitTask" } });
  fireEvent.click(screen.getByLabelText("Arguments"));
  expect(await screen.findByText(/record arguments/)).toBeInTheDocument();
  const start = screen.getByRole("button", { name: "Instrument method" });
  expect(start).toBeDisabled();
  fireEvent.click(screen.getByLabelText("Arguments"));
  await waitFor(() => expect(start).toBeEnabled());
  fireEvent.click(start);
  await waitFor(() => expect(starts(calls)).toHaveLength(1));
  expect(starts(calls)[0]!.body).toMatchObject({ traces: { jvm_trace: { minCost: "250ms", match: [{ on: "arg", op: "equals", value: "SubmitTask", index: 0 }] } } });
});

it("refuses a capture duration that is not a Go duration", async () => {
  const calls = stubCaptureAgent(AGENT, { ...status(true), ...lookups }, { started: recording("late", AGENT) });
  renderJvmAt(`${BASE}/instrument?${TARGET}`);
  await consentToInstrument();
  fireEvent.change(await screen.findByLabelText(/Capture duration/), { target: { value: "five minutes" } });
  expect(await screen.findByText(/Invalid duration "five minutes"/)).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Instrument method" })).toBeDisabled();
  expect(starts(calls)).toEqual([]);
});

it("warns when several loaders define the class and no concrete loader is chosen", async () => {
  stubCaptureAgent(AGENT, { ...status(true), "jvm.loaders": lookups["jvm.loaders"], "jvm.classes": { total: 2, offset: 0, limit: 100, classes: [{ name: "example.Worker", loader: "12ab" }, { name: "example.Worker", loader: "34cd" }] } });
  renderJvmAt(`${BASE}/instrument?class=example.Worker&method=compute`);
  expect(await screen.findByText("Ambiguous class")).toBeInTheDocument();
  expect(screen.getByText(/Select a concrete loader before instrumenting/)).toBeInTheDocument();
});

it("records the MBean handed off from JMX, arms a notification capture without a mutation gate and stops one restored from its URL", async () => {
  const existing = recording("existing", AGENT, "jvm_notifications");
  const calls = stubCaptureAgent(AGENT, { ...status(false), "jvm.notifications.list": [] }, { runs: [existing], started: existing });
  renderJvmAt(`${BASE}/notifications?objectName=example:type=Publisher&recording=existing`);
  expect(await screen.findByLabelText(MBEAN_LABEL)).toHaveValue("example:type=Publisher");
  fireEvent.change(screen.getByLabelText("Notification type prefixes"), { target: { value: "example.created, example.changed" } });
  fireEvent.click(screen.getByRole("button", { name: "Arm recording" }));
  await waitFor(() => expect(starts(calls)).toHaveLength(1));
  expect(starts(calls)[0]!.body).toEqual({ duration: "5m", traces: { jvm_notifications: { enabled: true, target: { seam: "agent", agent: AGENT }, mbean: "example:type=Publisher", types: ["example.created", "example.changed"], capacity: 500 } } });
  fireEvent.click(await screen.findByRole("button", { name: "Stop recording" }));
  await waitFor(() => expect(calls.traces.filter(request => request.method === "DELETE").map(request => request.url)).toEqual(["/api/traces/existing"]));
});

it("keeps typing in the notification form in the URL and refuses an out-of-range buffer", async () => {
  const calls = stubCaptureAgent(AGENT, { ...status(true), "jvm.notifications.list": [] });
  renderJvmAt(`${BASE}/notifications`);
  const mbean = await screen.findByLabelText(MBEAN_LABEL);
  expect(mbean).toHaveValue("java.lang:type=GarbageCollector,*");
  fireEvent.change(mbean, { target: { value: "example:type=Cache" } });
  await waitFor(() => expect(search().get("mbean")).toBe("example:type=Cache"));
  fireEvent.change(screen.getByLabelText(/Buffer capacity/), { target: { value: "50001" } });
  expect(screen.getByRole("button", { name: "Arm recording" })).toBeDisabled();
  expect(starts(calls)).toEqual([]);
});

it("lists the active notification subscribers with their queue pressure", async () => {
  stubCaptureAgent(AGENT, { ...status(true), "jvm.notifications.list": [{ id: "s1", mbean: "java.lang:type=GarbageCollector,name=G1", queued: 3, dropped: 7, active: true }] });
  renderJvmAt(`${BASE}/notifications`);
  expect(await screen.findByText("java.lang:type=GarbageCollector,name=G1")).toBeInTheDocument();
  expect(screen.getByText("7")).toBeInTheDocument();
});

it("shows only this JVM's recorded traces and keeps the filters visible with no matching rows", async () => {
  stubCaptureAgent(AGENT, { ...status(true), "jvm.probes.list": { keys: [] } }, { runs: [recording("demo-capture", AGENT, "jvm_trace", "succeeded"), recording("other-capture", "java/other", "jvm_trace", "succeeded")] });
  renderJvmAt(`${BASE}/traces`);
  expect(await screen.findByRole("button", { name: "Open recording demo-capture" })).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Open recording other-capture" })).not.toBeInTheDocument();
  fireEvent.change(screen.getByLabelText("Filter recordings"), { target: { value: "no-match" } });
  expect(await screen.findByText("No recordings match this JVM and these filters")).toBeInTheDocument();
  expect(screen.getByRole("combobox", { name: "Recording state" })).toBeInTheDocument();
  expect(search().get("recordingFilter")).toBe("no-match");
});

it("filters recordings by state, keeping the choice in the URL", async () => {
  stubCaptureAgent(AGENT, { ...status(true), "jvm.probes.list": { keys: [] } }, { runs: [recording("done", AGENT, "jvm_trace", "succeeded"), recording("broken", AGENT, "jvm_trace", "failed")] });
  renderJvmAt(`${BASE}/traces`);
  await screen.findByRole("button", { name: "Open recording done" });
  fireEvent.focus(screen.getByRole("combobox", { name: "Recording state" }));
  fireEvent.mouseDown(screen.getByRole("option", { name: "failed" }));
  await waitFor(() => expect(screen.queryByRole("button", { name: "Open recording done" })).toBeNull());
  expect(screen.getByRole("button", { name: "Open recording broken" })).toBeInTheDocument();
  expect(search().get("recordingState")).toBe("failed");
});

it("selects a recording as a history entry, so Back restores the previous selection", async () => {
  stubCaptureAgent(AGENT, { ...status(true), "jvm.probes.list": { keys: [] } }, { runs: [recording("one", AGENT, "jvm_trace", "succeeded"), recording("two", AGENT, "jvm_trace", "succeeded")] });
  renderJvmAt(`${BASE}/traces`);
  fireEvent.click(await screen.findByRole("button", { name: "Open recording one" }));
  await waitFor(() => expect(search().get("recording")).toBe("one"));
  fireEvent.click(screen.getByRole("button", { name: "Open recording two" }));
  await waitFor(() => expect(search().get("recording")).toBe("two"));
  window.history.back();
  await waitFor(() => expect(search().get("recording")).toBe("one"));
  expect(screen.getByRole("row", { name: /one/ })).toHaveAttribute("aria-selected", "true");
  expect(screen.getByRole("row", { name: /two/ })).not.toHaveAttribute("aria-selected", "true");
});

it("reads runtime probes of an instrumented JVM, and previews the one chosen", async () => {
  const calls = stubCaptureAgent(AGENT, { ...status(true), "jvm.probes.list": { keys: [{ key: "probe-1", owners: ["a"], frozen: false, dropped: 2 }] }, "jvm.probes.read": { events: [] } });
  renderJvmAt(`${BASE}/traces`);
  fireEvent.click(await screen.findByText("probe-1"));
  await waitFor(() => expect(search().get("key")).toBe("probe-1"));
  await waitFor(() => expect(calls.find(call => call.operation === "jvm.probes.read")).toEqual({ operation: "jvm.probes.read", params: { key: "probe-1", since: 0, limit: 100 }, allowMutation: false }));
  expect(calls.find(call => call.operation === "jvm.probes.list")).toEqual({ operation: "jvm.probes.list", params: {}, allowMutation: false });
});

it("does not ask a JVM without instrumentation for its probes, and says why", async () => {
  const calls = stubCaptureAgent(AGENT, { ...status(true, false), "jvm.probes.list": { keys: [] } }, { runs: [recording("demo-capture", AGENT, "jvm_trace", "succeeded")] });
  renderJvmAt(`${BASE}/traces`);
  expect(await screen.findByText("Runtime probes needs instrumentation")).toBeInTheDocument();
  expect(await screen.findByRole("button", { name: "Open recording demo-capture" })).toBeInTheDocument();
  await new Promise(resolve => setTimeout(resolve, 100));
  expect(operations(calls).filter(operation => operation !== "jvm.status")).toEqual([]);
});

it("names a failed recording list with a Retry that refreshes it", async () => {
  const calls = stubCaptureAgent(AGENT, { ...status(true), "jvm.probes.list": { keys: [] } });
  const failing = vi.fn(async () => new Response("traces store unreadable", { status: 500 }));
  const agentFetch = globalThis.fetch;
  vi.stubGlobal("fetch", vi.fn((url: string, options?: RequestInit) => url === "/api/traces?kind=jvm_trace&limit=0" ? failing() : agentFetch(url, options)));
  renderJvmAt(`${BASE}/traces`);
  expect(await screen.findByText("Recordings unavailable")).toBeInTheDocument();
  expect(operations(calls)).toContain("jvm.status");
  fireEvent.click(screen.getAllByRole("button", { name: "Retry" })[0]!);
  await waitFor(() => expect(failing.mock.calls.length).toBeGreaterThan(1));
});
