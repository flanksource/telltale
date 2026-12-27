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
  runtime: { lang: "java", version: "21" },
  resource: { "host.name": "web-0", "process.pid": 4242, "k8s.namespace.name": "prod", "service.name": "orders" }, labels: { team: "payments" },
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
    await screen.findByRole("article", { name: orders.agentId });
    expect(inSlot("nav").getByRole("heading", { name: "Agents", level: 1 })).toBeInTheDocument();
    expect(inSlot("actions").getByRole("button", { name: "Deploy an agent" })).toBeInTheDocument();
    expect(inSlot("actions").getByRole("button", { name: "Refresh" })).toBeInTheDocument();
    expect(inBody().queryByRole("heading", { level: 1 })).not.toBeInTheDocument();
  });

  /** Each icon fact of a card, by the label its icon carries, to the value beside it. */
  const factsOf = (card: HTMLElement) =>
    Object.fromEntries([...card.querySelectorAll<HTMLElement>("[data-fact]")].map(fact => [fact.dataset.fact, fact.textContent]));

  it("groups agent cards with their service, connection state and icon facts for runtime, pid, host and place", async () => {
    serve(agents(orders, billing, edge));
    renderPage();
    expect(await screen.findAllByRole("article")).toHaveLength(3);
    const prod = screen.getByRole("region", { name: "ns-prod" });

    const connected = within(prod).getByRole("article", { name: orders.agentId });
    expect(within(connected).getByRole("heading", { name: "orders" })).toBeInTheDocument();
    expect(within(connected).getByRole("img", { name: "Connected" })).toBeInTheDocument();
    expect(factsOf(connected)).toEqual({ Runtime: "java 21", PID: "4242", Host: "web-0", Namespace: "prod", "Other attributes": "+1" });
    expect(connected.querySelector("[data-fact='Other attributes']")).toHaveAttribute("title", "team: payments");
    expect(connected).toHaveTextContent("agent is older than the server");

    const known = within(prod).getByRole("article", { name: billing.agentId });
    expect(within(known).getByRole("img", { name: "Not connected" })).toBeInTheDocument();
    expect(known).toHaveTextContent("deployed");
    expect(factsOf(known)).toEqual({ Runtime: "java", Endpoint: "http://10.0.0.5:9000" });
    expect(within(known).getByRole("heading", { name: "billing" })).toBeInTheDocument();
    expect(within(known).queryByRole("button", { name: "Arm capture" })).not.toBeInTheDocument();

    const host = screen.getByRole("region", { name: "host-1" });
    expect(factsOf(within(host).getByRole("article", { name: edge.agentId }))).toEqual({ Runtime: "go 1.24" });
    expect(within(host).queryByRole("button", { name: "JVM diagnostics" })).not.toBeInTheDocument();
  });

  it("keeps each card to a title row and a facts row, without listing the agent's probes", async () => {
    serve(agents(orders));
    renderPage();
    const card = await screen.findByRole("article", { name: orders.agentId });
    expect(card.children).toHaveLength(2);
    expect(card).not.toHaveTextContent("JFR profile");
    expect(within(card).queryAllByRole("link")).toEqual([]);
  });

  it("opens a Java agent's JVM diagnostics and arms captures for a connected agent", async () => {
    serve(agents(orders, billing));
    renderPage();
    const row = await screen.findByRole("article", { name: orders.agentId });
    fireEvent.click(within(row).getByRole("button", { name: "Arm capture" }));
    expect(screen.getByTestId("path")).toHaveTextContent("/arm/java%2Forders-4242");

    fireEvent.click(within(row).getByRole("button", { name: "JVM diagnostics" }));
    expect(screen.getByTestId("path")).toHaveTextContent("/jvm/java%2Forders-4242");
  });

  it("offers to deploy the Java agent when none is found", async () => {
    serve(agents());
    renderPage();
    expect(await screen.findByText(/No agents found/)).toBeInTheDocument();
    expect(screen.queryByRole("article")).not.toBeInTheDocument();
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
    expect(await screen.findByRole("article", { name: orders.agentId })).toBeInTheDocument();
    expect(fetchMock.mock.calls.length).toBeGreaterThanOrEqual(2);
  });

  it("shows the shared Loading indicator while the agents are read", () => {
    serve(() => new Response(new ReadableStream()));
    renderPage();
    expect(screen.getByRole("status", { name: "Loading" })).toHaveTextContent("Loading agents…");
  });
});
