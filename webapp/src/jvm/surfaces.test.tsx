import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { agentStub, mutations, renderJvmAt } from "./testAgent";

vi.mock("./SourceEditor", () => ({ SourceEditor: () => null }));
vi.mock("../monaco/MonacoHost", () => ({ default: ({ children }: { children: React.ReactNode }) => <div data-testid="monaco-host">{children}</div> }));

afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals(); window.history.replaceState(null, "", "/"); });

const AGENT = "fixture";
const BASE = `/jvm/${AGENT}`;
const stubAgent = agentStub(AGENT);
const base = (allowMutation = true, patches: unknown[] = []) => ({ "jvm.status": { allowMutation, instrumentation: true, patches } });
const search = () => new URLSearchParams(window.location.search);

const thread = (id: number, name: string) => ({ id, name, state: "RUNNABLE", daemon: true, cpuPercent: 1, cpuTimeMs: 10, lockName: null, lockOwnerId: null, lockOwnerName: null });
const threads = { sampledMs: 200, cpuTimeEnabled: true, deadlocked: [], threads: [thread(21, "alpha-worker"), thread(22, "beta-worker")] };
const stack = (id: number) => ({
  thread: threads.threads.find(item => item.id === id),
  text: `"${id === 21 ? "alpha-worker" : "beta-worker"}" #${id} prio=5\n   java.lang.Thread.State: RUNNABLE\n\tat com.example.orders.PriceCalculator.total(PriceCalculator.java:48)\n\tat java.lang.Thread.run(Thread.java:840)\n`,
  frames: [{ className: "com.example.orders.PriceCalculator", methodName: "total", lineNumber: 48 }],
});
const row = (id: number) => document.querySelector<HTMLElement>(`[data-thread-row="${id}"]`)!;

describe("Threads tab", () => {
  const replies = () => ({ ...base(), "jvm.threads": threads, "jvm.threads.stack": (params: Record<string, unknown>) => stack(params.id as number) });

  it("reads the stack of a selected thread as a read, keeps the selection in the URL and restores it on Back", async () => {
    const calls = stubAgent(replies());
    renderJvmAt(`${BASE}/threads`);
    await screen.findByText(/2 threads/);
    const push = vi.spyOn(window.history, "pushState");
    fireEvent.click(within(row(21)).getByText("alpha-worker"));
    await waitFor(() => expect(search().get("thread")).toBe("21"));
    fireEvent.click(within(row(22)).getByText("beta-worker"));
    await waitFor(() => expect(search().get("thread")).toBe("22"));
    expect(push).toHaveBeenCalledTimes(2);
    expect(calls.filter(call => call.operation === "jvm.threads.stack")).toEqual([
      { operation: "jvm.threads.stack", params: { id: 21 }, allowMutation: false },
      { operation: "jvm.threads.stack", params: { id: 22 }, allowMutation: false },
    ]);
    window.history.back();
    await waitFor(() => expect(search().get("thread")).toBe("21"));
    expect(await screen.findByRole("heading", { name: "alpha-worker" })).toBeInTheDocument();
  });

  it("writes the filter by replacing the history entry, and restores thread and filter on reload", async () => {
    stubAgent(replies());
    renderJvmAt(`${BASE}/threads?thread=22`);
    await screen.findByText(/2 threads/);
    const push = vi.spyOn(window.history, "pushState");
    fireEvent.change(screen.getByLabelText("Filter threads"), { target: { value: "beta" } });
    await waitFor(() => expect(window.location.search).toBe("?thread=22&q=beta"));
    expect(push).not.toHaveBeenCalled();
    expect(await screen.findByRole("heading", { name: "beta-worker" })).toBeInTheDocument();
    expect(row(21)).toBeNull();
  });

  it("links every stack frame to the frame's class and method in Classes", async () => {
    stubAgent(replies());
    renderJvmAt(`${BASE}/threads?thread=21`);
    const link = await screen.findByRole("link", { name: "Open com.example.orders.PriceCalculator in Classes" });
    expect(link).toHaveAttribute("href", `${BASE}/classes?class=com.example.orders.PriceCalculator&method=total`);
  });
});

describe("MBeans tab", () => {
  const objectName = "example:type=Counter";
  const replies = (allowMutation = true) => ({
    ...base(allowMutation),
    "jvm.jmx.search": [objectName],
    "jvm.jmx.info": { objectName, className: "example.Counter", attributes: [{ name: "Count", type: "long", readable: true, writable: false }], operations: [{ name: "reset", returnType: "void", signature: [] }], notifications: [] },
    "jvm.jmx.read": { attributes: [{ name: "Count", value: 7 }] },
    "jvm.jmx.invoke": null,
  });

  it("keeps the selected MBean and tab in the URL, and invokes the exact overload only after consent", async () => {
    const calls = stubAgent(replies());
    renderJvmAt(`${BASE}/mbeans?q=Counter`);
    fireEvent.click(within(await screen.findByRole("treeitem", { name: objectName })).getByText("Counter"));
    await waitFor(() => expect(search().get("mbean")).toBe(objectName));
    fireEvent.click(await within(screen.getByRole("tabpanel", { name: "MBeans" })).findByRole("tab", { name: /Operations/ }));
    await waitFor(() => expect(search().get("view")).toBe("operations"));
    const run = screen.getByRole("button", { name: "Run reset()" });
    expect(run).toBeDisabled();
    expect(mutations(calls)).toEqual([]);
    fireEvent.click(await screen.findByRole("checkbox", { name: "Allow MBean changes" }));
    fireEvent.click(run);
    fireEvent.click(screen.getByRole("button", { name: "Invoke" }));
    await waitFor(() => expect(mutations(calls)).toEqual([{ operation: "jvm.jmx.invoke", params: { objectName, operation: "reset", signature: [], args: [] }, allowMutation: true }]));
  });

  it("restores the previous MBean when Back follows a new selection", async () => {
    const gauge = "example:type=Gauge";
    stubAgent({ ...replies(), "jvm.jmx.search": [objectName, gauge], "jvm.jmx.info": (params: Record<string, unknown>) => ({ objectName: params.objectName, className: "example.Bean", attributes: [], operations: [], notifications: [] }) });
    renderJvmAt(`${BASE}/mbeans?q=example`);
    fireEvent.click(within(await screen.findByRole("treeitem", { name: objectName })).getByText("Counter"));
    await waitFor(() => expect(search().get("mbean")).toBe(objectName));
    fireEvent.click(within(await screen.findByRole("treeitem", { name: gauge })).getByText("Gauge"));
    await waitFor(() => expect(search().get("mbean")).toBe(gauge));
    window.history.back();
    await waitFor(() => expect(search().get("mbean")).toBe(objectName));
    expect(await screen.findByRole("heading", { name: objectName })).toBeInTheDocument();
  });

  it("restores the MBean, tab and filter from the URL and links the notifications tab to a recording", async () => {
    stubAgent(replies());
    renderJvmAt(`${BASE}/mbeans?mbean=${encodeURIComponent(objectName)}&view=notifications&q=Counter`);
    const link = await screen.findByRole("link", { name: "Record notifications from this MBean" });
    expect(link).toHaveAttribute("href", `${BASE}/notifications?objectName=${encodeURIComponent(objectName)}`);
    expect(within(screen.getByRole("tabpanel", { name: "MBeans" })).getByRole("tab", { name: /Notifications/ })).toHaveAttribute("aria-selected", "true");
  });

  it("explains a JVM that refuses mutation and offers no consent box", async () => {
    const calls = stubAgent(replies(false));
    renderJvmAt(`${BASE}/mbeans?mbean=${encodeURIComponent(objectName)}&view=operations`);
    expect(await screen.findByText(/Runtime changes are disabled for this JVM/)).toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: "Allow MBean changes" })).toBeNull();
    expect(mutations(calls)).toEqual([]);
  });
});

describe("Classes tab", () => {
  const CLASS = "com.example.Workload";
  const replies = () => ({
    ...base(),
    "jvm.loaders": [{ hash: "app", label: "Application", className: "AppLoader", classCount: 1, kind: "application" }],
    "jvm.classes": { total: 1, offset: 0, limit: 200, classes: [{ name: CLASS, loader: "app" }] },
    "jvm.classes.source": { class: CLASS, loader: "app", source: "class Workload {\n  double compute(long l) {\n    return 1.0;\n  }\n}\n", methods: [{ name: "compute", descriptor: "(J)D", line: 2, endLine: 4 }], sourceLineNumbers: [], decompiler: "CFR 0.152", digest: "d1" },
  });

  it("pushes a history entry for a selected class and keeps filters as replacements, restoring on Back", async () => {
    const calls = stubAgent(replies());
    renderJvmAt(`${BASE}/classes`);
    const push = vi.spyOn(window.history, "pushState");
    fireEvent.change(await screen.findByRole("textbox", { name: /filter/i }), { target: { value: "Work" } });
    await waitFor(() => expect(search().get("q")).toBe("Work"));
    expect(push).not.toHaveBeenCalled();
    fireEvent.click(within(await screen.findByRole("treeitem", { name: CLASS })).getByText("Workload"));
    await waitFor(() => expect(search().get("class")).toBe(CLASS));
    expect(search().get("loader")).toBe("app");
    expect(push).toHaveBeenCalledTimes(1);
    expect(calls.find(call => call.operation === "jvm.classes.source")).toEqual({ operation: "jvm.classes.source", params: { class: CLASS, loader: "app" }, allowMutation: false });
    window.history.back();
    await waitFor(() => expect(search().has("class")).toBe(false));
    expect(search().get("q")).toBe("Work");
  });

  it("renders the source viewer inside the Monaco worker host, without which its editor shows 'Monaco workers are not configured'", async () => {
    stubAgent(replies());
    renderJvmAt(`${BASE}/classes?class=${CLASS}&loader=app`);
    const host = await screen.findByTestId("monaco-host");
    expect(await within(host).findByRole("button", { name: "Edit" })).toBeInTheDocument();
  });

  it("sends Trace method to the instrument tab and links Record as capture to the redefine capture", async () => {
    stubAgent(replies());
    renderJvmAt(`${BASE}/classes?class=${CLASS}&loader=app&method=${encodeURIComponent("compute(J)D")}`);
    const capture = await screen.findByRole("link", { name: "Record as capture" });
    expect(capture).toHaveAttribute("href", `/arm/fixture/jvm_redefine?${new URLSearchParams({ class: CLASS, loader: "app", method: "compute(J)D" })}`);
    const trace = await screen.findByRole("button", { name: "Trace method" });
    await waitFor(() => expect(trace).toBeEnabled());
    fireEvent.click(trace);
    await waitFor(() => expect(window.location.pathname).toBe(`${BASE}/instrument`));
    expect(Object.fromEntries(search())).toEqual({ class: CLASS, loader: "app", method: "compute(J)D" });
  });
});

describe("Logging tab", () => {
  const replies = (allowMutation = true) => ({ ...base(allowMutation), "jvm.logging.list": [{ name: "", level: "INFO", parent: null }, { name: "com.example", level: null, parent: "" }] });

  it("keeps the filter in q and sends the level change as a mutation after consent", async () => {
    const calls = stubAgent({ ...replies(), "jvm.logging.set": {} });
    renderJvmAt(`${BASE}/logging?q=example`);
    expect(await screen.findByText("1 of 2 loggers")).toBeInTheDocument();
    fireEvent.change(screen.getByRole("textbox", { name: "Filter loggers" }), { target: { value: "" } });
    await waitFor(() => expect(search().has("q")).toBe(false));
    fireEvent.change(screen.getByRole("textbox", { name: "Filter loggers" }), { target: { value: "com" } });
    await waitFor(() => expect(search().get("q")).toBe("com"));
    fireEvent.click(await screen.findByRole("checkbox", { name: "Allow logger changes" }));
    const edit = await screen.findByRole("button", { name: "Edit level of com.example" });
    await waitFor(() => expect(edit).toBeEnabled());
    fireEvent.click(edit);
    fireEvent.change(within(await screen.findByRole("dialog")).getByRole("combobox"), { target: { value: "WARNING" } });
    fireEvent.click(screen.getByRole("button", { name: "Set level" }));
    await waitFor(() => expect(mutations(calls)).toEqual([{ operation: "jvm.logging.set", params: { name: "com.example", level: "WARNING" }, allowMutation: true }]));
  });

  it("blocks level changes when the agent forbids mutation", async () => {
    const calls = stubAgent(replies(false));
    renderJvmAt(`${BASE}/logging`);
    const edit = await screen.findByRole("button", { name: "Edit level of com.example" });
    expect(edit).toBeDisabled();
    expect(mutations(calls)).toEqual([]);
  });
});

describe("Expressions tab", () => {
  it("keeps only the language in the URL, never the expression, and runs it as a mutation after consent", async () => {
    const calls = stubAgent({ ...base(), "jvm.loaders": [], "jvm.ognl.eval": { value: "ok" } });
    renderJvmAt(`${BASE}/expressions`);
    fireEvent.change(await screen.findByRole("textbox", { name: "OGNL expression" }), { target: { value: "@java.lang.System@getenv()" } });
    expect(window.location.search).toBe("");
    fireEvent.click(await screen.findByRole("checkbox", { name: "Allow running code in this JVM" }));
    fireEvent.click(screen.getByTitle("Run (Ctrl+Enter)"));
    await waitFor(() => expect(mutations(calls)).toEqual([{ operation: "jvm.ognl.eval", params: { expression: "@java.lang.System@getenv()" }, allowMutation: true }]));
    expect(decodeURIComponent(window.location.href)).not.toContain("getenv");
    fireEvent.click(screen.getByRole("radio", { name: "Groovy" }));
    await waitFor(() => expect(window.location.search).toBe("?language=groovy"));
    expect(await screen.findByRole("textbox", { name: "Groovy script" })).toHaveValue("");
  });

  it("cannot run code when the agent forbids mutation, and offers no consent box", async () => {
    const calls = stubAgent({ ...base(false), "jvm.loaders": [] });
    renderJvmAt(`${BASE}/expressions`);
    expect(await screen.findByText(/Runtime changes are disabled for this JVM/)).toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: "Allow running code in this JVM" })).toBeNull();
    fireEvent.change(screen.getByRole("textbox", { name: "OGNL expression" }), { target: { value: "1+1" } });
    expect(screen.getByTitle("Run (Ctrl+Enter)")).toBeDisabled();
    expect(mutations(calls)).toEqual([]);
  });

  it("restores the language from the URL", async () => {
    stubAgent({ ...base(), "jvm.loaders": [] });
    renderJvmAt(`${BASE}/expressions?language=groovy`);
    expect(await screen.findByRole("textbox", { name: "Groovy script" })).toBeInTheDocument();
  });

  it("names an unsupported language instead of guessing", async () => {
    stubAgent({ ...base(), "jvm.loaders": [] });
    renderJvmAt(`${BASE}/expressions?language=sql`);
    expect(await screen.findByText("Expression language")).toBeInTheDocument();
    expect((await screen.findAllByText(/Unsupported expression language "sql"/)).length).toBeGreaterThan(0);
  });
});

describe("Patches tab", () => {
  const patch = { class: "com.example.Workload", loader: "app", patched: true, leaseExpiresAt: Date.now() + 120_000 };

  it("links each patched class to Classes at that class and loader", async () => {
    stubAgent(base(true, [patch]));
    renderJvmAt(`${BASE}/patches`);
    const links = await screen.findAllByRole("link", { name: patch.class });
    expect(links[0]).toHaveAttribute("href", `${BASE}/classes?class=${patch.class}&loader=app`);
  });

  it("keeps restore disabled and offers no consent box when the agent forbids mutation", async () => {
    const calls = stubAgent(base(false, [patch]));
    renderJvmAt(`${BASE}/patches`);
    expect(await screen.findByRole("button", { name: `Restore ${patch.class}` })).toBeDisabled();
    expect(screen.queryByRole("checkbox", { name: "Allow patch changes" })).toBeNull();
    expect(mutations(calls)).toEqual([]);
  });

  it("restores a patch as a mutation only after consent", async () => {
    const calls = stubAgent({ ...base(true, [patch]), "jvm.classes.restore": {} });
    renderJvmAt(`${BASE}/patches`);
    const restore = await screen.findByRole("button", { name: `Restore ${patch.class}` });
    expect(restore).toBeDisabled();
    fireEvent.click(await screen.findByRole("checkbox", { name: "Allow patch changes" }));
    fireEvent.click(restore);
    await waitFor(() => expect(mutations(calls)).toEqual([{ operation: "jvm.classes.restore", params: { class: patch.class, loader: "app" }, allowMutation: true }]));
  });
});
