import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { RouterProvider, useBrowserRouter, useMemoryRouter } from "@flanksource/clicky-ui/rpc";
import OtelPage from "./OtelPage";
import { matchRoute } from "../routes";
import { inBody, inSlot, SlotHost } from "../top/testSlots";
import type { SearchResult } from "./api";

// The table draws the rows that its height has room for, and asks for more once its
// end is in view. jsdom has no layout, so everything is in view here.
beforeEach(() => {
  vi.spyOn(Element.prototype, "clientHeight", "get").mockReturnValue(640);
  vi.stubGlobal("IntersectionObserver", class {
    constructor(private readonly seen: (entries: { isIntersecting: boolean }[]) => void) {}
    observe() { queueMicrotask(() => this.seen([{ isIntersecting: true }])); }
    unobserve() {}
    disconnect() {}
  });
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
});

const summary = {
  traceId: "8d7616992490c496e2ca9b9d9db42c7f",
  service: "checkout",
  operation: "POST /orders",
  startedAt: "2026-10-29T10:00:00Z",
  durationMs: 100,
  spanCount: 2,
  errors: 1,
  services: ["checkout", "payments"],
};

const searched: SearchResult = {
  traces: [summary],
  total: 1,
};

const offered = { filters: { operations: { options: { "POST /orders": {}, charge: {} }, counts: { "POST /orders": 1, charge: 98 } } }, refreshAfterMs: 60_000 };

const detail = {
  summary,
  missingParents: [],
  spans: [
    { traceId: summary.traceId, spanId: "root", service: "checkout", operation: "POST /orders", startedAt: summary.startedAt, durationMs: 100, status: "ok" },
    {
      traceId: summary.traceId, spanId: "child", parentId: "root", service: "payments", operation: "charge", startedAt: summary.startedAt, durationMs: 40, status: "error",
      attributes: { "http.status_code": 500 }, resource: { replicas: 3 },
      otlp: { traceId: summary.traceId, spanId: "child", "scope.name": "example-sdk", events: [{ name: "declined" }] },
    },
  ],
};

function respond(url: string): unknown {
  if (url.endsWith("/sources")) return [{ id: "records", name: "Recorded traces", type: "records" }];
  if (url.endsWith("/api/traces?kind=spans")) return { runs: [{ runId: "run-2026-10-29T10-00-00Z" }, { runId: "receiver" }] };
  if (url.endsWith("/form")) return { schema: { type: "object", properties: {} }, defaults: { source: "records", lookback: "1h", limit: 100, minSpans: 2 } };
  if (url.includes("/trace/")) return detail;
  if (url.includes("__lookup=")) return offered;
  return searched;
}

function serve(answer: (url: string) => Response = url => new Response(JSON.stringify(respond(url)), { headers: { "Content-Type": "application/json" } })) {
  const fetchMock = vi.fn((url: string) => Promise.resolve(answer(url)));
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

/** The query of the latest search request. */
function lastSearch(fetchMock: ReturnType<typeof serve>): URLSearchParams {
  const url = fetchMock.mock.calls.map(call => call[0]).filter(url => url.startsWith("/api/otel?") && !url.includes("__lookup=")).at(-1);
  if (!url) throw new Error("no search request");
  return new URLSearchParams(url.slice("/api/otel?".length));
}

function renderPage(path = "/otel") {
  function Harness() {
    const router = useMemoryRouter(path);
    const route = matchRoute(router.pathname.split("?")[0]!);
    return (
      <RouterProvider adapter={router}>
        <SlotHost><OtelPage traceId={route.page === "otel" ? route.traceId : undefined} /></SlotHost>
      </RouterProvider>
    );
  }
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <Harness />
    </QueryClientProvider>,
  );
}

/** Opens a filter's menu; the options are those of its own listbox, not the table's page-size menu. */
function openFilter(filter: string) {
  const input = screen.getByRole("combobox", { name: filter });
  fireEvent.focus(input);
  if (input.getAttribute("aria-expanded") !== "true") fireEvent.click(input);
  return { input, options: () => within(document.getElementById(input.getAttribute("aria-controls")!)!) };
}

/** Chooses an option of a multi-select filter, then closes its menu, which applies the filter. */
async function choose(filter: string, option: string | RegExp) {
  const { input, options } = openFilter(filter);
  fireEvent.click(await options().findByRole("option", { name: option }));
  fireEvent.keyDown(input, { key: "Escape" });
}

/** A single-select filter commits the option the moment it is pressed. */
async function pick(filter: string, option: string) {
  fireEvent.mouseDown(await openFilter(filter).options().findByRole("option", { name: option }));
}

describe("trace search", () => {
  it("puts its title in the shell's nav slot and nothing of it in the body", async () => {
    serve();
    renderPage();
    await screen.findByRole("link", { name: /POST \/orders/ });
    expect(inSlot("nav").getByRole("heading", { name: "OpenTelemetry traces", level: 1 })).toBeInTheDocument();
    expect(inBody().queryByRole("heading", { name: "OpenTelemetry traces" })).not.toBeInTheDocument();
  });

  it("searches on load with single-span traces hidden, and lists each trace with its errors and a duration plot", async () => {
    const fetchMock = serve();
    renderPage();

    expect(await screen.findByRole("link", { name: /POST \/orders/ })).toHaveAttribute("href", `/otel/${summary.traceId}?source=records&lookback=1h&limit=100&minSpans=2`);
    expect(Object.fromEntries(lastSearch(fetchMock))).toEqual({ source: "records", lookback: "1h", limit: "100", minSpans: "2" });
    expect(screen.getByRole("checkbox", { name: "Hide single-span traces" })).toBeChecked();
    expect(screen.getByText("1 error")).toBeInTheDocument();
    expect(screen.getByRole("figure", { name: "Duration over time" })).toBeInTheDocument();
  });

  it("lists the traces after the first ones by the token of the search, and keeps it out of the URL", async () => {
    const next = { ...summary, traceId: "11111111111111112222222222222222", operation: "GET /stock" };
    const json = (body: unknown) => new Response(JSON.stringify(body), { headers: { "Content-Type": "application/json" } });
    const fetchMock = serve(url => {
      if (url.includes("continuationToken=")) return json({ traces: [next], total: 2 });
      const body = respond(url);
      return json(body === searched ? { ...searched, total: 2, nextToken: "opaque" } : body);
    });
    renderPage();

    expect(await screen.findByRole("link", { name: /GET \/stock/ })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /POST \/orders/ })).toBeInTheDocument();
    expect(Object.fromEntries(lastSearch(fetchMock))).toEqual({ source: "records", continuationToken: "opaque" });
    expect(screen.getByRole("link", { name: /GET \/stock/ }).getAttribute("href")).not.toContain("opaque");
  });

  it("asks for the operations of the window when the Operation filter opens", async () => {
    const fetchMock = serve();
    renderPage();
    await screen.findByRole("link", { name: /POST \/orders/ });
    expect(fetchMock.mock.calls.some(([url]) => url.includes("__lookup="))).toBe(false);
    const { options } = openFilter("Operation");
    expect(await options().findByRole("option", { name: /charge/ })).toBeInTheDocument();
    expect(options().getByRole("option", { name: /POST \/orders/ })).toBeInTheDocument();
    const lookup = new URLSearchParams(fetchMock.mock.calls.map(([url]) => url).find(url => url.includes("__lookup="))!.split("?")[1]);
    expect(Object.fromEntries(lookup)).toMatchObject({ source: "records", lookback: "1h", __lookup: "filters", __lookup_filter: "operations" });
  });

  it("filters to an operation chosen from the filter, and back to all", async () => {
    const fetchMock = serve();
    renderPage();
    await screen.findByRole("link", { name: /POST \/orders/ });
    await choose("Operation", /POST \/orders/);
    await waitFor(() => expect(lastSearch(fetchMock).get("operations")).toBe(JSON.stringify({ "POST /orders": "include" })));

    // The one control that clears a filter, and it belongs to the Operation control, the only one with a value.
    const clear = screen.getByRole("button", { name: "Clear" });
    expect(screen.getByRole("combobox", { name: "Operation" }).parentElement!.parentElement).toContainElement(clear);
    fireEvent.click(clear);
    await waitFor(() => expect(lastSearch(fetchMock).has("operations")).toBe(false));
  });

  it("keeps the filters of another span through the URL", async () => {
    const fetchMock = serve();
    const and = JSON.stringify([{ statuses: { error: "include" } }]);
    window.history.replaceState(null, "", `/otel?and=${encodeURIComponent(and)}`);
    renderPage();
    expect(await screen.findByRole("link", { name: /POST \/orders/ })).toHaveAttribute("href", expect.stringContaining(new URLSearchParams({ and }).toString()));
    expect(lastSearch(fetchMock).get("and")).toBe(and);
    expect(screen.getByRole("group", { name: "And span 2" })).toBeInTheDocument();
  });

  it("includes single-span traces once Hide single-span traces is turned off", async () => {
    const fetchMock = serve();
    renderPage();
    await screen.findByRole("link", { name: /POST \/orders/ });
    fireEvent.click(screen.getByRole("checkbox", { name: "Hide single-span traces" }));
    await waitFor(() => expect(lastSearch(fetchMock).has("minSpans")).toBe(false));
  });

  it("keeps Hide single-span traces off through the browser router's navigation and a reload", async () => {
    const fetchMock = serve();
    window.history.replaceState(null, "", "/otel");
    function BrowserHarness() {
      return <RouterProvider adapter={useBrowserRouter()}><SlotHost><OtelPage /></SlotHost></RouterProvider>;
    }
    const page = () => <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><BrowserHarness /></QueryClientProvider>;
    const { unmount } = render(page());
    await screen.findByRole("link", { name: /POST \/orders/ });
    fireEvent.click(screen.getByRole("checkbox", { name: "Hide single-span traces" }));
    await waitFor(() => expect(lastSearch(fetchMock).has("minSpans")).toBe(false));
    expect(screen.getByRole("checkbox", { name: "Hide single-span traces" })).not.toBeChecked();
    expect(new URLSearchParams(window.location.search).get("minSpans")).toBe("");

    unmount();
    render(page());
    await screen.findByRole("link", { name: /POST \/orders/ });
    expect(screen.getByRole("checkbox", { name: "Hide single-span traces" })).not.toBeChecked();
    expect(lastSearch(fetchMock).has("minSpans")).toBe(false);
  });

  it("searches the receiver run when Received is chosen", async () => {
    const fetchMock = serve();
    renderPage();
    await screen.findByRole("link", { name: /POST \/orders/ });
    await pick("Source", "Received");
    await waitFor(() => expect(lastSearch(fetchMock).get("run")).toBe("receiver"));
  });

  it("shows the server's refusal of the form with a Retry that reads it again", async () => {
    let refuse = true;
    const fetchMock = serve(url => refuse && url.endsWith("/form") ? new Response("form unavailable", { status: 503 }) : new Response(JSON.stringify(respond(url)), { headers: { "Content-Type": "application/json" } }));
    renderPage();
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Could not load the trace search");
    expect(alert).toHaveTextContent("form unavailable");
    refuse = false;
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("link", { name: /POST \/orders/ })).toBeInTheDocument();
    expect(fetchMock.mock.calls.filter(([url]) => url.endsWith("/form"))).toHaveLength(2);
  });

  it("shows the shared Loading indicator until the form and sources arrive", () => {
    serve(() => new Response(new ReadableStream()));
    renderPage();
    expect(screen.getByRole("status", { name: "Loading" })).toHaveTextContent("Loading trace search…");
    expect(inSlot("nav").getByRole("heading", { name: "OpenTelemetry traces" })).toBeInTheDocument();
  });
});

describe("trace detail", () => {
  it("opens a trace's span hierarchy and attributes from its row, with a way back in the nav slot", async () => {
    serve();
    renderPage();
    fireEvent.click(await screen.findByRole("link", { name: /POST \/orders/ }));
    expect(await screen.findByText("charge")).toBeInTheDocument();
    expect(inSlot("nav").getByRole("link", { name: "Back to trace search" })).toHaveAttribute("href", "/otel?source=records&lookback=1h&limit=100&minSpans=2");
    expect(inSlot("nav").getByRole("heading", { name: "OpenTelemetry traces", level: 1 })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /charge.*40 ms/ }));
    expect(await screen.findByText("http.status_code")).toBeInTheDocument();
    // Every section of the span starts expanded, so its OpenTelemetry metadata shows without a click.
    expect(screen.getByText("scope.name")).toBeInTheDocument();
    expect(screen.getByText("example-sdk")).toBeInTheDocument();
  });

  it("shows a failed trace read with a Retry that reads it again", async () => {
    let refuse = true;
    const fetchMock = serve(url => refuse && url.includes("/trace/") ? new Response("trace expired", { status: 404 }) : new Response(JSON.stringify(respond(url)), { headers: { "Content-Type": "application/json" } }));
    renderPage(`/otel/${summary.traceId}`);
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Could not load the trace");
    expect(alert).toHaveTextContent("trace expired");
    refuse = false;
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("charge")).toBeInTheDocument();
    expect(fetchMock.mock.calls.filter(([url]) => url.includes("/trace/"))).toHaveLength(2);
  });
});

describe("trace jump", () => {
  it("jumps to a trace by its ID and refuses one that is not", async () => {
    const fetchMock = serve();
    renderPage();
    const input = await screen.findByRole("searchbox", { name: "Trace ID" });
    fireEvent.change(input, { target: { value: "not-a-trace" } });
    fireEvent.click(screen.getByRole("button", { name: "Open" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("A trace ID is 16 or 32 hex characters.");

    fireEvent.change(input, { target: { value: summary.traceId.toUpperCase() } });
    fireEvent.click(screen.getByRole("button", { name: "Open" }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith(expect.stringContaining(`/api/otel/trace/${summary.traceId}?`), undefined));
  });

  it("refuses a search URL whose filter is not an include/exclude object", async () => {
    serve();
    window.history.replaceState(null, "", `/otel?services=${encodeURIComponent('{"checkout":"only"}')}`);
    renderPage();
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Invalid trace search URL");
    expect(alert).toHaveTextContent("services must be a JSON object of values to include or exclude");
    expect(screen.getByRole("link", { name: "Clear search" })).toHaveAttribute("href", "/otel");
  });
});
