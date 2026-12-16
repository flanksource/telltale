import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { stubRoute } from "./captureTestkit";
import { agentStub, mutations, renderJvmAt } from "./testAgent";

afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals(); window.history.replaceState(null, "", "/"); });

const AGENT = "java/test";
const SNAPSHOT = `/jvm/${encodeURIComponent(AGENT)}/snapshot`;
const stubAgent = agentStub(AGENT);
const attached = { "jvm.status": { allowMutation: false, instrumentation: true, patches: [] } };
const agentOperations = (calls: { operation: string }[]) => calls.map(call => call.operation).filter(operation => operation !== "jvm.status");

it("keeps expensive collectors opt-in and exposes partial downloads", async () => {
  stubAgent(attached);
  const requests = stubRoute("/api/v1/jvm/snapshot", () => new Response(new Blob(["zip"]), { headers: { "X-Telltale-Snapshot-Status": "partial" } }));
  URL.createObjectURL = vi.fn().mockReturnValue("blob:snapshot");
  URL.revokeObjectURL = vi.fn();
  renderJvmAt(SNAPSHOT);
  expect(await screen.findByLabelText("Include JFR profiling")).not.toBeChecked();
  expect(screen.getByLabelText("Include heap histogram")).not.toBeChecked();
  fireEvent.click(screen.getByRole("button", { name: "Create support bundle" }));
  expect(await screen.findByText("Partial bundle")).toBeInTheDocument();
  expect(requests.map(request => request.body)).toEqual([{ agent: AGENT, heapHistogram: false }]);
  expect(screen.getByRole("link", { name: "Download support ZIP" })).toHaveAttribute("href", "blob:snapshot");
});

it("keeps the JFR and histogram choices in the URL, warns about the heap walk and cancels the collection request", async () => {
  stubAgent(attached);
  stubRoute("/api/v1/jvm/snapshot", (_request, options) => new Promise<Response>((_resolve, reject) => options!.signal!.addEventListener("abort", () => reject(new DOMException("Aborted", "AbortError")))));
  renderJvmAt(SNAPSHOT);
  fireEvent.click(await screen.findByLabelText("Include JFR profiling"));
  expect(screen.getByLabelText("Recording duration")).toHaveValue("30s");
  fireEvent.click(screen.getByLabelText("Include heap histogram"));
  expect(screen.getByText("Heap inspection may pause the JVM")).toBeInTheDocument();
  expect(new URLSearchParams(window.location.search).get("snapshotJfr")).toBe("true");
  expect(new URLSearchParams(window.location.search).get("snapshotHistogram")).toBe("true");
  fireEvent.click(screen.getByRole("button", { name: "Create support bundle" }));
  fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));
  expect(await screen.findByText("Snapshot cancelled.")).toBeInTheDocument();
});

it("refuses a JFR duration over five minutes before asking the server", async () => {
  stubAgent(attached);
  const requests = stubRoute("/api/v1/jvm/snapshot", () => new Response(new Blob(["zip"])));
  renderJvmAt(`${SNAPSHOT}?snapshotJfr=true&snapshotDuration=10m`);
  expect(await screen.findByText("Enter a positive duration, such as 30s (maximum 5m).")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Create support bundle" })).toBeDisabled();
  expect(requests).toEqual([]);
});

it("names a failed collection with its message", async () => {
  stubAgent(attached);
  stubRoute("/api/v1/jvm/snapshot", () => new Response("collector crashed", { status: 500 }));
  renderJvmAt(SNAPSHOT);
  fireEvent.click(await screen.findByRole("button", { name: "Create support bundle" }));
  expect(await screen.findByText("Snapshot failed")).toBeInTheDocument();
  expect((await screen.findAllByText(/collector crashed/)).length).toBeGreaterThan(0);
});

it("does not warn about attaching on a JVM that is instrumented", async () => {
  stubAgent(attached);
  renderJvmAt(SNAPSHOT);
  expect(await screen.findByRole("button", { name: "Create support bundle" })).toBeEnabled();
  expect(screen.queryByText("Creating the bundle attaches instrumentation")).toBeNull();
});

it("says creating the bundle attaches instrumentation to a JVM without it, and waits for an explicit tick before the server is asked", async () => {
  const calls = stubAgent({ "jvm.status": { allowMutation: true, instrumentation: false } });
  const requests = stubRoute("/api/v1/jvm/snapshot", () => new Response(new Blob(["zip"])));
  URL.createObjectURL = vi.fn().mockReturnValue("blob:snapshot");
  renderJvmAt(SNAPSHOT);
  expect(await screen.findByText("Creating the bundle attaches instrumentation")).toBeInTheDocument();
  expect(screen.getByText(/loads the Telltale agent into the running JVM/)).toBeInTheDocument();
  expect(screen.queryByText(/configured read-only/)).toBeNull();
  const create = screen.getByRole("button", { name: "Create support bundle" });
  expect(create).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox", { name: "Load the instrumentation agent into this JVM" }));
  expect(create).toBeEnabled();
  fireEvent.click(create);
  await waitFor(() => expect(requests.map(request => request.body)).toEqual([{ agent: AGENT, heapHistogram: false }]));
  expect(agentOperations(calls)).toEqual([]);
  expect(mutations(calls)).toEqual([]);
});

it("still creates a bundle on a read-only JVM without instrumentation, after saying that the agent is read-only and this attaches anyway", async () => {
  stubAgent({ "jvm.status": { allowMutation: false, instrumentation: false } });
  const requests = stubRoute("/api/v1/jvm/snapshot", () => new Response(new Blob(["zip"])));
  URL.createObjectURL = vi.fn().mockReturnValue("blob:snapshot");
  renderJvmAt(SNAPSHOT);
  expect(await screen.findByText(/configured read-only/)).toBeInTheDocument();
  expect(screen.getByText(/still attaches instrumentation/)).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Create support bundle" })).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox", { name: "Load the instrumentation agent into this JVM" }));
  fireEvent.click(screen.getByRole("button", { name: "Create support bundle" }));
  await waitFor(() => expect(requests).toHaveLength(1));
  expect(await screen.findByRole("link", { name: "Download support ZIP" })).toBeInTheDocument();
});

it("keeps the two optional collectors on separate lines", async () => {
  stubAgent(attached);
  renderJvmAt(SNAPSHOT);
  const jfr = await screen.findByLabelText("Include JFR profiling");
  const histogram = screen.getByLabelText("Include heap histogram");
  const group = jfr.closest(".flex-col");
  expect(group).not.toBeNull();
  expect(group).toBe(histogram.closest(".flex-col"));
  expect(group).toHaveClass("gap-3");
});

it.each([["a complete bundle", {}], ["a partial bundle", { "X-Telltale-Snapshot-Status": "partial" }]])("reads the status again once %s is collected, because collecting attaches instrumentation", async (_, headers) => {
  let instrumented = false;
  const calls = stubAgent({ "jvm.status": () => ({ allowMutation: false, instrumentation: instrumented, ...(instrumented ? { patches: [] } : {}) }) });
  stubRoute("/api/v1/jvm/snapshot", () => { instrumented = true; return new Response(new Blob(["zip"]), { headers }); });
  URL.createObjectURL = vi.fn().mockReturnValue("blob:snapshot");
  URL.revokeObjectURL = vi.fn();
  renderJvmAt(SNAPSHOT);
  fireEvent.click(await screen.findByLabelText("Load the instrumentation agent into this JVM"));
  const statusReads = () => calls.filter(call => call.operation === "jvm.status").length;
  const before = statusReads();
  fireEvent.click(screen.getByRole("button", { name: "Create support bundle" }));
  await screen.findByRole("link", { name: "Download support ZIP" });
  await waitFor(() => expect(statusReads()).toBeGreaterThan(before));
  await waitFor(() => expect(screen.queryByLabelText("Load the instrumentation agent into this JVM")).toBeNull());
});
