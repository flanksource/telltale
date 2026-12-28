import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { DensityProvider, ThemeProvider } from "@flanksource/clicky-ui/hooks";
import { RouterProvider, useMemoryRouter } from "@flanksource/clicky-ui/rpc";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import App from "./App";
import { AppRoutes, matchRoute } from "./routes";
import { sampleFrame } from "./top/testFrames";

afterEach(() => vi.unstubAllGlobals());

// The pages load lazily; load them once up front so no test waits on the first import.
beforeAll(async () => {
  await Promise.all([import("./overview/OverviewPage"), import("./top/TopPage"), import("./top/ProcessPage"), import("./traces/TracesPage")]);
}, 30000);

describe("matchRoute", () => {
  it.each([
    ["/", { page: "overview" }],
    ["/top", { page: "top" }],
    ["/top/", { page: "top" }],
    ["/top/123", { page: "process", target: "123" }],
    ["/top/launchd", { page: "process", target: "launchd" }],
    ["/top/com.apple.WebKit.Networking", { page: "process", target: "com.apple.WebKit.Networking" }],
    ["/top/Google%20Chrome%20Helper%20(GPU)", { page: "process", target: "Google Chrome Helper (GPU)" }],
    ["/top/a%2Fb", { page: "process", target: "a/b" }],
    ["/top/a/b", { page: "notFound", pathname: "/top/a/b" }],
    ["/top/%E0%A4%A", { page: "notFound", pathname: "/top/%E0%A4%A" }],
    ["/nope", { page: "notFound", pathname: "/nope" }],
  ])("reads %s", (pathname, route) => {
    expect(matchRoute(pathname)).toEqual(route);
  });
});

describe("matchRoute arm", () => {
  it.each([
    ["/arm", { page: "arm" }],
    ["/arm/java%2Forders-4242", { page: "arm", agent: "java/orders-4242" }],
    ["/arm/java%2Forders-4242/jvm_jfr", { page: "arm", agent: "java/orders-4242", probe: "jvm_jfr" }],
    ["/arm/a/b/c", { page: "notFound", pathname: "/arm/a/b/c" }],
    ["/arm/%E0%A4%A", { page: "notFound", pathname: "/arm/%E0%A4%A" }],
  ])("reads %s", (pathname, route) => {
    expect(matchRoute(pathname)).toStrictEqual(route);
  });
});

function json(value: unknown, status = 200): Response {
  return new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });
}

const processes = {
  sampledAt: "2026-10-25T10:00:01Z", tick: 1,
  processes: [{ key: "123:1", pid: 123, ppid: 1, name: "node", command: "node server.js", groupKey: "other:user:node", origin: { owner: "moshe", scope: "user" }, processes: 1, rssBytes: 1024 }],
};

function serve() {
  const fetchMock = vi.fn((url: string) => {
    if (url.startsWith("/api/top/processes")) return Promise.resolve(json(processes));
    if (url.startsWith("/api/top/facets")) return Promise.resolve(new Response("pid 123: not listed at the latest tick", { status: 404 }));
    if (url.startsWith("/api/top")) return Promise.resolve(json(sampleFrame()));
    if (url === "/health") return Promise.resolve(json({ status: "healthy", version: "test" }));
    if (url === "/api/otel/form") return Promise.resolve(json({ schema: {}, defaults: { source: "records", lookback: "1h", limit: 100, minSpans: 2 } }));
    if (url === "/api/otel/sources") return Promise.resolve(json([{ id: "records", name: "Recorded traces", type: "records" }]));
    if (url.startsWith("/api/otel?")) return Promise.resolve(json({ traces: [], total: 0 }));
    if (url === "/api/traces/definitions") return Promise.resolve(json([]));
    if (url.startsWith("/api/traces")) return Promise.resolve(json({ runs: [] }));
    return Promise.resolve(new Response("", { status: 404 }));
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function renderAt(initialPath: string) {
  function Harness() {
    const router = useMemoryRouter(initialPath);
    return <RouterProvider adapter={router}><output data-testid="path">{router.pathname}</output><AppRoutes /></RouterProvider>;
  }
  return render(<QueryClientProvider client={new QueryClient()}><Harness /></QueryClientProvider>);
}

describe("AppRoutes", () => {
  beforeEach(() => window.history.replaceState(null, "", "/"));

  it("renders the process page at /top/123, reading the pid", async () => {
    const fetchMock = serve();
    renderAt("/top/123");
    expect(await screen.findByRole("heading", { name: "node 123" })).toBeInTheDocument();
    expect(await screen.findByRole("row", { name: /node server\.js/ })).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith("/api/top/processes?pid=123&all=true", expect.anything());
  });

  it("renders the process page at /top/<name> with the name decoded", async () => {
    const fetchMock = serve();
    renderAt("/top/Google%20Chrome%20Helper");
    expect(await screen.findByRole("heading", { name: "Google Chrome Helper" })).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith("/api/top/processes?name=Google+Chrome+Helper&all=true", expect.anything());
  });

  it("renders the process groups at /top", async () => {
    serve();
    renderAt("/top");
    expect(await screen.findByRole("row", { name: /^claude/ })).toBeInTheDocument();
  });

  it("brings OpenTelemetry traces and recorded runs together at /", async () => {
    serve();
    renderAt("/");
    expect(await screen.findByRole("heading", { name: "Overview" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "OpenTelemetry traces" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Recorded runs" })).toBeInTheDocument();
    expect(screen.queryByText("Process groups")).not.toBeInTheDocument();
  });

  it("says when no page matches, with a way back", async () => {
    serve();
    renderAt("/nope");
    expect(await screen.findByRole("alert")).toHaveTextContent("No page at /nope.");
    fireEvent.click(screen.getByRole("link", { name: "Back to the overview" }));
    expect(screen.getByTestId("path")).toHaveTextContent("/");
  });

  it("shows the shared Loading indicator while a page chunk loads", () => {
    serve();
    renderAt("/agents");
    expect(screen.getByRole("status", { name: "Loading" })).toHaveTextContent("Loading agents…");
  });

  it("goes from a group's link on /top to its process page", async () => {
    serve();
    renderAt("/top");
    fireEvent.click(await screen.findByRole("link", { name: "vitest" }));
    expect(screen.getByTestId("path")).toHaveTextContent("/top/2");
    // The served reading holds no pid 2, so the heading has no program name to show.
    expect(await screen.findByRole("heading", { name: "Process 2" })).toBeInTheDocument();
  });
});

function renderApp(pathname: string) {
  window.history.replaceState(null, "", pathname);
  serve();
  return render(<ThemeProvider><DensityProvider><QueryClientProvider client={new QueryClient()}><App /></QueryClientProvider></DensityProvider></ThemeProvider>);
}

const sidebar = () => document.querySelector<HTMLElement>('[data-slot="app-shell-sidebar"]')!;
const bodyHeader = () => document.querySelector<HTMLElement>('[data-slot="app-shell-body-header"]')!;

describe("App", () => {
  it("places a recorded run's navigation and controls in the AppShell slots", async () => {
    window.history.replaceState(null, "", "/?run=recorded-build");
    const fetchMock = serve();
    const fallback = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation((url: string) => {
      if (url === "/api/traces") return Promise.resolve(json({ runs: [{ runId: "recorded-build", mount: "/api/traces/recorded-build", dir: "/recorded-build", status: "succeeded", command: ["make", "build"], exitCode: 0, captures: [{ kind: "process", ref: { kind: "process", stream: "groups-1" } }] }] }));
      if (url.endsWith("/processes")) return Promise.resolve(json({ armed: true, rows: [] }));
      if (url.includes("/records?")) return Promise.resolve(json({ rows: [], nextCursor: "" }));
      return fallback(url);
    });
    render(<ThemeProvider><DensityProvider><QueryClientProvider client={new QueryClient()}><App /></QueryClientProvider></DensityProvider></ThemeProvider>);
    const navigation = await screen.findByRole("heading", { name: "Recorded trace run" });
    expect(navigation.closest('[data-slot="app-shell-nav"]')).not.toBeNull();
    expect(screen.getByRole("link", { name: "Back to overview" }).closest("header")).not.toBeNull();
    const usage = await screen.findByRole("region", { name: "Process usage" });
    expect(usage.closest('[data-slot="app-shell-body-header"]')).not.toBeNull();
    expect(bodyHeader()).not.toHaveClass("hidden");
    expect(screen.getByText(/exited with code 0/).closest('[data-slot="app-shell-body-actions"]')).not.toBeNull();
    expect(screen.getByRole("main").querySelector("h1")).toBeNull();
  });

  it.each(["/", "/top/123", "/otel", "/?run=recorded-build"])("lays %s out in the one full-width dense content area", pathname => {
    renderApp(pathname);
    const content = screen.getByRole("main").querySelector('[data-slot="app-shell-content"]')!;
    expect(content).toHaveAttribute("data-content-width", "full");
    expect(content.querySelector(".py-12, .md\\:px-8")).toBeNull();
  });

  it("collapses the body header bar when the page portals nothing into it", async () => {
    renderApp("/no-such-page");
    expect(await screen.findByRole("alert")).toHaveTextContent("/no-such-page");
    expect(bodyHeader()).toHaveClass("hidden");
  });

  it("groups the sidebar into Observe, Capture, Targets and Explore, each destination with an icon", () => {
    renderApp("/");
    const links = within(sidebar()).getAllByRole("link");
    expect(links.map(link => link.textContent)).toEqual(["Overview", "Top", "Traces", "Arm captures", "Definitions", "Agents", "Connections", "Query", "Storage"]);
    expect(links.map(link => link.getAttribute("href"))).toEqual(["/", "/top", "/otel", "/arm", "/definitions", "/agents", "/connections", "/query", "/storage"]);
    expect(links.filter(link => !link.querySelector("svg"))).toEqual([]);
    expect(sidebar().textContent).toMatch(/Observe.*Overview.*Top.*Traces.*Capture.*Arm captures.*Definitions.*Targets.*Agents.*Connections.*Explore.*Query.*Storage/);
  });

  it("keeps the sidebar collapsed state across reloads", () => {
    window.localStorage.clear();
    renderApp("/");
    fireEvent.click(within(sidebar()).getByRole("button", { name: "Collapse sidebar" }));
    expect(window.localStorage.getItem("telltale:sidebar-collapsed")).toBe("true");
    cleanup();
    renderApp("/");
    expect(sidebar()).toHaveAttribute("data-collapsed", "true");
  });

  it("switches theme and density with the shared switchers instead of a text button", () => {
    renderApp("/");
    expect(screen.getByRole("button", { name: "Theme" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Density" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Switch to (dark|light) theme/ })).not.toBeInTheDocument();
  });

  it("keeps the recorded-run viewer free of navigation and search", () => {
    renderApp("/?viewer=1");
    expect(document.querySelector('[data-slot="app-shell-sidebar"]')).toBeNull();
    expect(screen.queryByRole("link", { name: "Overview" })).not.toBeInTheDocument();
  });

  it.each(["/otel", "/otel/73748978474d62e1e4f6e744a3c5f605"])("shows the trace title in the AppShell navbar at %s", async pathname => {
    window.history.replaceState(null, "", pathname);
    serve();
    render(
      <ThemeProvider><DensityProvider><QueryClientProvider client={new QueryClient()}><App /></QueryClientProvider></DensityProvider></ThemeProvider>,
    );
    expect(await within(screen.getByRole("banner")).findByRole("heading", { name: "OpenTelemetry traces", level: 1 })).toBeInTheDocument();
    expect(within(screen.getByRole("main")).queryByRole("heading", { name: "OpenTelemetry traces" })).not.toBeInTheDocument();
  });

  it("navigates between Overview and Top in the browser, marking the current one", async () => {
    window.history.replaceState(null, "", "/top/123");
    serve();
    render(
      <ThemeProvider><DensityProvider><QueryClientProvider client={new QueryClient()}><App /></QueryClientProvider></DensityProvider></ThemeProvider>,
    );
    expect(await screen.findByRole("heading", { name: "node 123" })).toBeInTheDocument();
    const top = screen.getAllByRole("link", { name: "Top" })[0]!;
    expect(top).toHaveAttribute("href", "/top");
    expect(top).toHaveClass("bg-sidebar-accent");
    expect(screen.getAllByRole("link", { name: "Overview" })[0]).not.toHaveClass("bg-sidebar-accent");
    fireEvent.click(screen.getAllByRole("link", { name: "Overview" })[0]!);
    expect(window.location.pathname).toBe("/");
    expect(await screen.findByRole("heading", { name: "Overview" })).toBeInTheDocument();
  });
});

describe("a page that throws", () => {
  beforeEach(() => { vi.spyOn(console, "error").mockImplementation(() => {}); });
  afterEach(() => vi.restoreAllMocks());

  it("shows what was wrong inside the shell, with the sidebar and top bar still there, not a blank page", async () => {
    renderApp("/top?topSort=bogus");
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent('Unknown topSort "bogus"');
    expect(alert).toHaveTextContent("This page could not be shown");
    expect(screen.getByRole("main")).toContainElement(alert);
    expect(within(sidebar()).getAllByRole("link").map(link => link.getAttribute("href"))).toEqual(["/", "/top", "/otel", "/arm", "/definitions", "/agents", "/connections", "/query", "/storage"]);
    expect(screen.getByRole("banner")).toBeInTheDocument();
    expect(within(alert).getByRole("link", { name: "Back to the overview" })).toHaveAttribute("href", "/");
  });

  it("leaves the failure by navigating to another route", async () => {
    renderApp("/top?topSort=bogus");
    await screen.findByRole("alert");
    fireEvent.click(screen.getAllByRole("link", { name: "Overview" })[0]!);
    expect(await screen.findByRole("heading", { name: "Overview" })).toBeInTheDocument();
    expect(screen.queryByText("This page could not be shown", { exact: false })).not.toBeInTheDocument();
  });

  it("shows the same page again once its query string is dropped", async () => {
    renderApp("/top?topSort=bogus&other=1");
    await screen.findByRole("alert");
    fireEvent.click(screen.getByRole("button", { name: "Reload without the query string" }));
    expect(window.location.pathname + window.location.search).toBe("/top");
    expect(await screen.findByRole("row", { name: /^claude/ })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Reload without the query string" })).not.toBeInTheDocument();
  });

  it("recovers when the browser goes back to a query the page can read", async () => {
    renderApp("/top?topSort=bogus");
    await screen.findByRole("alert");
    window.history.replaceState(null, "", "/top?topSort=cpu");
    act(() => { window.dispatchEvent(new PopStateEvent("popstate")); });
    expect(await screen.findByRole("row", { name: /^claude/ })).toBeInTheDocument();
  });
});

describe("matchRoute setup", () => {
  it.each([
    ["/setup", { page: "setup" }],
    ["/setup/", { page: "setup" }],
    ["/setup/access", { page: "setup", part: "access" }],
    ["/setup/vault", { page: "setup", part: "vault" }],
    ["/setup/access/run%2F1", { page: "setup", part: "access", run: "run/1" }],
    ["/setup/vault/run-1", { page: "setup", part: "vault", run: "run-1" }],
    ["/setup/vault/run-1/more", { page: "notFound", pathname: "/setup/vault/run-1/more" }],
    ["/setup/gateway", { page: "notFound", pathname: "/setup/gateway" }],
    ["/setup/access/%E0%A4%A", { page: "notFound", pathname: "/setup/access/%E0%A4%A" }],
  ])("reads %s", (pathname, route) => {
    expect(matchRoute(pathname)).toStrictEqual(route);
  });
});
