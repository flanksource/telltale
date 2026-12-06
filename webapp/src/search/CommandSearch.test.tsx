import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { RouterProvider, useMemoryRouter } from "@flanksource/clicky-ui/rpc";
import { afterEach, describe, expect, it, vi } from "vitest";
import { errorCardOf } from "../test/errorCard";
import { CommandSearch } from "./CommandSearch";

afterEach(() => vi.unstubAllGlobals());

function json(value: unknown, status = 200): Response {
  return new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });
}

const processes = {
  sampledAt: "2026-10-30T10:00:00Z", tick: 3,
  processes: [{ key: "4242:1", pid: 4242, ppid: 1, name: "node", command: "node server.js", groupKey: "other:user:node", origin: { owner: "acme", scope: "user" }, processes: 1, rssBytes: 1024 }],
};

const runs = { runs: [{ runId: "run-curl", mount: "/api/traces/run-curl", dir: "/data/run-curl", status: "succeeded", command: ["curl", "https://example.com"] }] };

const agent = (agentId: string, service: string, lang: string) => ({
  agentId, service, connected: true, group: "ns-prod", runtime: { lang, version: "1" }, resource: {}, labels: {}, probes: [],
});

const agents = [agent("java/orders-4242", "orders", "java"), agent("go/edge-1", "edge", "go")];

function serve(processesResponse: () => Response = () => json(processes), agentsResponse: () => Response = () => json(agents)) {
  const fetchMock = vi.fn((url: string) => {
    if (url.startsWith("/api/top/processes")) return Promise.resolve(processesResponse());
    if (url === "/api/traces") return Promise.resolve(json(runs));
    if (url === "/api/agents") return Promise.resolve(agentsResponse());
    return Promise.resolve(new Response("", { status: 404 }));
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function renderSearch() {
  function Harness() {
    const router = useMemoryRouter("/");
    return <RouterProvider adapter={router}><output data-testid="path">{router.pathname}</output><CommandSearch /></RouterProvider>;
  }
  return render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><Harness /></QueryClientProvider>);
}

function openWithHotkey() {
  fireEvent.keyDown(document, { key: "k", ctrlKey: true });
  return screen.findByRole("combobox");
}

describe("the ⌘K search", () => {
  it("opens on the hotkey and lists the trace runs", async () => {
    serve();
    renderSearch();
    await openWithHotkey();
    expect(await screen.findByRole("option", { name: /run-curl/ })).toHaveTextContent("curl https://example.com");
  });

  it("searches live processes on the server and opens the chosen one's page", async () => {
    const fetchMock = serve();
    renderSearch();
    fireEvent.change(await openWithHotkey(), { target: { value: "server.js" } });

    const option = await screen.findByRole("option", { name: /pid 4242/ });
    expect(fetchMock).toHaveBeenCalledWith("/api/top/processes?q=server.js&all=true", expect.anything());
    fireEvent.click(option);

    await waitFor(() => expect(screen.getByTestId("path")).toHaveTextContent("/top/4242"));
  });

  it("lists each connected Java agent's JVM tabs and opens the chosen one", async () => {
    serve();
    renderSearch();
    fireEvent.change(await openWithHotkey(), { target: { value: "heap" } });

    const option = await screen.findByRole("option", { name: /Heap/ });
    expect(option).toHaveTextContent("orders · java/orders-4242");
    expect(screen.getAllByRole("option", { name: /Heap/ })).toHaveLength(1);
    fireEvent.click(option);

    await waitFor(() => expect(screen.getByTestId("path")).toHaveTextContent("/jvm/java%2Forders-4242/heap"));
  });

  it("opens a top-level page by name", async () => {
    serve();
    renderSearch();
    fireEvent.change(await openWithHotkey(), { target: { value: "defin" } });
    fireEvent.click(await screen.findByRole("option", { name: /Definitions/ }));
    await waitFor(() => expect(screen.getByTestId("path")).toHaveTextContent("/definitions"));
  });

  it("does not read the agents until the palette is opened", async () => {
    const fetchMock = serve();
    renderSearch();
    await Promise.resolve();
    expect(fetchMock.mock.calls.filter(([url]) => url === "/api/agents")).toHaveLength(0);
    await openWithHotkey();
    await waitFor(() => expect(fetchMock.mock.calls.filter(([url]) => url === "/api/agents")).toHaveLength(1));
  });

  it("surfaces a failed agent list, and lists the JVM tabs after a Retry", async () => {
    let refuse = true;
    const fetchMock = serve(undefined, () => (refuse ? new Response("registry down", { status: 503 }) : json(agents)));
    renderSearch();
    fireEvent.change(await openWithHotkey(), { target: { value: "heap" } });
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Could not list the agents, so no JVM tabs are offered");
    expect(alert).toHaveTextContent("List agents failed (503): registry down");

    refuse = false;
    fireEvent.click(within(errorCardOf(alert)).getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("option", { name: /Heap/ })).toHaveTextContent("orders · java/orders-4242");
    expect(fetchMock.mock.calls.filter(([url]) => url === "/api/agents")).toHaveLength(2);
  });

  it("reads the agent list once for repeated opens of the palette, which makes the server discover agents each time", async () => {
    const fetchMock = serve();
    renderSearch();
    const agentReads = () => fetchMock.mock.calls.filter(([url]) => url === "/api/agents").length;
    await openWithHotkey();
    await waitFor(() => expect(agentReads()).toBe(1));
    fireEvent.keyDown(document, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("combobox")).not.toBeInTheDocument());
    await openWithHotkey();
    await screen.findByRole("option", { name: /run-curl/ });
    expect(agentReads()).toBe(1);
  });

  it("surfaces a failed trace-run list with a Retry", async () => {
    let refuse = true;
    const fetchMock = serve();
    const fallback = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation((url: string) => (url === "/api/traces" && refuse ? Promise.resolve(new Response("store offline", { status: 500 })) : fallback(url)));
    renderSearch();
    await openWithHotkey();
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Could not list the trace runs");
    refuse = false;
    fireEvent.click(within(errorCardOf(alert)).getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("option", { name: /run-curl/ })).toBeInTheDocument();
  });

  it("surfaces a failed process search", async () => {
    serve(() => new Response("top unavailable", { status: 503 }));
    renderSearch();
    fireEvent.change(await openWithHotkey(), { target: { value: "node" } });
    expect(await screen.findByRole("alert")).toHaveTextContent("read processes failed (503): top unavailable");
  });
});
