import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { RunTraces } from "../traces/api";
import type { Frame, HostUsage } from "./api";
import { othersFrame, sampleFrame } from "./testFrames";
import { inBody, inSlot, SlotHost } from "./testSlots";
import TopPage from "./TopPage";
import groupingFixture from "../../../testdata/top-grouping.json";

beforeEach(() => window.history.replaceState(null, "", "/"));
afterEach(() => {
  vi.useRealTimers();
  localStorage.removeItem("telltale.refreshIntervalMs");
  vi.unstubAllGlobals();
});

/** Picks an option of a filter bar's dropdown by the label it shows. */
function choose(filter: string, option: string) {
  fireEvent.focus(screen.getByRole("combobox", { name: filter }));
  fireEvent.mouseDown(screen.getByRole("option", { name: option }));
}

describe("grouping controls", () => {
  it("switches grouping and restores the selected mode from the URL", async () => {
    window.history.replaceState(null, "", "/top?topGroupBy=repo");
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(groupingFixture.frame))));
    const page = renderPage();
    expect(await screen.findByRole("button", { name: "Collapse acme" })).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Group by" })).toHaveValue("Git repository");
    choose("Group by", "Worktree");
    expect(window.location.search).toBe("?topGroupBy=worktree");
    expect(screen.getByRole("button", { name: "Collapse acme-feature@feature" })).toBeInTheDocument();
    page.unmount();
    renderPage();
    expect(await screen.findByRole("combobox", { name: "Group by" })).toHaveValue("Worktree");
  });

  it("keeps the other parameters of the URL when the view changes", async () => {
    window.history.replaceState(null, "", "/top?run=run-1&topQ=vitest#frame");
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(sampleFrame()))));
    renderPage();
    await screen.findByRole("row", { name: /^vitest/ });
    fireEvent.click(screen.getByRole("checkbox", { name: "Show other processes" }));
    expect(window.location.pathname + window.location.search + window.location.hash).toBe("/top?run=run-1&topQ=vitest&topOther=1#frame");
  });

  it("keeps what another writer put in the URL between two edits, as the rules panels do when they select a rule", async () => {
    window.history.replaceState(null, "", "/top?topTab=recorded");
    vi.stubGlobal("fetch", vi.fn((url: string) => Promise.resolve(json(url.startsWith("/api/traces") ? { runs: [] } : sampleFrame()))));
    renderPage();
    await screen.findByText("No process groups recorded yet.");
    // Another panel pushes its own parameter without a popstate.
    window.history.replaceState(null, "", "/top?topTab=recorded&rulesRule=cpu-hog");
    fireEvent.click(screen.getByRole("tab", { name: "Live" }));
    expect(window.location.search).toBe("?rulesRule=cpu-hog");
    fireEvent.click(await screen.findByRole("checkbox", { name: "Show other processes" }));
    expect(window.location.search).toBe("?rulesRule=cpu-hog&topOther=1");
  });

  it.each([
    ["topGroupBy=nope", 'Unknown topGroupBy "nope"'],
    ["topSort=nope", 'Unknown topSort "nope"'],
    ["topDir=sideways", 'Unknown topDir "sideways"'],
    ["topKind=nope", 'Unknown topKind "nope"'],
    ["topScope=nope", 'Unknown topScope "nope"'],
    ["topTab=nope", 'Unknown topTab "nope"'],
  ])("refuses a bad %s loudly", (query, message) => {
    window.history.replaceState(null, "", `/top?${query}`);
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(sampleFrame()))));
    const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
    expect(() => renderPage()).toThrow(message);
    consoleError.mockRestore();
  });
});

function json(value: unknown, status = 200): Response {
  return new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });
}

function renderPage() {
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <TopPage />
    </QueryClientProvider>,
  );
}

const cpuOf = (name: RegExp) => within(screen.getByRole("row", { name })).getAllByRole("cell")[2]!.textContent;

describe("live process groups", () => {
  it("requests the selected delivery cadence without polling for frames", async () => {
    vi.useFakeTimers();
    const read = vi.fn(() => Promise.resolve(json({ ...sampleFrame(), polling: { minimumIntervalMs: 8000 } })));
    vi.stubGlobal("fetch", read);
    const opened: string[] = [];
    vi.stubGlobal("EventSource", class extends EventTarget {
      constructor(url: string) { super(); opened.push(url); }
      close() {}
    });
    renderPage();
    await act(async () => vi.advanceTimersByTimeAsync(1000));
    expect(screen.getByText("Updates every 8s to limit CPU overhead")).toBeInTheDocument();
    expect(opened).toEqual(["/api/top?all=false&net=false&follow=1&everyMs=1000"]);
    expect(read).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole("radio", { name: "30s" }));
    expect(opened.at(-1)).toContain("everyMs=30000");
    await act(async () => vi.advanceTimersByTimeAsync(40000));
    expect(read).toHaveBeenCalledTimes(1);
  });

  it("shows the latest frame as a tree table", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(sampleFrame()))));
    renderPage();
    expect(await screen.findByRole("row", { name: /^claude/ })).toBeInTheDocument();
    expect(screen.getAllByRole("row").slice(1).map(row => row.querySelector("[data-tree-depth]")?.getAttribute("data-tree-depth"))).toEqual(["0", "1", "1", "0"]);
    expect(screen.getByText(/tick 1/)).toBeInTheDocument();
  });

  it("keeps the filter controls when nothing matches, and restores the rows when the filter is cleared", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(sampleFrame()))));
    renderPage();
    await screen.findByRole("row", { name: /^claude/ });
    fireEvent.change(screen.getByRole("searchbox", { name: "Filter" }), { target: { value: "no-such-tool" } });
    expect(screen.getByText("No group matches these filters.")).toBeInTheDocument();
    expect(screen.getByRole("searchbox", { name: "Filter" })).toHaveValue("no-such-tool");
    expect(screen.getByRole("combobox", { name: "Kind" })).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "Show other processes" })).toBeInTheDocument();
    expect(window.location.search).toBe("?topQ=no-such-tool");

    fireEvent.change(screen.getByRole("searchbox", { name: "Filter" }), { target: { value: "" } });
    expect(await screen.findByRole("row", { name: /^claude/ })).toBeInTheDocument();
  });

  it("keeps the filter controls while the first frame is read, and when it fails", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response("boom", { status: 500 }))));
    renderPage();
    expect(screen.getByRole("searchbox", { name: "Filter" })).toBeInTheDocument();
    expect(await screen.findByRole("alert")).toHaveTextContent("read process groups failed (500): boom");
    expect(screen.getByRole("searchbox", { name: "Filter" })).toBeInTheDocument();
  });

  it("retries a refused reading", async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(new Response("net bytes are unsupported here", { status: 501 }))
      .mockResolvedValue(json(sampleFrame()));
    vi.stubGlobal("fetch", fetchMock);
    renderPage();
    expect(await screen.findByRole("alert")).toHaveTextContent("(501)");
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("row", { name: /^claude/ })).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("reads the other processes and the network only when asked to", async () => {
    const fetchMock = vi.fn(() => Promise.resolve(json(sampleFrame())));
    vi.stubGlobal("fetch", fetchMock);
    renderPage();
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith("/api/top?all=false&net=false", expect.anything()));
    fireEvent.click(screen.getByRole("checkbox", { name: "Network bytes (active flows)" }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith("/api/top?all=false&net=true", expect.anything()));
    fireEvent.click(screen.getByRole("checkbox", { name: "Show other processes" }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith("/api/top?all=true&net=true", expect.anything()));
    expect(window.location.search).toBe("?topOther=1&topNet=1");
  });

  it("opens with the filters and sort the URL names", async () => {
    window.history.replaceState(null, "", "/?topQ=vitest&topSort=rss&topDir=asc");
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(sampleFrame()))));
    renderPage();
    expect(await screen.findByRole("row", { name: /^vitest/ })).toBeInTheDocument();
    expect(screen.getByRole("searchbox", { name: "Filter" })).toHaveValue("vitest");
    expect(screen.getByRole("columnheader", { name: /^RSS/ })).toHaveAttribute("aria-sort", "ascending");
    expect(screen.getByRole("columnheader", { name: /^CPU %/ })).toHaveAttribute("aria-sort", "none");
  });

  it("sorts from a column header, keeping the sort in the URL", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(sampleFrame()))));
    renderPage();
    await screen.findByRole("row", { name: /^claude/ });
    fireEvent.click(screen.getByRole("button", { name: "RSS" }));
    expect(window.location.search).toBe("?topSort=rss");
    expect(screen.getAllByRole("row").slice(1).map(row => row.querySelector("[data-tree-depth]")?.textContent)).toEqual(["gavelbuild", "claude 01234567agent", "vitesttest", "chromebrowser"]);
    fireEvent.click(screen.getByRole("button", { name: "RSS" }));
    expect(window.location.search).toBe("?topSort=rss&topDir=asc");
  });
});

const mount = "/api/traces/run-2026-10-25T10-00-00Z";
const recording: RunTraces = {
  runId: "run-2026-10-25T10-00-00Z",
  mount,
  dir: "/cache/telltale/traces/run-2026-10-25T10-00-00Z",
  status: "succeeded",
  captures: [{ kind: "process", ref: { kind: "process", stream: "groups-1", toSeq: 8 } }],
};

function recordedFrames(): Frame[] {
  const [first, second] = [sampleFrame(1), sampleFrame(2)];
  first.groups[0]!.total.cpuPercent = 77;
  return [first, second];
}

function serveRecording(runs: RunTraces[]) {
  const rows = recordedFrames().flatMap(frame => frame.groups);
  vi.stubGlobal("EventSource", vi.fn(function (url: string) { return new (class extends EventTarget {
    closed = false;
    constructor() {
      super();
      queueMicrotask(() => {
        if (this.closed) return;
        if (!url.includes("/process/groups?")) return;
        rows.forEach((row, index) => this.dispatchEvent(new MessageEvent("message", { data: JSON.stringify({ ...row, seq: index + 1 }), lastEventId: String(index + 1) })));
        this.dispatchEvent(new Event("end"));
      });
    }
    close() { this.closed = true; }
  })(); }));
  const fetchMock = vi.fn((url: string) => {
	if (url.includes("/process/groups?")) return Promise.resolve(json({ highSeq: rows.length, frames: recordedFrames() }));
    if (url.startsWith("/api/top")) return Promise.resolve(json(sampleFrame()));
    if (url.startsWith("/api/traces?")) return Promise.resolve(json({ runs }));
    return Promise.resolve(new Response("", { status: 404 }));
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

describe("recorded process groups", () => {
  it("lists the recordings and shows the latest tick of the selected one, with a CPU chart", async () => {
    window.history.replaceState(null, "", "/?topTab=recorded");
    const fetchMock = serveRecording([recording]);
    renderPage();
    expect(await screen.findByRole("option", { name: `${recording.runId} (succeeded)` })).toBeInTheDocument();
    expect(await screen.findByRole("row", { name: /^claude/ })).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith("/api/traces?kind=process", expect.anything());
    expect(fetchMock).toHaveBeenCalledWith(`${mount}/process/groups?stream=groups-1&afterSeq=0`, expect.anything());
    expect(fetchMock).not.toHaveBeenCalledWith(expect.stringMatching(/\/(seq|export)\?/), expect.anything());
    expect(screen.getByRole("slider", { name: "Tick" })).toHaveValue("1");
    expect(screen.getByText(/tick 2 of 2/)).toBeInTheDocument();
    expect(cpuOf(/^claude/)).toBe("12.5");
    expect(screen.getByRole("img", { name: "Trend of 4 series over 2 points" })).toBeInTheDocument();
  });

  it("shows an earlier tick when the slider moves to it, and the latest again on Latest", async () => {
    window.history.replaceState(null, "", "/?topTab=recorded");
    serveRecording([recording]);
    renderPage();
    await screen.findByRole("row", { name: /^claude/ });
    fireEvent.change(screen.getByRole("slider", { name: "Tick" }), { target: { value: "0" } });
    expect(screen.getByText(/tick 1 of 2/)).toBeInTheDocument();
    expect(cpuOf(/^claude/)).toBe("77.0");
    fireEvent.click(screen.getByRole("button", { name: "Latest" }));
    expect(cpuOf(/^claude/)).toBe("12.5");
  });

  it("says how to record when there are no recordings, keeping the tabs", async () => {
    window.history.replaceState(null, "", "/?topTab=recorded");
    serveRecording([]);
    renderPage();
    expect(await screen.findByText("No process groups recorded yet.")).toBeInTheDocument();
    expect(screen.getByText(/Record them with/)).toHaveTextContent("telltale top --record");
    expect(screen.getByRole("tab", { name: "Live" })).toBeInTheDocument();
  });

  it("switches between the tabs and keeps the choice in the URL", async () => {
    serveRecording([recording]);
    renderPage();
    expect(await screen.findByRole("row", { name: /^claude/ })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("tab", { name: "Recorded" }));
    expect(window.location.search).toBe("?topTab=recorded");
    expect(await screen.findByRole("option", { name: /succeeded/ })).toBeInTheDocument();
  });
});

const GiB = 1024 * 1024 * 1024;

const host: HostUsage = {
  cores: 8, cpuUserPercent: 12.34, cpuSystemPercent: 5.5, cpuIdlePercent: 82.16,
  memoryUsedBytes: 8 * GiB, memoryTotalBytes: 16 * GiB, swapUsedBytes: 1 * GiB, swapTotalBytes: 4 * GiB,
  diskReadOps: 120.4, diskWriteOps: 80, diskReadBps: 3 * 1024 * 1024, diskWriteBps: 512 * 1024, load1: 1.5, load5: 2.25, load15: 3,
};

describe("page chrome", () => {
  const renderInShell = () => render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <SlotHost><TopPage /></SlotHost>
    </QueryClientProvider>,
  );

  it("puts the title, host strip, status, tabs and refresh control in the shell's slots, not its body", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json({ ...sampleFrame(), host }))));
    renderInShell();
    await screen.findByRole("row", { name: /^claude/ });
    expect(inSlot("nav").getByRole("heading", { name: "Process groups" })).toBeInTheDocument();
    expect(inSlot("nav").getByRole("button", { name: "Help for process groups" })).toBeInTheDocument();
    expect(inSlot("header").getByRole("region", { name: "Host" })).toBeInTheDocument();
    expect(inSlot("actions").getByText(/tick 1/)).toBeInTheDocument();
    expect(inSlot("actions").getByRole("tab", { name: "Recorded" })).toBeInTheDocument();
    expect(inSlot("actions").getByRole("radiogroup", { name: "Refresh interval" })).toBeInTheDocument();
    expect(inBody().queryByRole("heading")).not.toBeInTheDocument();
    expect(inBody().queryByRole("tab")).not.toBeInTheDocument();
    expect(inBody().getByRole("searchbox", { name: "Filter" })).toBeInTheDocument();
  });

  it("leaves the header bar unclaimed while the frame has no host", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(sampleFrame()))));
    renderInShell();
    await screen.findByRole("row", { name: /^claude/ });
    expect(screen.getByTestId("occupied")).toHaveTextContent("nav,actions");
  });
});

describe("host usage", () => {
  it("shows the live frame's host strip above the tabs, and what the tick cost telltale", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json({ ...sampleFrame(), host, overhead: { cpuPercent: 4.25, tickMillis: 212.4 } }))));
    renderPage();
    const strip = await screen.findByRole("region", { name: "Host" });
    expect(strip.compareDocumentPosition(screen.getByRole("tab", { name: "Live" })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(within(strip).getByText("CPU user").closest("[data-metric]")).toHaveTextContent("12.3%");
    expect(within(strip).getByText("4.3%")).toBeInTheDocument();
    expect(within(strip).getByText("CPU over 60s · 212 ms/tick")).toBeInTheDocument();
  });

  it("shows no host row for a frame without a host, and none on the recorded tab", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(sampleFrame()))));
    renderPage();
    await screen.findByRole("row", { name: /^claude/ });
    expect(screen.queryByRole("region", { name: "Host" })).not.toBeInTheDocument();
  });

  it("hides the host row on the recorded tab, whose frames hold no host", async () => {
    window.history.replaceState(null, "", "/?topTab=recorded");
    const fetchMock = vi.fn((url: string) => url.startsWith("/api/traces?") ? Promise.resolve(json({ runs: [] })) : Promise.resolve(json({ ...sampleFrame(), host })));
    vi.stubGlobal("fetch", fetchMock);
    renderPage();
    await screen.findByText(/No process groups recorded yet/);
    expect(screen.queryByRole("region", { name: "Host" })).not.toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalledWith(expect.stringMatching(/^\/api\/top\?/), expect.anything());
  });
});

describe("scope and service filters", () => {
  it("filters by scope and offers the service kind, keeping both in the URL", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(othersFrame()))));
    window.history.replaceState(null, "", "/?topOther=1");
    renderPage();
    await screen.findByRole("row", { name: /^postgresql@17/ });
    fireEvent.focus(screen.getByRole("combobox", { name: "Kind" }));
    expect(screen.getByRole("option", { name: "service" })).toBeInTheDocument();
    fireEvent.blur(screen.getByRole("combobox", { name: "Kind" }));
    choose("Scope", "system");
    expect(screen.queryByRole("row", { name: /^postgresql@17/ })).not.toBeInTheDocument();
    expect(screen.getByRole("row", { name: /^system/ })).toBeInTheDocument();
    expect(window.location.search).toBe("?topScope=system&topOther=1");
  });

  it("opens with the scope the URL names", async () => {
    window.history.replaceState(null, "", "/?topScope=user&topOther=1");
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json(othersFrame()))));
    renderPage();
    await screen.findByRole("row", { name: /^other/ });
    expect(screen.getByRole("combobox", { name: "Scope" })).toHaveValue("user");
    expect(screen.getByRole("combobox", { name: "Group by" })).toHaveValue("Process tree");
    expect(screen.queryByRole("row", { name: /^system/ })).not.toBeInTheDocument();
  });
});
