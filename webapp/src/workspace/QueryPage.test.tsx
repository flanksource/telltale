import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { RouterProvider, useMemoryRouter } from "@flanksource/clicky-ui/rpc";
import { afterEach, describe, expect, it, vi } from "vitest";
import { errorCardOf } from "../test/errorCard";
import { inSlot, SlotHost } from "../top/testSlots";
import QueryPage from "./QueryPage";

vi.mock("@flanksource/clicky-ui/profiles", async importOriginal => {
  const original = await importOriginal<typeof import("@flanksource/clicky-ui/profiles")>();
  return { ...original, ConnectionQueryWorkspace: ({ execute, options, onOptionsChange, lookupFilterValues }: import("@flanksource/clicky-ui/profiles").ConnectionQueryWorkspaceProps) => <>
    <output data-testid="options">{JSON.stringify(options)}</output>
    <button onClick={() => onOptionsChange({ limit: 25 })}>Edit options</button>
    <button onClick={() => void execute({ query: "SELECT 7 AS value", options: { limit: 25 }, pagination: { limit: 25, offset: 25 } })}>Run query</button>
    <button onClick={() => void lookupFilterValues?.({ query: "SELECT 7 AS value", options: {}, filters: {}, filterKey: "filter.value", search: "7", limit: 20 })}>Lookup</button>
  </> };
});

afterEach(() => vi.unstubAllGlobals());

const orders = { id: "ns/orders-db", name: "orders-db", namespace: "ns", type: "postgres" };
const logs = { id: "loki-1", name: "logs", type: "loki" };

function serveDashboard(answer: (url: string) => Response) {
  const fetchMock = vi.fn((url: string) => Promise.resolve(answer(url)));
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function renderQuery(selected?: string) {
  function Harness() {
    const router = useMemoryRouter(selected ? `/query/${encodeURIComponent(selected)}` : "/query");
    return <RouterProvider adapter={router}><output data-testid="path">{router.pathname}</output><SlotHost><QueryPage {...(selected ? { selected } : {})} /></SlotHost></RouterProvider>;
  }
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><Harness /></QueryClientProvider>);
}

describe("the query page chrome", () => {
  it("puts its title in the nav slot and chooses the connection from a searchable list", async () => {
    serveDashboard(url => (url.endsWith("/dashboard") ? Response.json({ connections: [orders, logs] }) : new Response("", { status: 404 })));
    renderQuery();
    expect(inSlot("nav").getByRole("heading", { name: "Query", level: 1 })).toBeInTheDocument();
    const picker = inSlot("actions").getByRole("combobox", { name: "Connection" });
    await waitFor(() => expect(picker).toBeEnabled());
    fireEvent.focus(picker);
    if (picker.getAttribute("aria-expanded") !== "true") fireEvent.click(picker);
    expect((await screen.findAllByRole("option")).map(option => option.textContent)).toEqual([expect.stringContaining("orders-db"), expect.stringContaining("logs")]);
    fireEvent.mouseDown(screen.getByRole("option", { name: /orders-db/ }));
    await waitFor(() => expect(screen.getByTestId("path")).toHaveTextContent("/query/ns%2Forders-db"));
  });

  it("shows the selected connection's name in the picker", async () => {
    serveDashboard(url => (url.endsWith("/dashboard") ? Response.json({ connections: [orders] }) : new Response("no browser", { status: 404 })));
    renderQuery(orders.id);
    const picker = inSlot("actions").getByRole("combobox", { name: "Connection" });
    await waitFor(() => expect(picker).toHaveValue("orders-db"));
  });

  it("offers a way to add a connection when there is none", async () => {
    serveDashboard(() => Response.json({ connections: [] }));
    renderQuery();
    expect(await screen.findByText(/No connections configured/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Add a connection" })).toHaveAttribute("href", "/connections");
    expect(inSlot("actions").getByRole("combobox", { name: "Connection" })).toBeInTheDocument();
  });

  it("shows a failed connection list with a Retry that reads it again", async () => {
    let refuse = true;
    const fetchMock = serveDashboard(() => (refuse ? new Response("store offline", { status: 503 }) : Response.json({ connections: [orders] })));
    renderQuery();
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("store offline");
    refuse = false;
    fireEvent.click(within(errorCardOf(alert)).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(fetchMock.mock.calls.length).toBeGreaterThanOrEqual(2));
    await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
  });

  it("shows a connection whose capabilities cannot be read with a Retry", async () => {
    serveDashboard(url => (url.endsWith("/dashboard") ? Response.json({ connections: [orders] }) : new Response("provider unreachable", { status: 502 })));
    renderQuery(orders.id);
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("provider unreachable");
    expect(within(errorCardOf(alert)).getByRole("button", { name: "Retry" })).toBeInTheDocument();
  });
});

describe("query workspace adapter", () => {
  it.each([
    ["sqlite", "snapshot", {}],
    ["postgres", "orders", { database: "orders" }],
  ])("runs %s queries with the actual database scope and server pagination", async (driver, database, expected) => {
    const fetchMock = vi.fn((url: string) => Promise.resolve(new Response(JSON.stringify(
      url.endsWith("/dashboard") ? { connections: [] }
        : url.endsWith("/browser") ? { kind: "query", provider: driver, catalog: true }
          : url.endsWith("/inspect") ? { kind: "sql", driver, database, dialect: "standard", databases: [database], schemas: [] }
            : url.endsWith("/filters/values") ? { options: [{ value: "7" }] }
              : { rows: [{ value: 7 }] },
    ), { headers: { "Content-Type": "application/json" } })));
    vi.stubGlobal("fetch", fetchMock);
    render(<QueryClientProvider client={new QueryClient()}><QueryPage selected="local" /></QueryClientProvider>);
    await waitFor(() => expect(screen.getByTestId("options")).toHaveTextContent(JSON.stringify(expected)));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith("/api/v1/connection/local/browser/inspect", undefined));
    fireEvent.click(screen.getByText("Edit options"));
    fireEvent.click(screen.getByText("Run query"));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith("/api/v1/connection/local/browser/query", expect.objectContaining({
      method: "POST", body: JSON.stringify({ query: "SELECT 7 AS value", options: { limit: 25, ...expected }, pagination: { limit: 25, offset: 25 } }),
    })));
    fireEvent.click(screen.getByText("Lookup"));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith("/api/v1/connection/local/browser/filters/values", expect.objectContaining({ method: "POST" })));
  });
});
