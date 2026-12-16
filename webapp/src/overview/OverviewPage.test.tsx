import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { RouterProvider, useBrowserRouter } from "@flanksource/clicky-ui/rpc";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import OverviewPage from "./OverviewPage";
import type { RunTraces } from "../traces/api";
import { errorCardOf } from "../test/errorCard";
import { PageChromeContext, usePageChromeHost, type PageSlotName } from "../layout/page-chrome";

const run: RunTraces = {
  runId: "recorded-build", mount: "/api/traces/recorded-build", dir: "/recorded-build", status: "succeeded",
  command: ["make", "build"], startedAt: "2026-11-08T12:00:00Z", endedAt: "2026-11-08T12:00:03Z", exitCode: 0,
  captures: [{ kind: "http", ref: { kind: "http", stream: "proxy" } }],
};
const trace = {
  traceId: "checkout-trace", service: "checkout", operation: "POST /orders", startedAt: "2026-11-08T12:00:01Z",
  durationMs: 125, spanCount: 4, errors: 1, services: ["checkout", "payments"],
};

function serve({ traceError = false, empty = false, runsError = false, runs, start }: { traceError?: boolean; empty?: boolean; runsError?: boolean; runs?: RunTraces[]; start?: () => Response } = {}) {
  const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
    if (init?.method === "DELETE") return new Response(null, { status: 202 });
    if (url === "/api/traces" && init?.method === "POST") return start!();
    if (url === "/health") return Response.json({ status: "healthy", version: "test" });
    if (url === "/api/otel/form") return Response.json({ schema: {}, defaults: { source: "records", lookback: "1h", minSpans: 2, limit: 100 } });
    if (url === "/api/otel/sources") return Response.json([{ id: "records", name: "Recorded traces", type: "records" }, { id: "remote", name: "Remote telemetry", type: "tempo" }]);
    if (url.startsWith("/api/otel?")) return traceError
      ? new Response("Trace source unavailable", { status: 503 })
      : Response.json({ traces: empty ? [] : [trace], total: empty ? 0 : 1, services: [], rootOperations: [], attributes: [] });
    if (url === "/api/traces" && runsError) return new Response("run store unreadable", { status: 500 });
    if (url === "/api/traces") return Response.json({ runs: runs ?? (empty ? [] : [run, { ...run, runId: "receiver", standing: true, status: "running" }]) });
    if (url.endsWith("/processes")) return Response.json({ armed: false, rows: [] });
    if (url.endsWith("/traces/kinds")) return Response.json([]);
    if (url.includes("/records?")) return Response.json({ rows: [], nextCursor: "" });
    if (url === "/api/traces/start") return Response.json({ schema: { type: "object", required: ["command"], properties: { command: { type: "string", title: "Command" } } }, defaults: { command: "" } });
    if (url === "/api/traces/definitions") return Response.json([]);
    return new Response(`Unexpected request: ${url}`, { status: 404 });
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function Providers({ children }: { children: React.ReactNode }) {
  const router = useBrowserRouter();
  return <RouterProvider adapter={router}>{children}</RouterProvider>;
}

function renderPage() {
  return render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><Providers><OverviewPage /></Providers></QueryClientProvider>);
}

const slots: PageSlotName[] = ["nav", "header", "actions"];

function renderInChrome() {
  function Chrome() {
    const { chrome, refs } = usePageChromeHost();
    return <PageChromeContext.Provider value={chrome}>
      {slots.map(name => <div key={name} data-testid={`slot-${name}`} ref={refs[name]} />)}
      <main><OverviewPage /></main>
    </PageChromeContext.Provider>;
  }
  return render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><Providers><Chrome /></Providers></QueryClientProvider>);
}

beforeEach(() => window.history.replaceState(null, "", "/"));
afterEach(() => vi.unstubAllGlobals());

describe("overview activity", () => {
  it("interleaves OpenTelemetry traces and recorded runs newest first with their own detail links", async () => {
    serve();
    renderPage();
    await screen.findByText("POST /orders");
    const rows = screen.getAllByRole("row").slice(1);
    expect(rows).toHaveLength(2);
    expect(rows[0]).toHaveTextContent("POST /orders");
    expect(rows[0]).toHaveTextContent("OpenTelemetry");
    expect(rows[1]).toHaveTextContent("make build");
    expect(rows[1]).toHaveTextContent("Recorded run");
    const links = screen.getAllByRole("link").map(link => link.getAttribute("href"));
    expect(links).toContain("/otel/checkout-trace?source=records&lookback=1h&minSpans=2&limit=100");
    expect(links).toContain("/?run=recorded-build");
    expect(screen.queryByText("receiver")).not.toBeInTheDocument();
  });

  it("puts the title in the shell's nav slot, the tabs and filters in its actions slot, and fills the page with the table", async () => {
    serve();
    renderInChrome();
    await screen.findByText("POST /orders");
    const main = within(screen.getByRole("main"));
    expect(within(screen.getByTestId("slot-nav")).getByRole("heading", { name: "Overview", level: 1 })).toBeInTheDocument();
    expect(main.queryByRole("heading", { name: "Overview" })).not.toBeInTheDocument();
    const actions = within(screen.getByTestId("slot-actions"));
    expect(actions.getByRole("tab", { name: "All activity" })).toBeInTheDocument();
    expect(actions.getByRole("searchbox", { name: "Filter activity" })).toBeInTheDocument();
    expect(actions.getByRole("button", { name: "Record a run" })).toBeInTheDocument();
    expect(actions.getByRole("link", { name: "Search traces" })).toBeInTheDocument();
    expect(screen.getByTestId("slot-header")).toBeEmptyDOMElement();
    expect(main.getByRole("table").closest(".min-h-0.flex-1")).not.toBeNull();
    expect(screen.getByRole("main").querySelector('[class*="h-[min("]')).toBeNull();
  });

  it("persists type and text filters and restores them on navigation without hiding the controls", async () => {
    serve();
    renderPage();
    await screen.findByText("POST /orders");
    fireEvent.click(screen.getByRole("tab", { name: /Recorded runs/ }));
    fireEvent.change(screen.getByRole("searchbox", { name: "Filter activity" }), { target: { value: "build" } });
    expect(screen.getAllByRole("link").some(link => link.getAttribute("href") === "/?activity=run&activityQ=build&run=recorded-build")).toBe(true);
    fireEvent.change(screen.getByRole("searchbox", { name: "Filter activity" }), { target: { value: "missing" } });
    expect(await screen.findByText("No activity matches these filters.")).toBeInTheDocument();
    expect(new URLSearchParams(window.location.search).get("activity")).toBe("run");
    expect(new URLSearchParams(window.location.search).get("activityQ")).toBe("missing");
    act(() => {
      window.history.pushState(null, "", "/?activity=otel&activityQ=checkout");
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    expect(await screen.findByText("POST /orders")).toBeInTheDocument();
    expect(screen.queryByText("make build")).not.toBeInTheDocument();
    expect(screen.getByRole("searchbox", { name: "Filter activity" })).toHaveValue("checkout");
  });

  it("passes the selected telemetry source and window to search and detail links", async () => {
    const fetchMock = serve();
    renderPage();
    await screen.findByText("POST /orders");
    fireEvent.change(screen.getByRole("combobox", { name: "Trace source" }), { target: { value: "remote" } });
    fireEvent.change(screen.getByRole("combobox", { name: "Trace window" }), { target: { value: "24h" } });
    await waitFor(() => expect(fetchMock.mock.calls.some(([url]) => url.startsWith("/api/otel?") && new URL(url, window.location.origin).searchParams.get("source") === "remote" && new URL(url, window.location.origin).searchParams.get("lookback") === "24h")).toBe(true));
    await waitFor(() => expect(screen.getAllByRole("link").some(link => link.getAttribute("href")?.includes("/otel/checkout-trace?source=remote&lookback=24h"))).toBe(true));
  });

  it("shows recorded runs and an explicit retry when telemetry fails", async () => {
    serve({ traceError: true });
    renderPage();
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Trace source unavailable");
    expect(await screen.findByText("make build")).toBeInTheDocument();
    expect(within(errorCardOf(alert)).getByRole("button", { name: "Retry" })).toBeInTheDocument();
  });

  it("shows telemetry rows and an explicit retry when the run listing fails", async () => {
    const fetchMock = serve({ runsError: true });
    renderPage();
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("list trace runs failed (500): run store unreadable");
    expect(await screen.findByText("POST /orders")).toBeInTheDocument();
    const listings = () => fetchMock.mock.calls.filter(([url]) => url === "/api/traces").length;
    const before = listings();
    fireEvent.click(within(errorCardOf(alert)).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(listings()).toBeGreaterThan(before));
  });

  it("names an unknown activity type from the URL and keeps the controls", async () => {
    window.history.replaceState(null, "", "/?activity=bogus");
    serve();
    renderPage();
    expect(await screen.findByRole("alert")).toHaveTextContent("Unknown activity type: bogus");
    expect(screen.getByRole("searchbox", { name: "Filter activity" })).toBeInTheDocument();
  });

  it("opens the existing run view from a deep link and returns to the overview", async () => {
    window.history.replaceState(null, "", "/?run=recorded-build&activity=run");
    serve();
    renderPage();
    expect(await screen.findByText(/exited with code 0/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Back to overview" })).toHaveAttribute("href", "/?activity=run");
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("link", { name: "Back to overview" }));
    expect(await screen.findByRole("tab", { name: "Recorded runs" })).toHaveAttribute("aria-selected", "true");
    expect(await screen.findByText("make build")).toBeInTheDocument();
  });

  it("links a run's saved definition and its captures' query pages from the run detail", async () => {
    window.history.replaceState(null, "", "/?run=recorded-build");
    serve({ runs: [{ ...run, definition: { name: "checkout flow", resourceVersion: "v1", spec: {} } }] });
    renderPage();
    expect(await screen.findByRole("link", { name: "Definition checkout flow" })).toHaveAttribute("href", "/definitions/checkout%20flow");
    fireEvent.click(screen.getByRole("tab", { name: "Captures" }));
    expect(await screen.findByRole("link", { name: "Open in query" })).toHaveAttribute("href", "/records/recorded-build/http/proxy");
  });

  it("stops a running recorded run from its detail view", async () => {
    window.history.replaceState(null, "", "/?run=live-run");
    const live: RunTraces = { ...run, runId: "live-run", mount: "/api/traces/live-run", status: "running", command: ["sleep", "60"], live: { sessions: { tree: "t", samples: "s", stacks: "k" } } };
    const fetchMock = serve({ runs: [live] });
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "Stop" }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith(live.mount, { method: "DELETE" }));
  });

  it("shows the shared loading indicator, then says a deep-linked run is not available", async () => {
    window.history.replaceState(null, "", "/?run=gone-run");
    serve();
    renderPage();
    expect(screen.getByRole("status", { name: "Loading" })).toHaveTextContent("Loading trace run…");
    expect(await screen.findByText("Run gone-run is not available.")).toBeInTheDocument();
  });

  it("keeps the Record a run dialog open with the field errors inside when the start is refused", async () => {
    serve({ empty: true, start: () => Response.json({ errors: [{ instancePath: "/command", message: "command must not be empty" }, { instancePath: "", message: "start refused by the server" }] }, { status: 400 }) });
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "Record a run" }));
    const dialog = await screen.findByRole("dialog", { name: "Record a run" });
    fireEvent.click(await within(dialog).findByRole("button", { name: "Start run" }));
    expect(await within(dialog).findByText("command must not be empty")).toBeInTheDocument();
    expect(within(dialog).getByRole("alert")).toHaveTextContent("start refused by the server");
    expect(screen.getByRole("dialog", { name: "Record a run" })).toBeInTheDocument();
    expect(new URLSearchParams(window.location.search).has("run")).toBe(false);
  });

  it("shows a start that fails outside validation with its status, and keeps the dialog open", async () => {
    serve({ empty: true, start: () => new Response("scheduler down", { status: 503 }) });
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "Record a run" }));
    const dialog = await screen.findByRole("dialog", { name: "Record a run" });
    fireEvent.click(await within(dialog).findByRole("button", { name: "Start run" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("start run failed (503): scheduler down");
  });

  it("closes the Record a run dialog and opens the run when the start succeeds", async () => {
    serve({ empty: true, start: () => Response.json({ ...run, runId: "new-run", mount: "/api/traces/new-run" }, { status: 201 }) });
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "Record a run" }));
    const dialog = await screen.findByRole("dialog", { name: "Record a run" });
    fireEvent.change(await within(dialog).findByRole("textbox", { name: /Command/ }), { target: { value: "make build" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Start run" }));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Record a run" })).not.toBeInTheDocument());
    await waitFor(() => expect(new URLSearchParams(window.location.search).get("run")).toBe("new-run"));
  });

  it("keeps filters and the record action available when there is no activity", async () => {
    serve({ empty: true });
    renderPage();
    expect(await screen.findByText("No traces or recorded runs yet.")).toBeInTheDocument();
    expect(screen.getByRole("searchbox", { name: "Filter activity" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Record a run" }));
    const dialog = await screen.findByRole("dialog", { name: "Record a run" });
    expect(await within(dialog).findByRole("textbox", { name: /Command/ })).toBeInTheDocument();
  });
});
