import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { errorCardOf } from "../test/errorCard";
import { agentStub, mutations, renderJvmAt } from "./testAgent";

vi.mock("./SourceEditor", () => ({ SourceEditor: ({ value, onChange }: { value: string; onChange: (value: string) => void }) => <label>Source<textarea value={value} onChange={event => onChange(event.target.value)} /></label> }));

vi.mock("../monaco/MonacoHost", () => ({ default: ({ children }: { children: React.ReactNode }) => <>{children}</> }));

afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks(); vi.unstubAllGlobals(); window.history.replaceState(null, "", "/"); });

/** The next status poll: the page's status is stale after its freshness window, and regaining focus refetches stale queries. Only the clock is faked. */
function pollAgain() {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(Date.now() + 60_000);
  window.dispatchEvent(new Event("visibilitychange"));
}

const AGENT = "java/test";
const stubAgent = agentStub(AGENT);
const BASE = `/jvm/${encodeURIComponent(AGENT)}`;
const SLUGS = ["dashboard", "threads", "heap", "mbeans", "classes", "logging", "expressions", "instrument", "traces", "notifications", "patches", "extensions", "snapshot", "operations"];
const LABELS = ["Dashboard", "Threads", "Heap", "MBeans", "Classes", "Logging", "Expressions", "Instrument", "Traces", "Notifications", "Patches", "Extensions", "Snapshot", "Operations"];
const status = (allowMutation: boolean, patches: unknown[] = []) => ({ "jvm.status": { allowMutation, instrumentation: true, patches } });
const javaAgent = (agentId: string) => ({ agentId, group: "g", resource: {}, connected: true, service: agentId, runtime: { lang: "java", version: "21" }, labels: {}, probes: [] });
const catalogEntry = (name: string, title: string, mutates: boolean, properties: Record<string, unknown>) => ({ name, title, description: "", mutates, paramsSchema: { type: "object", properties }, resultSchema: { type: "object" } });
const patchesCalls = (calls: { operation: string }[]) => calls.filter(call => call.operation === "jvm.classes.patches");

describe("page chrome", () => {
  it("opens the dashboard among fourteen icon tabs with breadcrumb, switcher, status and the arm link", async () => {
    stubAgent(status(true), { "/api/agents": [javaAgent(AGENT)] });
    renderJvmAt(BASE);
    const tabs = await screen.findAllByRole("tab");
    expect(tabs.map(tab => tab.textContent)).toEqual(LABELS);
    expect(tabs.every(tab => tab.querySelector("svg"))).toBe(true);
    expect(screen.getByRole("tab", { name: "Dashboard" })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("link", { name: "Agents" })).toHaveAttribute("href", "/agents");
    expect(screen.getByRole("combobox", { name: "JVM agent" })).toHaveValue(AGENT);
    expect(await screen.findByText("Runtime changes enabled")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Arm capture" })).toHaveAttribute("href", `/arm/${encodeURIComponent(AGENT)}`);
  });

  it.each(SLUGS)("shows breadcrumb, switcher, status and the patch callout above the %s tab", async slug => {
    stubAgent(status(true, [{ class: "example.A", loader: "app", patched: true, leaseExpiresAt: Date.now() + 60_000 }]), { "/api/agents": [javaAgent(AGENT)] });
    renderJvmAt(`${BASE}/${slug}`);
    expect(await screen.findByRole("link", { name: "Agents" })).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "JVM agent" })).toHaveValue(AGENT);
    expect(await screen.findByText("Runtime changes enabled")).toBeInTheDocument();
    expect(await screen.findByText(/1 class runs modified bytecode in this JVM\./)).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: new RegExp(`^${LABELS[SLUGS.indexOf(slug)]!}`) })).toHaveAttribute("aria-selected", "true");
  });

  it("gives the status bar the whole row of the actions slot, so its error cannot be squeezed", async () => {
    stubAgent(status(true));
    renderJvmAt(BASE);
    expect((await screen.findByText("Runtime changes enabled")).closest(".basis-full")).not.toBeNull();
  });

  it("switches to another Java agent on the current tab, then talks only to that agent", async () => {
    const other = agentStub(AGENT, "java/other");
    const calls = other(status(true), { "/api/agents": [javaAgent(AGENT), javaAgent("java/other"), { ...javaAgent("go/svc"), runtime: { lang: "go", version: "1.22" } }] });
    renderJvmAt(`${BASE}/logging`);
    fireEvent.click(await screen.findByRole("combobox", { name: "JVM agent" }));
    expect(await screen.findByRole("option", { name: "java/other" })).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: "go/svc" })).toBeNull();
    fireEvent.mouseDown(screen.getByRole("option", { name: "java/other" }));
    await waitFor(() => expect(window.location.pathname).toBe("/jvm/java%2Fother/logging"));
    await waitFor(() => expect(calls.byAgent["java/other"]?.map(call => call.operation)).toContain("jvm.status"));
    expect(screen.getByRole("combobox", { name: "JVM agent" })).toHaveValue("java/other");
    expect(calls.elsewhere).toEqual([]);
  });

  it("names a failed agent list with a Retry instead of silently shrinking the switcher", async () => {
    stubAgent(status(true), { "/api/agents": () => new Response("agents unavailable", { status: 500 }) });
    renderJvmAt(`${BASE}/logging`);
    expect(await screen.findByText("Agent list unavailable")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Retry" }).length).toBeGreaterThan(0);
    expect(screen.getByRole("combobox", { name: "JVM agent" })).toHaveValue(AGENT);
  });

  it("opens a tab on click and drops the previous tab's params, as one history entry", async () => {
    const calls = stubAgent({ ...status(true), "jvm.logging.list": [] });
    renderJvmAt(`${BASE}/threads?thread=3&q=x`);
    const push = vi.spyOn(window.history, "pushState");
    fireEvent.click(await screen.findByRole("tab", { name: "Logging" }));
    await waitFor(() => expect(window.location.pathname + window.location.search).toBe(`${BASE}/logging`));
    await waitFor(() => expect(calls.map(call => call.operation)).toContain("jvm.logging.list"));
    expect(push).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("tab", { name: "Logging" })).toHaveAttribute("aria-selected", "true");
  });

  it("keeps the page mounted through the route boundary across tab switches: the activated tab keeps focus and its node, and status is not read again", async () => {
    const calls = stubAgent({ ...status(true), "jvm.logging.list": [] });
    renderJvmAt(`${BASE}/threads`);
    const statusCalls = () => calls.filter(call => call.operation === "jvm.status").length;
    const tablist = await screen.findByRole("tablist");
    await screen.findByText("Runtime changes enabled");
    const readsBefore = statusCalls();
    for (const label of ["Logging", "Patches", "Threads", "Logging", "Operations"]) {
      const tab = screen.getByRole("tab", { name: new RegExp(`^${label}`) });
      tab.focus();
      fireEvent.click(tab);
      await waitFor(() => expect(tab).toHaveAttribute("aria-selected", "true"));
      expect(document.activeElement).toBe(tab);
      expect(screen.getByRole("tablist")).toBe(tablist);
    }
    expect(statusCalls()).toBe(readsBefore);
  });

  it("does nothing when the active tab is clicked again, keeping its URL state", async () => {
    stubAgent({ ...status(true), "jvm.logging.list": [{ name: "", level: "INFO", parent: null }] });
    renderJvmAt(`${BASE}/logging?q=root`);
    await screen.findByRole("textbox", { name: "Filter loggers" });
    const push = vi.spyOn(window.history, "pushState");
    fireEvent.click(screen.getByRole("tab", { name: "Logging" }));
    expect(push).not.toHaveBeenCalled();
    expect(window.location.pathname + window.location.search).toBe(`${BASE}/logging?q=root`);
  });

  it("shows a not-found state inside the page for an operation-name slug, without aliasing it", async () => {
    stubAgent(status(true));
    renderJvmAt(`${BASE}/jvm.jmx.search`);
    expect(await screen.findByText("There is no JVM diagnostics tab named jvm.jmx.search.")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Open the dashboard" })).toHaveAttribute("href", `${BASE}/dashboard`);
    expect(screen.getByRole("link", { name: "Agents" })).toBeInTheDocument();
    expect(screen.queryAllByRole("tab")).toHaveLength(0);
  });

  it("sends an AbortSignal with the reads the shared surfaces make", async () => {
    const calls = stubAgent(status(true));
    renderJvmAt(BASE);
    await screen.findByText("Runtime changes enabled");
    const read = calls.findIndex(call => call.operation === "jvm.status");
    expect(calls.signals[read]).toBeInstanceOf(AbortSignal);
  });
});

describe("a status read that fails", () => {
  const unavailable = () => new Response("agent has no such target", { status: 400 });

  it("shows one page-level error with Retry instead of the workspace, and asks nothing else of the JVM", async () => {
    let healthy = false;
    const calls = stubAgent({ "jvm.status": () => healthy ? { allowMutation: true, instrumentation: false } : unavailable(), "jvm.threads": { sampledMs: 200, cpuTimeEnabled: true, deadlocked: [], threads: [] } });
    renderJvmAt(`${BASE}/threads`);
    expect(await screen.findByText("Cannot read this JVM's status")).toBeInTheDocument();
    expect(screen.getAllByText(/agent has no such target/).length).toBeGreaterThan(0);
    expect(screen.queryByText("Patch register unavailable")).toBeNull();
    expect(screen.queryByText("Threads unavailable")).toBeNull();
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    expect(screen.queryAllByRole("tab")).toHaveLength(0);
    expect(screen.queryByText("Runtime changes enabled")).toBeNull();
    expect(screen.getByRole("link", { name: "Agents" })).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "JVM agent" })).toHaveValue(AGENT);
    expect(screen.getByRole("link", { name: "Arm capture" })).toBeInTheDocument();
    await new Promise(resolve => setTimeout(resolve, 300));
    expect(calls.map(call => call.operation)).toEqual(["jvm.status"]);
    healthy = true;
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findAllByRole("tab")).toHaveLength(14);
    expect(screen.queryByText("Cannot read this JVM's status")).toBeNull();
  });
});

describe("patch register", () => {
  const patch = (name: string, leaseExpiresAt: number) => ({ class: name, loader: "app", patched: true, leaseExpiresAt });

  it("warns above the tabs and counts patched classes on the Patches tab, from jvm.status alone", async () => {
    const calls = stubAgent(status(true, [patch("example.A", Date.now() + 60_000), { class: "example.B", loader: "app", patched: false, leaseExpiresAt: 0 }]));
    renderJvmAt(`${BASE}/logging`);
    expect(await screen.findByText(/1 class runs modified bytecode in this JVM\./)).toBeInTheDocument();
    expect(screen.getByText("Patched bytecode")).toBeInTheDocument();
    expect(screen.queryByText(/without a lease/)).toBeNull();
    expect(screen.getByRole("link", { name: "Review patches" })).toHaveAttribute("href", `${BASE}/patches`);
    await waitFor(() => expect(screen.getByRole("tab", { name: /Patches/ })).toHaveTextContent("1"));
    expect(patchesCalls(calls)).toEqual([]);
  });

  it("escalates when a patch has no lease: the agent sends leaseExpiresAt 0 for a patch nothing will undo", async () => {
    stubAgent(status(true, [patch("example.A", 0), patch("example.B", Date.now() + 60_000)]));
    renderJvmAt(`${BASE}/logging`);
    expect(await screen.findByText(/2 classes run modified bytecode in this JVM, 1 without a lease that would restore it\./)).toBeInTheDocument();
    expect(screen.getByText("Patch without a lease")).toBeInTheDocument();
    expect(screen.queryByText("Patched bytecode")).toBeNull();
  });

  it("is absent when nothing is patched", async () => {
    stubAgent(status(true));
    renderJvmAt(`${BASE}/logging`);
    await screen.findByRole("tab", { name: "Patches" });
    await waitFor(() => expect(screen.queryByText(/modified bytecode/)).toBeNull());
    expect(screen.getByRole("tab", { name: "Patches" })).not.toHaveTextContent(/\d/);
  });

  /** The page still has its status bar and all tabs; the patch callout area alone reports the register, with its cause and its own Retry. */
  async function expectRegisterUnavailable(cause: string) {
    const alert = (await screen.findAllByRole("alert")).find(candidate => candidate.textContent?.includes("Patch register unavailable"));
    expect(alert).toBeDefined();
    expect(alert).toHaveTextContent(cause);
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    expect(screen.queryByText("Cannot read this JVM's status")).toBeNull();
    expect(await screen.findByText("Runtime changes enabled")).toBeInTheDocument();
    expect(screen.getAllByRole("tab")).toHaveLength(14);
    expect(screen.getByRole("tab", { name: "Patches" })).not.toHaveTextContent(/\d/);
    return errorCardOf(alert!);
  }

  it("names an instrumented status that carries no patch register instead of showing it as empty", async () => {
    stubAgent({ "jvm.status": { allowMutation: true, instrumentation: true } });
    renderJvmAt(`${BASE}/logging`);
    const card = await expectRegisterUnavailable("jvm.status reported instrumentation without its patches");
    expect(within(card).getByRole("button", { name: "Retry" })).toBeInTheDocument();
  });

  it("names a status that does not report instrumentation, which cannot tell an empty register from a missing one", async () => {
    stubAgent({ "jvm.status": { allowMutation: true } });
    renderJvmAt(`${BASE}/logging`);
    const card = await expectRegisterUnavailable("jvm.status does not report instrumentation, so the patch register cannot be read");
    expect(within(card).getByRole("button", { name: "Retry" })).toBeInTheDocument();
  });

  it("fails only the patch register for a malformed patch list: the status bar and tabs stay, the callout area names the cause, and its Retry reads the register again", async () => {
    let healthy = false;
    const calls = stubAgent({ "jvm.status": () => ({ allowMutation: true, instrumentation: true, patches: healthy ? [{ class: "example.A", loader: "app", patched: true, leaseExpiresAt: Date.now() + 60_000 }] : "none" }) });
    renderJvmAt(`${BASE}/logging`);
    const card = await expectRegisterUnavailable("jvm.status: expected patches to be an array");
    const reads = () => calls.filter(call => call.operation === "jvm.status").length;
    const before = reads();
    healthy = true;
    fireEvent.click(within(card).getByRole("button", { name: "Retry" }));
    expect(await screen.findByText(/1 class runs modified bytecode in this JVM\./)).toBeInTheDocument();
    expect(reads()).toBeGreaterThan(before);
    expect(screen.queryByText("Patch register unavailable")).toBeNull();
    expect(screen.getByRole("tab", { name: /Patches/ })).toHaveTextContent("1");
  });

  it("keeps the mutation gate open for a malformed patch list, because allowMutation comes from the status read alone", async () => {
    const groovy = catalogEntry("jvm.groovy.eval", "Groovy", true, { source: { type: "string", title: "Source" } });
    const calls = stubAgent({ "jvm.status": { allowMutation: true, instrumentation: true, patches: "none" }, "jvm.groovy.eval": { value: 14, stdout: "hello" } }, { [`/api/agents/${encodeURIComponent(AGENT)}/catalog`]: [groovy] });
    renderJvmAt(`${BASE}/operations?op=jvm.groovy.eval`);
    const run = await screen.findByRole("button", { name: "Run script" });
    fireEvent.change(screen.getByLabelText(/Source/), { target: { value: "return 14" } });
    await waitFor(() => expect(screen.getByLabelText("Allow this operation to change the JVM")).toBeEnabled());
    expect(screen.queryByText(/Runtime mutations are disabled for this agent/)).toBeNull();
    fireEvent.click(screen.getByLabelText("Allow this operation to change the JVM"));
    fireEvent.click(run);
    expect(await screen.findByText("hello")).toBeInTheDocument();
    expect(mutations(calls)).toEqual([{ operation: "jvm.groovy.eval", params: { source: "return 14" }, allowMutation: true }]);
  });

  it.each(["dashboard", "classes", "patches", "logging"])("never sends jvm.classes.patches on an uninstrumented JVM (%s tab)", async slug => {
    const calls = stubAgent({ "jvm.status": { allowMutation: true, instrumentation: false }, "jvm.logging.list": [] });
    renderJvmAt(`${BASE}/${slug}`);
    await screen.findByText("Instrumentation not attached");
    await new Promise(resolve => setTimeout(resolve, 150));
    expect(patchesCalls(calls)).toEqual([]);
    expect(screen.queryByText(/modified bytecode/)).toBeNull();
  });

  it("shows an empty register on the Patches tab of an uninstrumented JVM", async () => {
    stubAgent({ "jvm.status": { allowMutation: true, instrumentation: false } });
    renderJvmAt(`${BASE}/patches`);
    expect(await screen.findByText(/Nothing has been patched/)).toBeInTheDocument();
  });
});

describe("status polling", () => {
  it("makes one jvm.status call per poll for the status bar, the callout and the tab count together", async () => {
    const calls = stubAgent(status(true, [{ class: "example.A", loader: "app", patched: true, leaseExpiresAt: 0 }]));
    renderJvmAt(`${BASE}/logging`);
    await screen.findByText(/1 class runs modified bytecode/);
    await new Promise(resolve => setTimeout(resolve, 200));
    const statusCalls = () => calls.filter(call => call.operation === "jvm.status").length;
    expect(statusCalls()).toBe(1);
    pollAgain();
    await waitFor(() => expect(statusCalls()).toBe(2));
    await new Promise(resolve => setTimeout(resolve, 200));
    expect(statusCalls()).toBe(2);
    expect(patchesCalls(calls)).toEqual([]);
  });
});

describe("operations tab", () => {
  const groovy = catalogEntry("jvm.groovy.eval", "Groovy", true, { source: { type: "string", title: "Source" } });
  const catalog = (...entries: unknown[]) => ({ [`/api/agents/${encodeURIComponent(AGENT)}/catalog`]: entries });

  it("sends a mutating operation only after the consent box, with the mutation flag set", async () => {
    const calls = stubAgent({ ...status(true), "jvm.groovy.eval": { value: 14, stdout: "hello" } }, catalog(groovy));
    renderJvmAt(`${BASE}/operations?op=jvm.groovy.eval`);
    const run = await screen.findByRole("button", { name: "Run script" });
    expect(run).toBeDisabled();
    fireEvent.change(screen.getByLabelText(/Source/), { target: { value: "return 14" } });
    await waitFor(() => expect(screen.getByLabelText("Allow this operation to change the JVM")).toBeEnabled());
    fireEvent.click(screen.getByLabelText("Allow this operation to change the JVM"));
    fireEvent.click(run);
    expect(await screen.findByText("hello")).toBeInTheDocument();
    expect(mutations(calls)).toEqual([{ operation: "jvm.groovy.eval", params: { source: "return 14" }, allowMutation: true }]);
  });

  it("keeps a mutating operation blocked when the agent reports allowMutation false", async () => {
    const calls = stubAgent(status(false), catalog(groovy));
    renderJvmAt(`${BASE}/operations?op=jvm.groovy.eval`);
    await waitFor(() => expect(screen.getByLabelText("Allow this operation to change the JVM")).toBeDisabled());
    expect(await screen.findByText(/Runtime mutations are disabled for this agent/)).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText(/Source/), { target: { value: "return 1" } });
    expect(screen.getByRole("button", { name: "Run script" })).toBeDisabled();
    expect(calls.filter(call => call.operation === "jvm.groovy.eval")).toEqual([]);
  });

  it("previews a patch through the shared compile call as a read, without the lease", async () => {
    const calls = stubAgent({ ...status(true), "jvm.classes.compile": { success: true, diagnostics: [] } }, catalog(catalogEntry("jvm.classes.patch", "Patch", true, { class: { type: "string" }, source: { type: "string" }, leaseSeconds: { type: "integer" } })));
    renderJvmAt(`${BASE}/operations?op=jvm.classes.patch&class=example.Target`);
    fireEvent.change(await screen.findByLabelText("Source"), { target: { value: "class Target {}" } });
    fireEvent.click(screen.getByRole("button", { name: "Compile preview" }));
    await waitFor(() => expect(calls).toContainEqual({ operation: "jvm.classes.compile", params: { class: "example.Target", source: "class Target {}" }, allowMutation: false }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Apply patch" })).toBeDisabled());
    expect(mutations(calls)).toEqual([]);
  });

  it("shows an operation's failure as an error with its message", async () => {
    stubAgent({ ...status(true), "jvm.extensions.list": () => new Response("extension store unreadable", { status: 500 }) }, catalog(catalogEntry("jvm.extensions.list", "List extensions", false, {})));
    renderJvmAt(`${BASE}/operations?op=jvm.extensions.list`);
    fireEvent.click(await screen.findByRole("button", { name: "List extensions" }));
    expect(await screen.findByText("Operation failed")).toBeInTheDocument();
    expect((await screen.findAllByText(/extension store unreadable/)).length).toBeGreaterThan(0);
  });

  it("filters the catalog and records the choice in op and opFilter", async () => {
    stubAgent(status(true), catalog(groovy, catalogEntry("jvm.metrics", "Metrics", false, {})));
    renderJvmAt(`${BASE}/operations`);
    expect(await screen.findByText("Choose an operation to run.")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Filter operations"), { target: { value: "groovy" } });
    expect(new URLSearchParams(window.location.search).get("opFilter")).toBe("groovy");
    fireEvent.click(screen.getByRole("combobox", { name: "Operation" }));
    expect(await screen.findByRole("option", { name: /Groovy/ })).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: /Metrics/ })).toBeNull();
    fireEvent.mouseDown(screen.getByRole("option", { name: /Groovy/ }));
    await waitFor(() => expect(new URLSearchParams(window.location.search).get("op")).toBe("jvm.groovy.eval"));
  });

  it("says so when ?op names an operation the agent does not have", async () => {
    stubAgent(status(true), catalog(groovy));
    renderJvmAt(`${BASE}/operations?op=jvm.nope`);
    expect(await screen.findByText("jvm.nope is not available on this agent.")).toBeInTheDocument();
  });

  it("runs the extension list operation as a read from the generic form", async () => {
    const calls = stubAgent({ ...status(true), "jvm.extensions.list": [{ name: "demo" }] }, catalog(catalogEntry("jvm.extensions.list", "List extensions", false, {})));
    renderJvmAt(`${BASE}/operations?op=jvm.extensions.list`);
    fireEvent.click(await screen.findByRole("button", { name: "List extensions" }));
    await waitFor(() => expect(calls).toContainEqual({ operation: "jvm.extensions.list", params: {}, allowMutation: false }));
    expect(mutations(calls)).toEqual([]);
  });
});

const ATTACHING = ["jvm.loaders", "jvm.classes", "jvm.classes.source", "jvm.classes.bytecode", "jvm.classes.compile", "jvm.classes.patch", "jvm.classes.instrument", "jvm.classes.restore", "jvm.classes.lease", "jvm.classes.patches", "jvm.telemetry"];
const attached = (calls: { operation: string; params: Record<string, unknown> }[]) => calls.filter(call => ATTACHING.includes(call.operation) || (["jvm.groovy.eval", "jvm.ognl.eval"].includes(call.operation) && call.params.loader !== undefined));

describe("an uninstrumented JVM", () => {
  const bare = { "jvm.status": { allowMutation: true, instrumentation: false }, "jvm.logging.list": [] };
  const catalog = (...entries: unknown[]) => ({ [`/api/agents/${encodeURIComponent(AGENT)}/catalog`]: entries });

  it("shows the Classes tab as a state with an Attach action and sends nothing that would attach the agent", async () => {
    const calls = stubAgent(bare);
    renderJvmAt(`${BASE}/classes`);
    expect(await screen.findByText("Classes needs instrumentation")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Attach instrumentation" })).toBeDisabled();
    await new Promise(resolve => setTimeout(resolve, 150));
    expect(attached(calls)).toEqual([]);
    expect(mutations(calls)).toEqual([]);
  });

  it("gates an attaching operation of the Operations tab, so neither it nor its compile preview is sent", async () => {
    const patch = catalogEntry("jvm.classes.patch", "Patch class", true, { class: { type: "string" }, source: { type: "string" } });
    const calls = stubAgent(bare, catalog(patch));
    renderJvmAt(`${BASE}/operations?op=jvm.classes.patch&class=example.Target`);
    expect(await screen.findByText("Patch class needs instrumentation")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Compile preview" })).toBeNull();
    await new Promise(resolve => setTimeout(resolve, 100));
    expect(attached(calls)).toEqual([]);
  });

  it("refuses a script run with a class loader, naming the cause, and never sends it", async () => {
    const groovy = catalogEntry("jvm.groovy.eval", "Groovy", true, { source: { type: "string" }, loader: { type: "string" } });
    const calls = stubAgent({ ...bare, "jvm.groovy.eval": { value: 1 } }, catalog(groovy));
    renderJvmAt(`${BASE}/operations?op=jvm.groovy.eval&loader=app`);
    fireEvent.change(await screen.findByLabelText(/Source/), { target: { value: "return 1" } });
    await waitFor(() => expect(screen.getByLabelText("Allow this operation to change the JVM")).toBeEnabled());
    fireEvent.click(screen.getByLabelText("Allow this operation to change the JVM"));
    fireEvent.click(screen.getByRole("button", { name: "Run script" }));
    expect(await screen.findByText("Operation failed")).toBeInTheDocument();
    expect((await screen.findAllByText(/instrumentation is not attached to this JVM/)).length).toBeGreaterThan(0);
    expect(attached(calls)).toEqual([]);
    expect(calls.filter(call => call.operation === "jvm.groovy.eval")).toEqual([]);
  });

  it("does not ask for class loaders from Expressions, and says why the loader choice is missing", async () => {
    const calls = stubAgent(bare);
    renderJvmAt(`${BASE}/expressions`);
    expect(await screen.findByText("Class loaders unavailable")).toBeInTheDocument();
    expect((await screen.findAllByText(/instrumentation is not attached to this JVM/)).length).toBeGreaterThan(0);
    expect(attached(calls)).toEqual([]);
  });

  it("sends them once the status reports instrumentation attached", async () => {
    let instrumented = false;
    const calls = stubAgent({
      "jvm.status": () => ({ allowMutation: true, instrumentation: instrumented, ...(instrumented ? { patches: [] } : {}) }),
      "jvm.loaders": [{ hash: "app", label: "Application", className: "AppLoader", classCount: 1, kind: "application" }],
      "jvm.classes": { total: 0, offset: 0, limit: 200, classes: [] },
    });
    renderJvmAt(`${BASE}/classes`);
    await screen.findByText("Classes needs instrumentation");
    expect(attached(calls)).toEqual([]);
    instrumented = true;
    pollAgain();
    await waitFor(() => expect(attached(calls).map(call => call.operation)).toEqual(expect.arrayContaining(["jvm.loaders", "jvm.classes"])));
    expect(screen.queryByText("Classes needs instrumentation")).toBeNull();
  });
});

describe("agent client", () => {
  it("reads the runtime status through jvm.status without allowing mutation", async () => {
    const calls = stubAgent(status(true));
    renderJvmAt(BASE);
    expect(await screen.findByText("Runtime changes enabled")).toBeInTheDocument();
    expect(calls.find(call => call.operation === "jvm.status")).toEqual({ operation: "jvm.status", params: {}, allowMutation: false });
  });
});
