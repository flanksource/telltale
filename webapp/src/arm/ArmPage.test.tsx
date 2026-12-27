import { useState } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { RouterProvider, useMemoryRouter } from "@flanksource/clicky-ui/rpc";
import { afterEach, describe, expect, it, vi } from "vitest";
import { agentKeys } from "../agents/api";
import { errorCardOf } from "../test/errorCard";
import { inBody, inSlot, SlotHost } from "../top/testSlots";
import ArmPage from "../workspace/ArmPage";
import { START_FORM } from "./fixture";
import { SEAMS } from "./model";

afterEach(() => vi.unstubAllGlobals());

const JAVA_PID = 4242;
const NEW_AGENT = "java/orders-4242";

type Handler = (url: URL, init?: RequestInit) => Response | undefined;

/** A server with no agent connected until the install attaches one. */
function stubServer(extra: Handler = () => undefined) {
  let attached = false;
  const fetcher = vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const url = new URL(String(input), window.location.origin);
    const own = extra(url, init);
    if (own) return own;
    switch (url.pathname) {
      case "/api/traces/start": return Response.json(START_FORM);
      case "/api/traces/connections": return Response.json({ connections: [{ reference: "connection://mssql", name: "mssql", type: "sql_server", source: "file:///connections/mssql.yaml" }] });
      case "/api/traces/definitions": return Response.json([]);
      case "/api/v1/jvm/deployers": return Response.json({ success: true, output: "[]\n" });
      case "/api/agents": return Response.json(attached ? [{ agentId: NEW_AGENT, service: "orders", connected: true, group: "other", runtime: { lang: "java", version: "21" }, resource: {}, labels: {}, probes: [{ name: "jvm_trace", title: "JVM methods" }] }] : []);
      case "/api/top/processes": return Response.json({ sampledAt: "", tick: 1, processes: [{ key: "4242", pid: JAVA_PID, ppid: 1, name: "java", command: "java -jar orders.jar", groupKey: "", origin: {} }] });
      case "/api/v1/agents/install/java":
        attached = true;
        return Response.json({ success: true, output: JSON.stringify({ pid: JAVA_PID, sha256: "abc", jar: "/opt/telltale/agent-abc/telltale-agent.jar", agent: NEW_AGENT, dryRun: false }) });
      case "/api/traces": return Response.json({ runId: "started-run", mount: "/api/traces/started-run", status: "running", dir: "" });
    }
    return new Response(`unexpected ${init?.method ?? "GET"} ${url.pathname}`, { status: 404 });
  });
  vi.stubGlobal("fetch", fetcher);
  return fetcher;
}

function renderArm(path = "/arm", props: { agent?: string; probe?: string } = {}) {
  function Harness() {
    const router = useMemoryRouter(path);
    const [last, setLast] = useState(path);
    const adapter = { ...router, navigate: (to: string, opts?: { replace?: boolean }) => { setLast(to); router.navigate(to, opts); } };
    return <RouterProvider adapter={adapter}><output data-testid="path">{last}</output><ArmPage {...props} /></RouterProvider>;
  }
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={client}><Harness /></QueryClientProvider>);
  return client;
}

const posted = (fetcher: ReturnType<typeof stubServer>, path: string) =>
  fetcher.mock.calls.filter(([input, init]) => init?.method === "POST" && new URL(String(input), window.location.origin).pathname === path).map(([, init]) => JSON.parse(String(init?.body)) as unknown);

async function next() {
  fireEvent.click(screen.getByRole("button", { name: /Next/ }));
}

it("puts the step's Back and Next, and what is left to fix, in the shell's actions slot rather than the page body", async () => {
  stubServer();
  function Harness() {
    return <RouterProvider adapter={useMemoryRouter("/arm")}><SlotHost><ArmPage /></SlotHost></RouterProvider>;
  }
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><Harness /></QueryClientProvider>);
  fireEvent.click(await screen.findByRole("button", { name: /Choose captures/ }));
  await inBody().findByRole("heading", { name: "Arm the captures" });
  expect(inBody().queryByRole("button", { name: /Next/ })).toBeNull();
  expect(inBody().queryByRole("button", { name: /Back/ })).toBeNull();
  fireEvent.click(inSlot("actions").getByRole("button", { name: /Next/ }));
  expect(inSlot("actions").getByRole("status")).toHaveTextContent(/to fix/);
  expect(inSlot("actions").getByRole("button", { name: /Back/ })).toBeInTheDocument();
});

it("deploys a Java agent into a local JVM from a capture's Add menu and starts the run on it", { timeout: 30000 }, async () => {
  const fetcher = stubServer();
  renderArm();
  fireEvent.click(await screen.findByRole("button", { name: /Choose captures/ }));
  fireEvent.click(await screen.findByRole("button", { name: "Add JVM methods" }));
  fireEvent.click(await screen.findByText("Deploy an agent…"));

  const dialog = await screen.findByRole("dialog", { name: "Deploy an agent" });
  const process = within(dialog).getByRole("combobox", { name: /Process/ });
  fireEvent.focus(process);
  fireEvent.change(process, { target: { value: "java" } });
  // The picker searches after its debounce, so the option takes longer than the default wait.
  fireEvent.mouseDown(await screen.findByRole("option", { name: new RegExp(`java \\(${JAVA_PID}\\)`) }, { timeout: 3000 }));
  fireEvent.change(within(dialog).getByLabelText(/Service/), { target: { value: "orders" } });
  fireEvent.change(within(dialog).getByLabelText(/Agent directory/), { target: { value: "/opt/telltale" } });
  fireEvent.click(within(dialog).getByRole("button", { name: "Attach agent" }));

  await waitFor(() => expect(screen.queryByRole("dialog", { name: "Deploy an agent" })).not.toBeInTheDocument());
  expect(posted(fetcher, "/api/v1/agents/install/java")).toEqual([{ destination: "local", pid: JAVA_PID, directory: "/opt/telltale", service: "orders", "allow-mutation": false, format: "json" }]);

  await next();
  expect(await screen.findByRole("alert")).toHaveTextContent("Methods is required.");
  const target = { class: "example.OrderService", method: "submit" };
  fireEvent.click(screen.getByRole("button", { name: /^JVM methods/ }));
  fireEvent.click(screen.getByRole("button", { name: "View options for Methods" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "Stack form" }));
  fireEvent.click(await screen.findByRole("button", { name: "Add item" }));
  fireEvent.change(await screen.findByRole("textbox", { name: /Class/ }), { target: { value: target.class } });
  fireEvent.change(screen.getByRole("textbox", { name: /Method/ }), { target: { value: target.method } });
  await next();
  await next();
  await next();
  fireEvent.click(await screen.findByRole("button", { name: /Start run/ }));
  await waitFor(() => expect(screen.getByTestId("path")).toHaveTextContent("/?run=started-run"));
  expect(posted(fetcher, "/api/traces")).toEqual([{ traces: { jvm_trace: { enabled: true, target: { seam: "agent", agent: NEW_AGENT }, targets: [target] } } }]);
});

it("shows the server's refusal of one listed capture on that capture once Fix sends the user back", { timeout: 30000 }, async () => {
  stubServer((url, init) => url.pathname === "/api/traces" && init?.method === "POST"
    ? Response.json({ errors: [{ instancePath: "/traces/sql_top/1/interval", message: "must be a duration" }] }, { status: 400 })
    : undefined);
  renderArm();
  fireEvent.click(await screen.findByRole("button", { name: /Choose captures/ }));
  for (let armed = 0; armed < 2; armed++) {
    fireEvent.click(await screen.findByRole("button", { name: "Add SQL top" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /Saved connection/ }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /mssql/ }));
  }
  await next();
  await next();
  await next();
  fireEvent.click(await screen.findByRole("button", { name: /Start run/ }));
  fireEvent.click(await screen.findByRole("button", { name: "Fix in Captures" }));
  expect(await screen.findByText("must be a duration")).toBeInTheDocument();
  expect(screen.getAllByRole("alert").map(alert => alert.textContent)).toEqual(["must be a duration"]);
});

it("arms a backend from the quick picker, edits its options, and starts through a saved connection", async () => {
  const fetcher = stubServer(url => url.pathname === "/api/traces/connections" ? Response.json({
    connections: [
      { reference: "connection://orders-logs", name: "orders-logs", type: "loki" },
      { reference: "connection://inventory", name: "inventory", type: "postgres" },
    ],
  }) : undefined);
  renderArm();
  fireEvent.click(await screen.findByRole("button", { name: /Choose captures/ }));
  fireEvent.click(screen.getByRole("button", { name: "Add trace" }));
  const menu = await screen.findByRole("dialog", { name: "Add a trace" });
  expect(within(menu).getByRole("button", { name: /BigQuery/ })).toBeDisabled();
  fireEvent.click(within(menu).getByRole("button", { name: /Loki/ }));
  await next();
  expect(await screen.findByRole("alert")).toHaveTextContent("Loki needs a saved connection");
  fireEvent.focus(screen.getByRole("combobox", { name: "loki connection" }));
  expect(screen.queryByRole("option", { name: /inventory/ })).not.toBeInTheDocument();
  fireEvent.mouseDown(await screen.findByRole("option", { name: /orders-logs/ }));
  fireEvent.click(screen.getByRole("button", { name: /Loki A LogQL stream selector/ }));
  const query = '{app="orders"}';
  fireEvent.change(screen.getByRole("textbox", { name: /LogQL query/ }), { target: { value: query } });
  await next();
  await next();
  await next();
  expect(await screen.findByText("orders-logs")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: /Start run/ }));
  await waitFor(() => expect(screen.getByTestId("path")).toHaveTextContent("/?run=started-run"));
  expect(posted(fetcher, "/api/traces")).toEqual([{
    traces: { logs: { enabled: true, target: { seam: "host" }, source: "cloud", backend: "loki", connection: "connection://orders-logs", query } },
  }]);
});

it("creates and selects a connection in the wizard while preserving the capture options", async () => {
  const open = vi.fn();
  vi.stubGlobal("open", open);
  const connection = { name: "orders-logs", type: "loki", url: "https://logs.example.test" };
  let saved = false;
  const fetcher = stubServer((url, init) => {
    if (url.pathname === "/api/traces/connections") {
      return Response.json({ connections: saved ? [{ ...connection, reference: "connection://orders-logs" }] : [] });
    }
    if (url.pathname === "/api/v1/connection") {
      if (init?.method === "POST") {
        saved = true;
        return Response.json(connection, { status: 201 });
      }
      return Response.json({
        type: "object", required: ["name", "type", "url"], properties: {
          name: { type: "string", title: "Name" },
          type: { type: "string", title: "Type", enum: ["loki"] },
          url: { type: "string", title: "URL" },
        },
      }, { headers: { "Content-Type": "application/schema+json" } });
    }
    if (url.pathname === "/api/v1/connections/contexts") return Response.json({ contexts: [] });
  });
  renderArm();
  fireEvent.click(await screen.findByRole("button", { name: /Choose captures/ }));
  fireEvent.click(screen.getByRole("button", { name: "Add Loki" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "Choose later" }));
  fireEvent.click(screen.getByRole("button", { name: /Loki A LogQL stream selector/ }));
  const query = screen.getByRole("textbox", { name: /LogQL query/ });
  fireEvent.change(query, { target: { value: '{app="orders"}' } });
  fireEvent.click(screen.getByRole("button", { name: "Add loki connection" }));

  const dialog = await screen.findByRole("dialog", { name: /New Loki connection/i });
  fireEvent.change(within(dialog).getByRole("textbox", { name: /Name/ }), { target: { value: connection.name } });
  fireEvent.change(within(dialog).getByRole("textbox", { name: /URL/ }), { target: { value: connection.url } });
  fireEvent.click(within(dialog).getByRole("button", { name: "Create and select" }));

  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  expect(await screen.findByRole("combobox", { name: "loki connection" })).toHaveValue(connection.name);
  expect(query).toHaveValue('{app="orders"}');
  expect(screen.getByTestId("path")).toHaveTextContent("/arm");
  expect(posted(fetcher, "/api/v1/connection")).toEqual([connection]);
  expect(open).not.toHaveBeenCalled();
});

const ORDERS = "java/orders-4242";
const BILLING = "java/billing-77";

const connectedAgent = (agentId: string, service: string, probes = ["http", "jvm_trace"]) => ({
  agentId, service, connected: true, group: "other", runtime: { lang: "java", version: "21" }, resource: { "k8s.namespace": "prod" }, labels: {},
  probes: probes.map(name => ({ name, title: name })),
});

const podA = { target: "deployer/prod/pod-a", namespace: "prod", pod: "pod-a", container: "app", state: "deployed" };
const podB = { target: "deployer/prod/pod-b", namespace: "prod", pod: "pod-b", container: "app", state: "failed", error: "image pull error" };

/** A server whose agent list and deployed targets the test controls, for the pages that arm one agent. */
function scopedServer({ agents, deployed = [] }: { agents: () => Response | unknown[]; deployed?: unknown[] }) {
  return stubServer(url => {
    if (url.pathname === "/api/agents") {
      const answer = agents();
      return answer instanceof Response ? answer : Response.json(answer);
    }
    if (url.pathname === "/api/v1/jvm/deployers") return Response.json({ success: true, output: JSON.stringify(deployed) });
    return undefined;
  });
}

const twoAgents = () => [connectedAgent(ORDERS, "orders"), connectedAgent(BILLING, "billing")];
const armUrl = (agent: string, probe?: string) => `/arm/${encodeURIComponent(agent)}${probe ? `/${probe}` : ""}`;
const armedCount = () => screen.getByRole("heading", { name: /^Armed captures/ });

/** The `target` of an armed kind in the request the wizard posts. */
async function startedTarget(fetcher: ReturnType<typeof stubServer>, kind: string) {
  expect(screen.queryAllByRole("button", { name: /^(?:\d+\. )?Process\b/ })).toHaveLength(0);
  await next();
  expect(await screen.findByRole("heading", { name: "How long to record" })).toBeInTheDocument();
  expect(screen.queryByRole("radio", { name: "When the process exits" })).not.toBeInTheDocument();
  expect(screen.queryByRole("checkbox", { name: /process tree/ })).not.toBeInTheDocument();
  await next();
  fireEvent.click(await screen.findByRole("button", { name: /Start run/ }));
  await waitFor(() => expect(posted(fetcher, "/api/traces")).toHaveLength(1));
  return (posted(fetcher, "/api/traces")[0] as { traces: Record<string, { target: unknown }> }).traces[kind]!.target;
}

describe("an agent-scoped arm page", () => {
  it("shows the application name and Go SDK icon for a PID-scoped breadcrumb", async () => {
    const agent = { ...connectedAgent(String(JAVA_PID), "orders-worker", ["http"]), runtime: { lang: "go", version: "go1.27" } };
    scopedServer({ agents: () => [agent] });
    renderArm(armUrl(agent.agentId), { agent: agent.agentId });
    const breadcrumb = within(screen.getByRole("navigation", { name: "Breadcrumb" }));
    expect(await breadcrumb.findByText(agent.service)).toBeInTheDocument();
    expect(breadcrumb.getByRole("img", { name: "Go SDK" }).querySelector("svg")).toBeInTheDocument();
  });

  it.each([false, undefined, true])("respects the connected agent's mutation policy %s for Logs", async allowMutation => {
    const fetcher = scopedServer({ agents: () => [{
      ...connectedAgent(ORDERS, "orders"), allowMutation,
      probes: [{ name: "logs", title: "Logs", mutates: true }],
    }] });
    renderArm(armUrl(ORDERS, "logs"), { agent: ORDERS, probe: "logs" });
    fireEvent.click(await screen.findByRole("button", { name: /^Logs Record application logs/ }));
    const optIn = /Allow this capture to set temporary log levels/;
    expect(screen.queryByText("Temporary log levels")).not.toBeInTheDocument();
    if (allowMutation) {
      fireEvent.click(screen.getByRole("checkbox", { name: optIn }));
      expect(screen.getByText("Temporary log levels")).toBeInTheDocument();
    } else {
      expect(screen.queryByRole("checkbox", { name: optIn })).not.toBeInTheDocument();
      expect(await startedTarget(fetcher, "logs")).toEqual({ seam: "agent", agent: ORDERS });
    }
  });

  it("submits a named logger override with the edited level", async () => {
    const logger = "orders.*";
    const fetcher = scopedServer({ agents: () => [{
      ...connectedAgent(ORDERS, "orders", ["logs"]), allowMutation: true, runtime: { lang: "go", version: "go1.27" },
      probes: [{ name: "logs", title: "Logs", mutates: true }],
    }] });
    renderArm(armUrl(ORDERS, "logs"), { agent: ORDERS, probe: "logs" });
    fireEvent.click(await screen.findByRole("button", { name: /^Logs Record application logs/ }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Allow this capture to set temporary log levels/ }));
    const name = screen.getByRole("textbox", { name: "Logger name or pattern" });
    const level = screen.getByRole("combobox", { name: "Log level" });
    fireEvent.change(name, { target: { value: logger } });
    fireEvent.change(level, { target: { value: "debug" } });
    fireEvent.click(screen.getByRole("button", { name: "Add override" }));
    fireEvent.change(name, { target: { value: logger } });
    fireEvent.change(level, { target: { value: "info" } });
    expect(screen.getByRole("button", { name: "Add override" })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: `Edit ${logger}` }));
    expect(level).toHaveValue("debug");
    fireEvent.change(level, { target: { value: "warn" } });
    fireEvent.click(screen.getByRole("button", { name: "Save override" }));
    await startedTarget(fetcher, "logs");
    expect(posted(fetcher, "/api/traces")).toEqual([expect.objectContaining({ traces: {
      logs: { enabled: true, levels: { [logger]: "warn" }, target: { seam: "agent", agent: ORDERS, allowMutation: true } },
    } })]);
  });

  it("arms the one agent: every capture added runs on it, and no other target can be chosen", async () => {
    const fetcher = scopedServer({ agents: twoAgents });
    renderArm(armUrl(ORDERS), { agent: ORDERS });
    expect(await screen.findByRole("heading", { name: "Arm the captures" })).toBeInTheDocument();
    fireEvent.click(await screen.findByRole("button", { name: "Add HTTP" }));

    expect(await screen.findByText(ORDERS, { selector: "code" })).toBeInTheDocument();
    expect(screen.queryByRole("combobox", { name: /Agents or wildcards/ })).not.toBeInTheDocument();
    expect(screen.queryByText(/Deploy an agent/)).not.toBeInTheDocument();
    expect(screen.queryByText(/k8s.namespace=prod/)).not.toBeInTheDocument();
    expect(await startedTarget(fetcher, "http")).toEqual({ seam: "agent", agent: ORDERS });
  });

  it("opens an unscoped /arm with the agent picker, wildcards and deploy offered, so the scoped page's lack of them is real", async () => {
    scopedServer({ agents: twoAgents });
    renderArm("/arm");
    fireEvent.click(await screen.findByRole("button", { name: /Choose captures/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Add JVM methods" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: new RegExp(BILLING) }));
    const picker = await screen.findByRole("combobox", { name: /Agents or wildcards/ });
    fireEvent.focus(picker);
    expect(await screen.findByRole("option", { name: /k8s.namespace=prod/ })).toBeInTheDocument();
  });

  it("offers only the captures the agent advertises", async () => {
    scopedServer({ agents: () => [connectedAgent(ORDERS, "orders", ["jvm_trace"]), connectedAgent(BILLING, "billing", ["http", "sql_top"])] });
    renderArm(armUrl(ORDERS), { agent: ORDERS });
    expect(await screen.findByRole("button", { name: "Add JVM methods" })).toBeInTheDocument();
    for (const absent of ["Add HTTP", "Add SQL top", "Add Logs", "Add Spans"]) expect(screen.queryByRole("button", { name: absent })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Add JVM methods" }));
    expect(await screen.findByText(ORDERS, { selector: "code" })).toBeInTheDocument();
  });

  it("leaves where a capture runs out of its catalog card, keeping its title and summary", async () => {
    scopedServer({ agents: () => [connectedAgent(ORDERS, "orders", ["jvm_trace"])] });
    renderArm(armUrl(ORDERS), { agent: ORDERS });
    await screen.findByRole("button", { name: "Add JVM methods" });
    expect(screen.queryByText(SEAMS.agent.label)).not.toBeInTheDocument();
  });

  it("arms a deployed target that has not connected, with every capture an agent can run", async () => {
    const fetcher = scopedServer({ agents: () => [], deployed: [podA, podB] });
    renderArm(armUrl(podA.target), { agent: podA.target });
    fireEvent.click(await screen.findByRole("button", { name: "Add SQL top" }));
    const breadcrumb = within(screen.getByRole("navigation", { name: "Breadcrumb" }));
    expect(breadcrumb.getByText(podA.pod)).toBeInTheDocument();
    expect(breadcrumb.getByRole("img", { name: "Java agent" }).querySelector("svg")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Add HTTP" }));
    expect(await screen.findAllByText(podA.target, { selector: "code" })).toHaveLength(2);
    expect(await startedTarget(fetcher, "http")).toEqual({ seam: "agent", agent: podA.target });
  });

  it.each([
    ["a target whose deployment failed", podB.target, "Deployed target deployer/prod/pod-b is failed: image pull error. Only a deployed target can be armed."],
    ["an agent the server does not know", "java/gone-1", "Agent java/gone-1 is not connected and is not a deployed target."],
  ])("shows %s as an error and no wizard", async (_, agent, message) => {
    scopedServer({ agents: () => [], deployed: [podA, podB] });
    renderArm(armUrl(agent), { agent });
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Cannot arm captures");
    expect(alert).toHaveTextContent(message);
    expect(screen.queryByRole("heading", { name: "Arm the captures" })).not.toBeInTheDocument();
  });

  it.each([
    ["/arm", undefined],
    ["/arm/<agent>", ORDERS],
  ])("%s names the failed deployers request when the server answers it with a table, and offers a retry", async (_, agent) => {
    stubServer(url => (url.pathname === "/api/v1/jvm/deployers" ? Response.json({ success: true, output: "╭──────┬─────╮\n│target│state│\n╰──────┴─────╯\n" }) : undefined));
    renderArm(agent ? armUrl(agent) : "/arm", agent ? { agent } : {});
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Could not load the arming form");
    expect(alert).toHaveTextContent("List deployed targets: POST /api/v1/jvm/deployers answered success, but its output is not JSON");
    expect(alert).toHaveTextContent("╭──────┬─────╮");
    expect(alert).not.toHaveTextContent("Unexpected token");
    expect(within(errorCardOf(alert)).getByRole("button", { name: /Retry/ })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Arm the captures" })).not.toBeInTheDocument();
  });

  it("opens one agent's probe with that capture armed on that agent", async () => {
    const processName = "orders-jvm";
    const fetcher = scopedServer({ agents: () => [
      { ...connectedAgent(ORDERS, "orders"), resource: { "process.executable.name": processName } },
      connectedAgent(BILLING, "billing"),
    ] });
    renderArm(armUrl(ORDERS, "http"), { agent: ORDERS, probe: "http" });
    expect(await screen.findByRole("heading", { name: "Arm the captures" })).toBeInTheDocument();
    const breadcrumb = within(screen.getByRole("navigation", { name: "Breadcrumb" }));
    expect(breadcrumb.getByRole("link", { name: "Agents" })).toHaveAttribute("href", "/agents");
    const agentLink = breadcrumb.getByRole("link", { name: new RegExp(processName) });
    expect(agentLink).toHaveAttribute("href", armUrl(ORDERS));
    expect(within(agentLink).getByRole("img", { name: "Java agent" }).querySelector("svg")).toBeInTheDocument();
    expect(armedCount()).toHaveTextContent("(1)");
    expect(await screen.findByText(ORDERS, { selector: "code" })).toBeInTheDocument();
    expect(await startedTarget(fetcher, "http")).toEqual({ seam: "agent", agent: ORDERS });
  });

  it("refuses a probe the agent does not advertise", async () => {
    scopedServer({ agents: twoAgents });
    renderArm(armUrl(ORDERS, "sql_top"), { agent: ORDERS, probe: "sql_top" });
    expect(await screen.findByRole("alert")).toHaveTextContent(`Agent ${ORDERS} does not run the sql_top capture.`);
  });

  it("submits table names and selected statement types when arming SQL on an agent", async () => {
    const fetcher = scopedServer({ agents: () => [connectedAgent(ORDERS, "orders", ["sql"])] });
    renderArm(armUrl(ORDERS, "sql"), { agent: ORDERS, probe: "sql" });
    fireEvent.click(await screen.findByRole("button", { name: /^SQL Record SQL/ }));
    const tables = screen.getByRole("combobox", { name: "Tables" });
    fireEvent.change(tables, { target: { value: "orders" } });
    fireEvent.keyDown(tables, { key: "Enter" });
    fireEvent.focus(screen.getByRole("combobox", { name: "Statement types" }));
    fireEvent.mouseDown(screen.getByRole("option", { name: "SELECT" }));
    await startedTarget(fetcher, "sql");
    expect(posted(fetcher, "/api/traces")).toEqual([expect.objectContaining({
      traces: { sql: { enabled: true, tables: ["orders"], types: ["SELECT"], target: { seam: "agent", agent: ORDERS } } },
    })]);
  });
});

describe("an arm page whose agent list changes under the operator", () => {
  it("keeps the wizard, the armed captures and a notice when the agent drops out of one poll, and clears the notice when it is back", async () => {
    let listed = true;
    scopedServer({ agents: () => (listed ? twoAgents() : [connectedAgent(BILLING, "billing")]) });
    const client = renderArm(armUrl(ORDERS), { agent: ORDERS });
    fireEvent.click(await screen.findByRole("button", { name: "Add HTTP" }));
    expect(armedCount()).toHaveTextContent("(1)");

    listed = false;
    await act(() => client.refetchQueries({ queryKey: agentKeys.connected }));
    expect(await screen.findByText(`Agent ${ORDERS} is not connected and is not a deployed target. Your captures are kept; the run can start once the agent is back.`)).toBeInTheDocument();
    expect(armedCount()).toHaveTextContent("(1)");
    expect(screen.getByText(ORDERS, { selector: "code" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Cannot arm captures" })).not.toBeInTheDocument();

    listed = true;
    await act(() => client.refetchQueries({ queryKey: agentKeys.connected }));
    await waitFor(() => expect(screen.queryByText(/Your captures are kept/)).not.toBeInTheDocument());
    expect(armedCount()).toHaveTextContent("(1)");
  });

  it("keeps the wizard when a background refetch fails, and says so with a Retry", async () => {
    let failing = false;
    scopedServer({ agents: () => (failing ? new Response("registry down", { status: 503 }) : twoAgents()) });
    const client = renderArm(armUrl(ORDERS), { agent: ORDERS });
    fireEvent.click(await screen.findByRole("button", { name: "Add HTTP" }));

    failing = true;
    await act(() => client.refetchQueries({ queryKey: agentKeys.connected }));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Could not refresh the arming form's data");
    expect(alert).toHaveTextContent("registry down");
    expect(armedCount()).toHaveTextContent("(1)");
    expect(screen.getByRole("heading", { name: "Arm the captures" })).toBeInTheDocument();

    failing = false;
    fireEvent.click(within(errorCardOf(alert)).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
    expect(armedCount()).toHaveTextContent("(1)");
  });

  it("shows a failed first load as an error with a Retry, and no wizard", async () => {
    scopedServer({ agents: () => new Response("registry down", { status: 503 }) });
    renderArm(armUrl(ORDERS), { agent: ORDERS });
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Could not load the arming form");
    expect(within(errorCardOf(alert)).getByRole("button", { name: "Retry" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Arm the captures" })).not.toBeInTheDocument();
  });
});

it("opens a type chooser from the saved connection picker and keeps the selection on cancel", async () => {
  stubServer();
  renderArm();
  fireEvent.click(await screen.findByRole("button", { name: /Choose captures/ }));
  fireEvent.click(screen.getByRole("button", { name: "Add SQL top" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: /Saved connection/ }));
  fireEvent.click(await screen.findByRole("menuitem", { name: /mssql/ }));
  const picker = screen.getByRole("combobox", { name: "Postgres or SQL Server connection" });
  fireEvent.focus(picker);
  fireEvent.click(await screen.findByRole("button", { name: "Add a Postgres or SQL Server connection" }));

  const dialog = await screen.findByRole("dialog", { name: "Choose a connection type" });
  expect(within(dialog).getByRole("button", { name: "Postgres" })).toBeInTheDocument();
  expect(within(dialog).getByRole("button", { name: "SQL Server" })).toBeInTheDocument();
  fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));

  expect(picker).toHaveValue("mssql");
  expect(screen.getByTestId("path")).toHaveTextContent("/arm");
});
