import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { RouterProvider, useMemoryRouter } from "@flanksource/clicky-ui/rpc";
import { afterEach, describe, expect, it, vi } from "vitest";
import { errorCardOf } from "../test/errorCard";
import { inBody, inSlot, SlotHost } from "../top/testSlots";
import AgentsPage from "./AgentsPage";

afterEach(() => vi.unstubAllGlobals());

const orders = {
  agentId: "java/orders-4242", service: "orders", connected: true, group: "ns-prod",
  runtime: { lang: "java", version: "21" }, resource: { "k8s.namespace": "prod" }, labels: { team: "payments" },
  probes: [{ name: "jvm_jfr", title: "JFR profile" }, { name: "jvm_trace", title: "JVM methods", mutates: true }],
  warnings: ["agent is older than the server"],
};
const billing = {
  agentId: "deployer/prod/billing-0", group: "ns-prod", connected: false, resource: {},
  known: { agentId: "deployer/prod/billing-0", runtime: "java", names: ["billing"], state: "deployed", endpoint: "http://10.0.0.5:9000" },
};
const edge = {
  agentId: "go/edge-1", service: "edge", connected: true, group: "host-1",
  runtime: { lang: "go", version: "1.24" }, resource: {}, labels: {}, probes: [],
};

function serve(answer: () => Response) {
  const fetchMock = vi.fn(() => Promise.resolve(answer()));
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

const agents = (...list: unknown[]) => () => Response.json(list);

function renderPage() {
  function Harness() {
    const router = useMemoryRouter("/agents");
    return <RouterProvider adapter={router}><output data-testid="path">{router.pathname}</output><SlotHost><AgentsPage /></SlotHost></RouterProvider>;
  }
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><Harness /></QueryClientProvider>);
}

describe("the agents page", () => {
  it("puts its title and actions in the shell slots, not in the body", async () => {
    serve(agents(orders));
    renderPage();
    await screen.findByRole("table");
    expect(inSlot("nav").getByRole("heading", { name: "Agents", level: 1 })).toBeInTheDocument();
    expect(inSlot("actions").getByRole("button", { name: "Deploy an agent" })).toBeInTheDocument();
    expect(inSlot("actions").getByRole("button", { name: "Refresh" })).toBeInTheDocument();
    expect(inBody().queryByRole("heading", { level: 1 })).not.toBeInTheDocument();
  });

  it("lists each group's agents as a table with their runtime, service, probes and connection state", async () => {
    serve(agents(orders, billing, edge));
    renderPage();
    expect(await screen.findAllByRole("table")).toHaveLength(2);
    const prod = screen.getByRole("region", { name: "ns-prod" });
    for (const column of ["Agent", "Runtime", "Service", "State", "Probes", "Actions"]) expect(within(prod).getByRole("columnheader", { name: new RegExp(`^${column}`) })).toBeInTheDocument();

    const connected = within(prod).getByRole("row", { name: /java\/orders-4242/ });
    expect(within(connected).getByRole("img", { name: "Connected" })).toBeInTheDocument();
    expect(connected).toHaveTextContent("java 21");
    expect(connected).toHaveTextContent("orders");
    expect(connected).toHaveTextContent("JFR profile");
    expect(connected).toHaveTextContent("JVM methods");
    expect(connected).toHaveTextContent("k8s.namespace: prod");
    expect(connected).toHaveTextContent("team: payments");
    expect(connected).toHaveTextContent("agent is older than the server");

    const known = within(prod).getByRole("row", { name: /deployer\/prod\/billing-0/ });
    expect(within(known).getByRole("img", { name: "Not connected" })).toBeInTheDocument();
    expect(known).toHaveTextContent("deployed");
    expect(known).toHaveTextContent("http://10.0.0.5:9000");
    expect(known).toHaveTextContent("billing");
    expect(within(known).queryByRole("button", { name: "Arm capture" })).not.toBeInTheDocument();

    const host = screen.getByRole("region", { name: "host-1" });
    expect(within(host).getByRole("row", { name: /go\/edge-1/ })).toHaveTextContent("go 1.24");
    expect(within(host).queryByRole("button", { name: "JVM diagnostics" })).not.toBeInTheDocument();
  });

  it("opens a Java agent's JVM diagnostics and arms captures for a connected agent", async () => {
    serve(agents(orders, billing));
    renderPage();
    const row = await screen.findByRole("row", { name: /java\/orders-4242/ });
    fireEvent.click(within(row).getByRole("button", { name: "Arm capture" }));
    expect(screen.getByTestId("path")).toHaveTextContent("/arm/java%2Forders-4242");

    fireEvent.click(within(screen.getByRole("row", { name: /java\/orders-4242/ })).getByRole("button", { name: "JVM diagnostics" }));
    expect(screen.getByTestId("path")).toHaveTextContent("/jvm/java%2Forders-4242");
  });

  it("links each probe of a connected agent to its capture, naming it and marking the ones that change the runtime", async () => {
    serve(agents(orders, billing));
    renderPage();
    const row = await screen.findByRole("row", { name: /java\/orders-4242/ });
    const jfr = within(row).getByRole("link", { name: /JFR profile/ });
    expect(jfr).toHaveAttribute("href", "/arm/java%2Forders-4242/jvm_jfr");
    expect(jfr).toHaveTextContent("jvm_jfr");
    expect(jfr).not.toHaveTextContent("changes runtime settings");

    const trace = within(row).getByRole("link", { name: /JVM methods/ });
    expect(trace).toHaveAttribute("href", "/arm/java%2Forders-4242/jvm_trace");
    expect(trace).toHaveTextContent("jvm_trace");
    expect(trace).toHaveTextContent("changes runtime settings");

    fireEvent.click(trace);
    expect(screen.getByTestId("path")).toHaveTextContent("/arm/java%2Forders-4242/jvm_trace");
  });

  it("links no probes of a target that is not connected", async () => {
    serve(agents(billing));
    renderPage();
    const row = await screen.findByRole("row", { name: /deployer\/prod\/billing-0/ });
    expect(within(row).queryAllByRole("link")).toEqual([]);
  });

  it("offers to deploy the Java agent when none is found", async () => {
    serve(agents());
    renderPage();
    expect(await screen.findByText(/No agents found/)).toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Deploy the Java agent" }));
    expect(await screen.findByRole("dialog", { name: "Deploy an agent" })).toBeInTheDocument();
  });

  it("shows the server's refusal with a Retry that lists the agents again", async () => {
    let refuse = true;
    const fetchMock = serve(() => (refuse ? new Response("agent registry down", { status: 503 }) : Response.json([orders])));
    renderPage();
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("agent registry down");
    refuse = false;
    fireEvent.click(within(errorCardOf(alert)).getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("row", { name: /java\/orders-4242/ })).toBeInTheDocument();
    expect(fetchMock.mock.calls.length).toBeGreaterThanOrEqual(2);
  });

  it("shows the shared Loading indicator while the agents are read", () => {
    serve(() => new Response(new ReadableStream()));
    renderPage();
    expect(screen.getByRole("status", { name: "Loading" })).toHaveTextContent("Loading agents…");
  });
});
