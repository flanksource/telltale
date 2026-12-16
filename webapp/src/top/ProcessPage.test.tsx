import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { RouterProvider, useMemoryRouter } from "@flanksource/clicky-ui/rpc";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { FacetFrame, HostUsage, ProcessFacetsHeader, ProcessSample, TopProcesses } from "./api";
import ProcessPage from "./ProcessPage";
import { filterProcesses, metricSeries, parseTarget, sortProcesses, sumProcesses } from "./processes";
import { inBody, inSlot, SlotHost } from "./testSlots";

beforeEach(() => window.history.replaceState(null, "", "/"));
afterEach(() => vi.unstubAllGlobals());

const GiB = 1024 * 1024 * 1024;

/** The second the fixtures' processes started, as in the sampler's pid@start keys. */
const STARTED = 1761386400;

const host: HostUsage = {
  cores: 8, cpuUserPercent: 20, cpuSystemPercent: 5, cpuIdlePercent: 75,
  memoryUsedBytes: 8 * GiB, memoryTotalBytes: 16 * GiB, swapUsedBytes: 0, swapTotalBytes: 0, load1: 1, load5: 2, load15: 3,
};

function processSample(overrides: Partial<ProcessSample> & Pick<ProcessSample, "pid" | "name">): ProcessSample {
  return {
    key: `${overrides.pid}@${STARTED}`, ppid: 1, command: `/usr/bin/${overrides.name}`, groupKey: "other:user:launchd",
    origin: { owner: "moshe", scope: "user" }, processes: 1, rssBytes: 0, ...overrides,
  };
}

/** Two processes of one program, 150% and 50% CPU, one with every rate known and one with only CPU and memory. */
function reading(tick = 1): TopProcesses {
  return {
    sampledAt: `2026-10-25T10:00:0${tick}Z`, tick, host,
    processes: [
      processSample({
        pid: 101, ppid: 1, name: "launchd", cpuPercent: 150, rssBytes: 2 * GiB, diskReadBps: 2048, diskWriteBps: 1024, netRxBps: 4096, netTxBps: 512, sockets: 3,
        origin: { owner: "root", scope: "system", source: "launchd", label: "com.example.launchd" },
      }),
      processSample({ pid: 202, ppid: 101, name: "launchd", cpuPercent: 50, rssBytes: 1 * GiB, command: "launchd --child" }),
    ],
  };
}

function json(value: unknown, status = 200): Response {
  return new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });
}

/** A column's sort state as the table announces it; the header's accessible name also carries its resize handle, so it is found by its start. */
const sortOf = (column: string) => screen.getByRole("columnheader", { name: new RegExp(`^${column}`) }).getAttribute("aria-sort");

const SESSION_TITLE = "Fix the flaky acme login test";

/** pid 101 in a named claude session and cmux workspace, its token masked. */
function headerOf(pid: number): ProcessFacetsHeader {
  return {
    pid, key: `${pid}@${STARTED}`, name: "claude", command: "claude --session-id 5f0c3a52-acme",
    context: {
      repo: "/work/acme-api", branch: "main", agent: "claude", session: "5f0c3a52-acme", sessionTitle: SESSION_TITLE,
      workspace: "8E1C7A10-ACME", workspaceTitle: "acme-api", surface: "B2D4-ACME", surfaceTitle: "claude · login fix",
    },
    environment: { ACME_REGION: "eu", ACME_API_TOKEN: "****" },
  };
}

const LISTENING = { fd: "7u", type: "IPv4", name: "localhost:8080", protocol: "TCP", state: "LISTEN", localAddr: "127.0.0.1:8080", port: 8080 };

/** The facets stream's one reading of a pid, listening on one port: a reset and nothing after. */
function resetOf(pid: number): FacetFrame {
  return {
    op: "reset", readAt: "2026-10-25T10:00:05Z", header: headerOf(pid), complete: true,
    counts: { openFiles: 1, sockets: 1, ports: 1, connections: 0 },
    rows: { openFiles: [{ fd: "3r", type: "REG", name: "/work/acme-api/go.mod" }], sockets: [LISTENING], ports: [LISTENING] },
  };
}

/** Answers the facets streams the page opens with each pid's reset. */
function stubFacetsStream() {
  const opened: string[] = [];
  vi.stubGlobal("EventSource", class extends EventTarget {
    readyState = 1;
    constructor(readonly url: string) {
      super();
      opened.push(url);
      const pid = Number(new URLSearchParams(url.split("?")[1]).get("pid"));
      if (url.startsWith("/api/top/facets?")) setTimeout(() => this.dispatchEvent(new MessageEvent("message", { data: JSON.stringify(resetOf(pid)) })));
    }
    close() {}
  });
  return opened;
}

/** Answers the processes and the facets header routes, each with its own reading. */
function routed(processes: TopProcesses = reading()) {
  return vi.fn((url: string) => Promise.resolve(url.startsWith("/api/top/facets?")
    ? json(headerOf(Number(new URLSearchParams(url.split("?")[1]).get("pid"))))
    : json(processes)));
}

function renderPage(target: string, { shell = false } = {}) {
  function Harness() {
    const router = useMemoryRouter(`/top/${target}`);
    const page = <ProcessPage target={target} />;
    return (
      <RouterProvider adapter={router}>
        <output data-testid="path">{router.pathname}</output>
        {shell ? <SlotHost>{page}</SlotHost> : page}
      </RouterProvider>
    );
  }
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <Harness />
    </QueryClientProvider>,
  );
}

const tile = (metric: string) => within(document.querySelector<HTMLElement>(`[data-metric="${metric}"]`)!);
const bodyRows = () => screen.getAllByRole("row").slice(1);
const pids = () => bodyRows().map(row => within(row).getAllByRole("cell")[0]!.textContent);
const cells = (name: RegExp) => within(screen.getByRole("row", { name })).getAllByRole("cell").map(cell => cell.textContent);

describe("parseTarget", () => {
  it.each([
    ["123", { pid: 123 }],
    ["launchd", { name: "launchd" }],
    ["com.apple.WebKit.Networking", { name: "com.apple.WebKit.Networking" }],
    ["12abc", { name: "12abc" }],
    ["Google Chrome Helper", { name: "Google Chrome Helper" }],
  ])("reads %s", (target, expected) => {
    expect(parseTarget(target)).toEqual(expected);
  });
});

describe("process totals", () => {
  it("sums what is known and leaves a metric unknown when no process reports it", () => {
    const total = sumProcesses(reading().processes);
    expect(total).toEqual({ processes: 2, rssBytes: 3 * GiB, cpuPercent: 200, diskReadBps: 2048, diskWriteBps: 1024, netRxBps: 4096, netTxBps: 512, sockets: 3 });
    expect(sumProcesses([processSample({ pid: 1, name: "x" })])).toEqual({ processes: 1, rssBytes: 0 });
  });

  it("builds a metric's series over the readings, skipping those where it was unknown", () => {
    const unknown = reading(2);
    unknown.processes = [processSample({ pid: 5, name: "x", rssBytes: 7 })];
    expect(metricSeries([reading(1), unknown, reading(3)], "cpu")).toEqual([200, 200]);
    expect(metricSeries([reading(1), unknown, reading(3)], "rss")).toEqual([3 * GiB, 7, 3 * GiB]);
  });

  it("sorts by CPU or RSS, highest first, and filters by name, command, owner and origin", () => {
    const processes = reading().processes;
    expect(sortProcesses(processes, { by: "cpu", sampledAt: reading().sampledAt }).map(p => p.pid)).toEqual([101, 202]);
    expect(sortProcesses(processes, { by: "rss", sampledAt: reading().sampledAt }).map(p => p.pid)).toEqual([101, 202]);
    expect(sortProcesses([processes[1]!, { ...processes[0]!, rssBytes: 1 }], { by: "rss", sampledAt: reading().sampledAt }).map(p => p.pid)).toEqual([202, 101]);
    expect(filterProcesses(processes, "--CHILD").map(p => p.pid)).toEqual([202]);
    expect(filterProcesses(processes, "root").map(p => p.pid)).toEqual([101]);
    expect(filterProcesses(processes, "launchd:com.example").map(p => p.pid)).toEqual([101]);
    expect(filterProcesses(processes, "  ")).toEqual(processes);
  });

  it.each([
    ["CPU, lowest first", "cpu", "asc", [202, 101]],
    ["pid, highest first", "pid", "desc", [202, 101]],
    ["pid, lowest first", "pid", "asc", [101, 202]],
    ["name, Z to A, then by pid", "name", "desc", [101, 202]],
    ["sockets, highest first, an unknown count as none", "sockets", "desc", [101, 202]],
  ] as const)("sorts by %s", (_name, by, dir, expected) => {
    const sampledAt = reading().sampledAt;
    expect(sortProcesses(reading().processes, { by, dir, sampledAt }).map(p => p.pid)).toEqual(expected);
  });

  it("keeps a pinned hog first in either direction", () => {
    const sampledAt = reading().sampledAt;
    const hog = { ...reading().processes[1]!, hogs: { memory: "2026-10-25T10:05:00Z" } };
    for (const dir of ["asc", "desc"] as const) expect(sortProcesses([reading().processes[0]!, hog], { by: "cpu", dir, sampledAt })[0]!.pid).toBe(202);
  });
});

describe("ProcessPage", () => {
  it("reads processes by program name with all=true and shows totals with trends", async () => {
    const fetchMock = vi.fn(() => Promise.resolve(json(reading())));
    vi.stubGlobal("fetch", fetchMock);
    renderPage("launchd");
    expect(await screen.findByRole("heading", { name: "launchd" })).toBeInTheDocument();
    await screen.findByText(/tick 1/);
    expect(fetchMock).toHaveBeenCalledWith("/api/top/processes?name=launchd&all=true", expect.anything());
    expect(screen.getByText(/2 processes/)).toBeInTheDocument();
    expect(tile("cpu").getByText("200.0")).toBeInTheDocument();
    // 200% of 8 cores' 800%.
    expect(tile("cpu").getByRole("meter")).toHaveAttribute("aria-valuemax", "800");
    expect(tile("cpu").getByRole("meter")).toHaveAttribute("aria-valuenow", "200");
    expect(tile("rss").getByText("3 GiB")).toBeInTheDocument();
    expect(tile("rss").getByRole("meter")).toHaveAttribute("aria-valuemax", String(16 * GiB));
    expect(tile("diskRead").getByText("2 KiB/s")).toBeInTheDocument();
    expect(tile("diskWrite").getByText("1 KiB/s")).toBeInTheDocument();
    expect(tile("netRx").getByText("4 KiB/s")).toBeInTheDocument();
    expect(tile("netTx").getByText("512 B/s")).toBeInTheDocument();
    expect(tile("sockets").getByText("3")).toBeInTheDocument();
    expect(tile("cpu").getByText("CPU % trend")).toBeInTheDocument();
  });

  it("asks for a process and its subtree by pid when the target is numeric", async () => {
    const fetchMock = routed();
    vi.stubGlobal("fetch", fetchMock);
    renderPage("101");
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith("/api/top/processes?pid=101&all=true", expect.anything()));
    const heading = await screen.findByRole("heading", { name: "launchd 101" });
    expect(within(heading).getByText("101")).toHaveClass("text-muted-foreground");
    const writeText = vi.fn(() => Promise.resolve());
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    fireEvent.click(screen.getByRole("button", { name: "Copy pid" }));
    expect(writeText).toHaveBeenCalledWith("101");
  });

  it("shows a pid's session, cmux workspace and surface by name, and its environment and descriptors by facet", async () => {
    const fetchMock = routed();
    vi.stubGlobal("fetch", fetchMock);
    const streams = stubFacetsStream();
    renderPage("101");
    const panel = await screen.findByRole("region", { name: "Process 101" });
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith("/api/top/facets?pid=101&all=true", expect.anything()));
    expect(streams).toContain("/api/top/facets?pid=101&all=true&follow=1&everyMs=1000");
    const list = await within(panel).findByLabelText("Context");
    expect(list).toHaveTextContent(`claude session${SESSION_TITLE}`);
    expect(list).toHaveTextContent("cmux workspaceacme-api");
    expect(list).toHaveTextContent("cmux surfaceclaude · login fix");
    expect(list).toHaveTextContent("Checkout/work/acme-api @ main");
    expect(within(panel).getByText("ACME_API_TOKEN").closest("tr")).toHaveTextContent("ACME_API_TOKEN****");

    fireEvent.click(within(panel).getByRole("tab", { name: /Ports/ }));
    expect(await within(panel).findByText("127.0.0.1:8080")).toBeInTheDocument();
  });

  it("shows a program's facets only for the process chosen in its table, beside the table, and keeps the choice in the URL", async () => {
    vi.stubGlobal("fetch", routed());
    renderPage("launchd");
    await screen.findByRole("row", { name: /--child/ });
    expect(screen.queryByRole("region", { name: /^Process \d+$/ })).not.toBeInTheDocument();
    expect(screen.getByText("Select a process to see its environment, files and connections.")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("row", { name: /--child/ }));

    const panel = await screen.findByRole("region", { name: "Process 202" });
    expect(screen.getByRole("row", { name: /--child/ })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("row", { name: /^101/ })).toHaveAttribute("aria-selected", "false");
    expect(window.location.search).toBe(`?procKey=202%40${STARTED}`);
    expect(panel.closest("[data-slot=split-pane]")).toBe(screen.getByRole("row", { name: /--child/ }).closest("[data-slot=split-pane]"));
  });

  it("opens with the filter, sort and process the URL names", async () => {
    window.history.replaceState(null, "", "/?procQ=launchd&procSort=pid&procDir=desc&procKey=202%40" + STARTED);
    vi.stubGlobal("fetch", routed());
    renderPage("launchd");
    await screen.findByRole("row", { name: /--child/ });
    expect(screen.getByRole("searchbox", { name: "Filter" })).toHaveValue("launchd");
    expect(pids()).toEqual(["202", "101"]);
    expect(sortOf("PID")).toBe("descending");
    expect(screen.getByRole("row", { name: /--child/ })).toHaveAttribute("aria-selected", "true");
    expect(await screen.findByRole("region", { name: "Process 202" })).toBeInTheDocument();
  });

  it("lists each process with its owner, scope, origin and usage, a dash for what is unknown and nothing for a zero", async () => {
    const withZeros = reading();
    withZeros.processes[1]!.diskReadBps = 0;
    withZeros.processes[1]!.sockets = 0;
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(withZeros))));
    renderPage("launchd");
    await screen.findByRole("row", { name: /--child/ });
    // PID, PPID, Name, Owner, Scope, Origin, CPU %, RSS, Compressed, Swap, Disk read/s, Disk write/s, Net in/s, Net out/s, Sockets, Command, Actions
    expect(cells(/^101/)).toEqual(["101", "1", "launchd", "root", "system", "launchd:com.example.launchd root", "150.0", "2 GiB", "–", "–", "2 KiB/s", "1 KiB/s", "4 KiB/s", "512 B/s", "3", "/usr/bin/launchd", "Terminate"]);
    expect(cells(/^202/)).toEqual(["202", "101", "launchd", "moshe", "user", "", "50.0", "1 GiB", "–", "–", "", "–", "–", "–", "", "launchd --child", "Terminate"]);
    expect(pids()).toEqual(["101", "202"]);
  });

  it("flags a hog with a badge, in a tinted row", async () => {
    const hogged = reading();
    hogged.processes[1]!.hogs = { memory: "2026-10-25T10:05:00Z" };
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(hogged))));
    renderPage("launchd");
    const row = await screen.findByRole("row", { name: /--child/ });
    expect(within(row).getByText("memory hog")).toBeInTheDocument();
    expect(row.className).toContain("bg-destructive/10");
    expect(pids()).toEqual(["202", "101"]);
    // Selecting the hog hands its fill over to the table's selected styling, which the tint would otherwise cover.
    fireEvent.click(row);
    expect(screen.getByRole("row", { name: /--child/ })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("row", { name: /--child/ }).className).not.toContain("bg-destructive/10");
  });

  it("flags a process above the CPU hog threshold", async () => {
    const busy = reading();
    busy.processes[0]!.cpuPercent = 250;
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(busy))));
    renderPage("launchd");
    expect(within(await screen.findByRole("row", { name: /^101/ })).getByText("CPU hog")).toBeInTheDocument();
  });

  it("links a pid to its own subtree page", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(reading()))));
    renderPage("launchd");
    fireEvent.click(await screen.findByRole("link", { name: "202" }));
    expect(screen.getByTestId("path")).toHaveTextContent("/top/202");
  });

  it("links back to the groups from a breadcrumb", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(reading()))));
    renderPage("launchd");
    expect(await screen.findByRole("link", { name: "Process groups" })).toHaveAttribute("href", "/top");
    expect(screen.getByRole("navigation", { name: "Breadcrumb" })).toHaveTextContent("Process groupslaunchd");
  });

  it("sorts by RSS when its header is clicked, flips it on a second click, and keeps the sort in the URL", async () => {
    const swapped = reading();
    swapped.processes[1]!.rssBytes = 4 * GiB;
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(swapped))));
    renderPage("launchd");
    await screen.findByRole("row", { name: /--child/ });
    expect(pids()).toEqual(["101", "202"]);
    fireEvent.click(screen.getByRole("button", { name: "RSS" }));
    expect(pids()).toEqual(["202", "101"]);
    expect(sortOf("RSS")).toBe("descending");
    expect(sortOf("PID")).toBe("none");
    expect(window.location.search).toBe("?procSort=rss");
    fireEvent.click(screen.getByRole("button", { name: "RSS" }));
    expect(pids()).toEqual(["101", "202"]);
    expect(window.location.search).toBe("?procSort=rss&procDir=asc");
  });

  it("starts the name and pid columns A to Z and lowest first", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(reading()))));
    renderPage("launchd");
    await screen.findByRole("row", { name: /--child/ });
    fireEvent.click(screen.getByRole("button", { name: "PID" }));
    expect(sortOf("PID")).toBe("ascending");
    expect(window.location.search).toBe("?procSort=pid&procDir=asc");
  });

  it("does not offer to sort the columns the page cannot order", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(reading()))));
    renderPage("launchd");
    await screen.findByRole("row", { name: /--child/ });
    for (const name of ["PPID", "Owner", "Scope", "Origin", "Command", "Actions"]) expect(screen.queryByRole("button", { name })).not.toBeInTheDocument();
  });

  it("filters the table into the URL, and says when the filter leaves no process while keeping the gauges", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(reading()))));
    renderPage("launchd");
    await screen.findByRole("row", { name: /--child/ });
    fireEvent.change(screen.getByRole("searchbox", { name: "Filter" }), { target: { value: "--child" } });
    expect(screen.getAllByRole("row")).toHaveLength(2);
    expect(window.location.search).toBe("?procQ=--child");
    fireEvent.change(screen.getByRole("searchbox", { name: "Filter" }), { target: { value: "no-such" } });
    expect(screen.getByText("No process matches these filters.")).toBeInTheDocument();
    expect(screen.getByRole("searchbox", { name: "Filter" })).toHaveValue("no-such");
    expect(tile("cpu").getByText("200.0")).toBeInTheDocument();
  });

  it("says no process matches, keeping the header and the filter", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json({ ...reading(), processes: [] }))));
    renderPage("nothing-runs-this");
    expect(await screen.findByText("No process runs nothing-runs-this right now.")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "nothing-runs-this" })).toBeInTheDocument();
    expect(screen.getByRole("searchbox", { name: "Filter" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /Process groups/ })).toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(document.querySelector("[data-metric]")).toBeNull();
  });

  it("says no process is running for a pid that is gone", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json({ ...reading(), processes: [] }))));
    renderPage("424242");
    expect(await screen.findByText("No process 424242 is running right now.")).toBeInTheDocument();
  });

  it("reports a refusal with a Retry, keeping the header and filter, and recovers on Retry", async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(new Response("pid=\"0\" is not a process id", { status: 400 }))
      .mockResolvedValue(json(reading()));
    vi.stubGlobal("fetch", fetchMock);
    renderPage("launchd");
    expect(await screen.findByRole("alert")).toHaveTextContent('read processes failed (400): pid="0" is not a process id');
    expect(screen.getByRole("heading", { name: "launchd" })).toBeInTheDocument();
    expect(screen.getByRole("searchbox", { name: "Filter" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("row", { name: /--child/ })).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("falls back to a unit scale when the reading holds no host, and shows unknown rates as dashes", async () => {
    const noHost = reading();
    delete noHost.host;
    noHost.processes = [processSample({ pid: 9, name: "x", cpuPercent: 40, rssBytes: 5 })];
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(noHost))));
    renderPage("x");
    await screen.findByText(/tick 1/);
    expect(tile("cpu").getByRole("meter")).toHaveAttribute("aria-valuemax", "100");
    expect(tile("diskRead").getByText("–")).toBeInTheDocument();
    expect(tile("sockets").getByText("–")).toBeInTheDocument();
  });

  it("puts the breadcrumb, gauges, status and refresh control in the shell's slots, and the table in its body", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(reading()))));
    renderPage("launchd", { shell: true });
    await screen.findByRole("row", { name: /--child/ });
    expect(inSlot("nav").getByRole("link", { name: "Process groups" })).toBeInTheDocument();
    expect(inSlot("nav").getByRole("heading", { level: 1, name: "launchd" })).toBeInTheDocument();
    expect(inSlot("nav").getByRole("button", { name: "Help for processes" })).toBeInTheDocument();
    expect(within(screen.getByTestId("slot-header")).getAllByRole("meter")).toHaveLength(9);
    expect(inSlot("actions").getByText(/tick 1/)).toBeInTheDocument();
    expect(inSlot("actions").getByRole("radiogroup", { name: "Refresh interval" })).toBeInTheDocument();
    expect(inBody().queryByRole("heading", { level: 1 })).not.toBeInTheDocument();
    expect(inBody().queryByRole("link", { name: "Process groups" })).not.toBeInTheDocument();
    expect(inBody().getByRole("table")).toBeInTheDocument();
  });

  it("leaves the header bar unclaimed while there are no gauges to show", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json({ ...reading(), processes: [] }))));
    renderPage("424242", { shell: true });
    await screen.findByText("No process 424242 is running right now.");
    expect(screen.getByTestId("occupied")).toHaveTextContent("nav,actions");
  });

  it("sorts by name from its header, A to Z first", async () => {
    const named = reading();
    named.processes[0]!.name = "zeta";
    named.processes[1]!.name = "alpha";
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(named))));
    renderPage("launchd");
    await screen.findByRole("row", { name: /--child/ });
    expect(pids()).toEqual(["101", "202"]);
    fireEvent.click(screen.getByRole("button", { name: "Name" }));
    expect(pids()).toEqual(["202", "101"]);
    expect(sortOf("Name")).toBe("ascending");
    expect(window.location.search).toBe("?procSort=name&procDir=asc");
    fireEvent.click(screen.getByRole("button", { name: "Name" }));
    expect(pids()).toEqual(["101", "202"]);
    expect(window.location.search).toBe("?procSort=name");
  });
});

describe("ProcessPage URL state", () => {
  it("writes its parameters into the location as it is now: unrelated parameters, the hash and what another writer added since all survive", async () => {
    window.history.replaceState(null, "", "/?other=1#frame");
    vi.stubGlobal("fetch", routed());
    renderPage("launchd");
    await screen.findByRole("row", { name: /--child/ });
    // Another part of the page changes the URL without a popstate.
    window.history.pushState(null, "", "/?other=1&rulesRule=cpu#frame");
    fireEvent.change(screen.getByRole("searchbox", { name: "Filter" }), { target: { value: "child" } });
    expect(window.location.pathname + window.location.search + window.location.hash).toBe("/?other=1&rulesRule=cpu&procQ=child#frame");
    fireEvent.click(screen.getByRole("button", { name: "RSS" }));
    expect(window.location.search).toBe("?other=1&rulesRule=cpu&procQ=child&procSort=rss");
    expect(window.location.hash).toBe("#frame");
  });

  it.each([
    ["procSort=bogus", 'Unknown procSort "bogus"'],
    ["procDir=sideways", 'Unknown procDir "sideways"'],
    ["procKey=0", 'Invalid procKey "0"'],
    ["procKey=abc", 'Invalid procKey "abc"'],
    ["procKey=12@", 'Invalid procKey "12@"'],
  ])("refuses a bad %s loudly, as the groups page refuses a bad topGroupBy", (query, message) => {
    window.history.replaceState(null, "", `/?${query}`);
    vi.stubGlobal("fetch", routed());
    const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
    expect(() => renderPage("launchd")).toThrow(message);
    consoleError.mockRestore();
  });
});

describe("ProcessPage chosen process", () => {
  it.each([
    ["has exited", `999@${STARTED}`],
    ["is a pid another process reuses", `202@${STARTED + 60}`],
  ])("says a chosen process that %s has exited, shows no facets, and clears the choice on request", async (_name, key) => {
    window.history.replaceState(null, "", `/?procKey=${encodeURIComponent(key)}`);
    const fetchMock = routed();
    vi.stubGlobal("fetch", fetchMock);
    renderPage("launchd");
    expect(await screen.findByText(`Process ${key.split("@")[0]} has exited.`)).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: /^Process \d+$/ })).not.toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalledWith(expect.stringContaining("/api/top/facets"), expect.anything());
    fireEvent.click(screen.getByRole("button", { name: "Clear selection" }));
    expect(window.location.search).toBe("");
    expect(screen.getByText("Select a process to see its environment, files and connections.")).toBeInTheDocument();
  });

  it("falls back to the page's own pid until another process is chosen", async () => {
    vi.stubGlobal("fetch", routed());
    renderPage("202");
    expect(await screen.findByRole("region", { name: "Process 202" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("row", { name: /^101/ }));
    expect(await screen.findByRole("region", { name: "Process 101" })).toBeInTheDocument();
  });
});

describe("ProcessPage actions", () => {
  /** Serves the processes, and an action endpoint that answers as given; after a 204 the killed process is gone from the next reading. */
  function serveActions(answer: Response) {
    let killed = false;
    const fetchMock = vi.fn((url: string, _init?: RequestInit) => {
      if (url === "/api/top/action") {
        if (answer.ok) killed = true;
        return Promise.resolve(answer.clone());
      }
      const processes = killed ? { ...reading(), processes: [reading().processes[0]!] } : reading();
      return Promise.resolve(url.startsWith("/api/top/facets?") ? json(headerOf(0)) : json(processes));
    });
    vi.stubGlobal("fetch", fetchMock);
    return fetchMock;
  }
  const confirm = (verb: string) => fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: verb }));
  const terminateRow = async (name: RegExp) => fireEvent.click(within(await screen.findByRole("row", { name })).getByRole("button", { name: "Terminate" }));

  it("sends the row's pid@start key, not its pid", async () => {
    const fetchMock = serveActions(new Response(null, { status: 204 }));
    renderPage("launchd");
    await terminateRow(/--child/);
    confirm("Terminate");
    await screen.findByText("SIGTERM sent to PID 202.");
    const [, init] = fetchMock.mock.calls.find(([url]) => url === "/api/top/action")!;
    expect(JSON.parse(init!.body as string)).toEqual({ key: "202@1761386400", action: "terminate" });
  });

  it("keeps saying what happened after the killed process's row has left the table", async () => {
    serveActions(new Response(null, { status: 204 }));
    renderPage("launchd");
    await terminateRow(/--child/);
    confirm("Terminate");
    await screen.findByText("SIGTERM sent to PID 202.");
    await waitFor(() => expect(screen.queryByRole("row", { name: /--child/ })).not.toBeInTheDocument());
    expect(screen.getByText("SIGTERM sent to PID 202.")).toBeInTheDocument();
  });

  it("shows a 409 for a process that already exited as an alert", async () => {
    serveActions(new Response("process exited or identity changed", { status: 409 }));
    renderPage("launchd");
    await terminateRow(/--child/);
    confirm("Terminate");
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Terminate failed for launchd (PID 202)");
    expect(alert).toHaveTextContent("(409): process exited or identity changed");
    expect(screen.queryByText(/sent to PID/)).not.toBeInTheDocument();
  });

  it("offers no action on a process whose key has no start time", async () => {
    const bare = reading();
    bare.processes[1]!.key = "202";
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(bare))));
    renderPage("launchd");
    const row = await screen.findByRole("row", { name: /--child/ });
    expect(within(row).getByRole("button", { name: "Terminate" })).toBeDisabled();
    expect(within(row).getByTitle(/start time is unknown/)).toBeInTheDocument();
    expect(within(screen.getByRole("row", { name: /^101/ })).getByRole("button", { name: "Terminate" })).toBeEnabled();
  });
});
