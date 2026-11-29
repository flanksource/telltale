import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { parseNdjson, runFilterQuery, traceExportUrl, type RunTraces, type TracesStatus } from "./api";
import { sampleFrame } from "../top/testFrames";
import TracesPage from "./TracesPage";

beforeEach(() => {
  window.history.replaceState(null, "", "/?viewer=1");
  vi.stubGlobal("EventSource", class extends EventTarget {
    close() {}
  });
});
afterEach(() => vi.unstubAllGlobals());

const runId = "run-2026-10-24T10-00-00Z";
const mount = `/api/traces/${runId}`;
const processRefs = {
  tree: { kind: "process", stream: "tree-1" },
  samples: { kind: "process_metrics", stream: "tree-1-metrics" },
  facets: { kind: "process_facets", stream: "tree-1-facets" },
  stacks: { kind: "stacks", stream: "stacks-1" },
};

const finished: RunTraces = {
  runId,
  mount,
  dir: `/cache/telltale/traces/${runId}`,
  status: "succeeded",
  command: ["curl", "https://example.com"],
  exitCode: 0,
  captures: [{ kind: "http", ref: { kind: "http", stream: "proxy-1", toSeq: 2 }, summary: { count: 2 } }],
  process: processRefs,
};

const running: RunTraces = {
  runId: "run-2026-10-24T11-00-00Z",
  mount: "/api/traces/run-2026-10-24T11-00-00Z",
  dir: "/cache/telltale/traces/run-2026-10-24T11-00-00Z",
  status: "running",
  command: ["sh", "-c", "sleep 60"],
  captures: [],
  process: processRefs,
  live: { sessions: { tree: "s-tree", samples: "s-samples", stacks: "s-stacks" } },
};

function json(value: unknown, status = 200): Response {
  return new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });
}

// serve answers the run list with status and every store route with an empty stream.
function serve(status: TracesStatus) {
  const fetchMock = vi.fn((url: string, init?: RequestInit) => {
    if (url === "/api/traces" || url.startsWith("/api/traces?")) return Promise.resolve(json(status));
    if (init?.method === "DELETE") return Promise.resolve(new Response(null, { status: 202 }));
    if (url.endsWith("/traces/kinds")) return Promise.resolve(json([{ name: "http", title: "HTTP traffic", exportFormats: [{ name: "har", ext: "har", mime: "application/json" }] }]));
    if (url.includes("/seq?")) return Promise.resolve(json({ seq: 0 }));
    if (url.endsWith("/processes")) return Promise.resolve(json({ armed: false, rows: [] }));
    if (url.includes("/export?")) return Promise.resolve(new Response(""));
    if (url.includes("/records?")) return Promise.resolve(json({ rows: [], nextCursor: "" }));
    return Promise.resolve(new Response("", { status: 404 }));
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function renderPage() {
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <TracesPage />
    </QueryClientProvider>,
  );
}

const statusTexts = () => screen.queryAllByRole("status").map(status => status.textContent);

describe("trace run viewer", () => {
  it("switches replay runs from the run picker and preserves the selected run in the URL", async () => {
    const other: RunTraces = { ...finished, runId: "other-run", mount: "/api/traces/other-run" };
    window.history.replaceState(null, "", `/?viewer=1&run=${other.runId}&topTab=recorded`);
    const fetchMock = serve({ runs: [finished, other] });
    renderPage();
    const picker = await screen.findByRole("combobox", { name: "Run" });
    expect(picker).toHaveValue(`${other.runId} (succeeded)`);
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith(`${other.mount}/records?sort=timestamp&excludeKind=process&presentation=ansi&limit=100&tail=1`, expect.anything()));
    fireEvent.focus(picker);
    fireEvent.mouseDown(await screen.findByRole("option", { name: `${runId} (succeeded)` }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith(`${mount}/records?sort=timestamp&excludeKind=process&presentation=ansi&limit=100&tail=1`, expect.anything()));
    await waitFor(() => expect(new URLSearchParams(window.location.search).get("run")).toBe(runId));
    expect(new URLSearchParams(window.location.search).get("topTab")).toBe("recorded");
    expect(new URLSearchParams(window.location.search).get("viewer")).toBe("1");
  });

  it.each(["sql_deadlock", "sql_xevent", "jvm_jfr"])("shows %s captures without a local process tree", async kind => {
    const fetchMock = serve({ runs: [{ ...finished, command: undefined, process: undefined, captures: [{ kind, ref: { kind, stream: "connection-or-agent", toSeq: 2 }, summary: { count: 2 } }] }] });
    renderPage();
    expect(await screen.findByText("host run")).toBeInTheDocument();
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith(`${mount}/records?sort=timestamp&excludeKind=process&presentation=ansi&limit=100&tail=1`, expect.anything()));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("says the viewer holds no run when the server lists none", async () => {
    serve({ runs: [] });
    renderPage();
    expect(await screen.findByText("The viewer has no trace run.")).toBeInTheDocument();
  });

  it("shows the newest run's command, exit code and captures", async () => {
    serve({ runs: [finished] });
    renderPage();
    expect(await screen.findByText("curl https://example.com")).toBeInTheDocument();
    expect(screen.getByText(/exited with code 0/)).toBeInTheDocument();
    expect(screen.queryByRole("combobox", { name: "Run" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("combobox", { name: "Capture" }));
    expect(await screen.findByRole("option", { name: "http" })).toBeInTheDocument();
  });

  it("names an attached run by its pid and lists the checkpoints that failed", async () => {
    const attached: RunTraces = {
      ...finished, command: undefined, pid: 4242, status: "failed",
      checkpointErrors: ["stacks stop checkpoint: process 4242 has no gops address"],
    };
    serve({ runs: [attached] });
    renderPage();
    expect(await screen.findByText("pid 4242")).toBeInTheDocument();
    expect(screen.getByText(/attached run ended/)).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("stacks stop checkpoint: process 4242 has no gops address");
  });

  it("says why a run could not end cleanly", async () => {
    const error = "stop query trace: read provider prometheus: connection not found";
    serve({ runs: [{ ...finished, status: "failed", error }] });
    renderPage();
    expect(await screen.findByRole("alert")).toHaveTextContent(error);
  });

  it("links no definitions page and no query page in the read-only viewer, which serves neither", async () => {
    serve({ runs: [{ ...finished, definition: { name: "checkout flow", resourceVersion: "v1", spec: {} } }] });
    renderPage();
    await screen.findByText("curl https://example.com");
    expect(screen.queryByRole("link", { name: /Definition checkout flow/ })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("tab", { name: "Captures" }));
    expect(await screen.findByRole("button", { name: "Export" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Open in query" })).not.toBeInTheDocument();
  });

  it("lists every failure of a run, each in its own alert", async () => {
    serve({ runs: [{ ...finished, status: "failed", error: "stop failed", checkpointErrors: ["checkpoint one failed", "checkpoint two failed"] }] });
    renderPage();
    await waitFor(() => expect(screen.getAllByRole("alert")).toHaveLength(3));
    expect(screen.getAllByRole("alert").map(alert => alert.textContent).join("|")).toMatch(/stop failed.*checkpoint one failed.*checkpoint two failed/);
  });

  it("names a running standing store and offers no Stop for it", async () => {
    const receiver: RunTraces = {
      runId: "receiver", mount: "/api/traces/receiver", dir: "/cache/telltale/otel", status: "running", standing: true,
      captures: [{ kind: "spans", ref: { kind: "spans", stream: "received" } }],
    };
    serve({ runs: [receiver] });
    renderPage();
    expect(await screen.findByText("standing store")).toBeInTheDocument();
    expect(statusTexts()).toContain("running");
    expect(screen.queryByText(/exited with code/)).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Stop" })).not.toBeInTheDocument();
  });

  it("says why a run that did not finish cannot be shown", async () => {
    serve({ runs: [{ runId: "run-crashed", mount: "/api/traces/run-crashed", dir: "/work/run-crashed", status: "unfinished", unavailable: "the run did not finish: it left no run.json" }] });
    renderPage();
    expect(await screen.findByRole("alert")).toHaveTextContent(/left no run.json/);
  });

  it("shows the shared loading indicator until the run list answers", async () => {
    serve({ runs: [finished] });
    renderPage();
    expect(screen.getByRole("status", { name: "Loading" })).toHaveTextContent("Loading trace run…");
    await screen.findByText("curl https://example.com");
  });

  it("surfaces a failed run listing and retries it", async () => {
    let attempts = 0;
    vi.stubGlobal("fetch", vi.fn((url: string) => {
      if (!url.startsWith("/api/traces")) return Promise.resolve(new Response("", { status: 404 }));
      return Promise.resolve(++attempts <= 1 ? new Response("store unreadable", { status: 500 }) : json({ runs: [] }));
    }));
    renderPage();
    expect(await screen.findByRole("alert")).toHaveTextContent("list trace runs failed (500): store unreadable");
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("The viewer has no trace run.")).toBeInTheDocument();
  });

  it("selects the run a navigation puts in the URL while the page is shown", async () => {
    const other: RunTraces = { ...finished, runId: "run-older", mount: "/api/traces/run-older", command: ["wget", "https://example.org"] };
    serve({ runs: [finished, other] });
    renderPage();
    expect(await screen.findByText("curl https://example.com")).toBeInTheDocument();

    act(() => {
      window.history.pushState(null, "", "/?viewer=1&run=run-older");
      window.dispatchEvent(new PopStateEvent("popstate"));
    });

    expect(await screen.findByText("wget https://example.org")).toBeInTheDocument();
  });

  it("shows a live run as running and offers no Stop in the read-only viewer", async () => {
    serve({ runs: [running] });
    renderPage();
    expect(await screen.findByText("sh -c sleep 60")).toBeInTheDocument();
    expect(statusTexts()).toContain("running");
    expect(screen.queryByRole("button", { name: "Stop" })).not.toBeInTheDocument();
  });
});

describe("host runs recording process groups", () => {
  const groupsRef = { kind: "process", stream: "groups-1" };
  const hostRun: RunTraces = {
    runId: "run-2026-10-25T12-00-00Z",
    mount: "/api/traces/run-2026-10-25T12-00-00Z",
    dir: "/cache/telltale/traces/run-2026-10-25T12-00-00Z",
    status: "running",
    captures: [{ kind: "process", ref: groupsRef }],
  };

  // serveGroups answers the run list with runs and the run's group rows with one tick of sampleFrame.
  function serveGroups(runs: RunTraces[]) {
    const rows = sampleFrame().groups.map(row => JSON.stringify(row)).join("\n");
    vi.stubGlobal("EventSource", class extends EventTarget {
      closed = false;
      constructor(url: string) {
        super();
        queueMicrotask(() => {
          if (this.closed) return;
          if (url.startsWith("/api/traces?")) {
            this.dispatchEvent(new MessageEvent("message", { data: JSON.stringify({ runs }) }));
            return;
          }
          if (url.includes("/processes?")) this.dispatchEvent(new MessageEvent("message", { data: JSON.stringify({ armed: true, rows: [] }) }));
          this.dispatchEvent(new Event("end"));
        });
      }
      close() { this.closed = true; }
    });
    const fetchMock = vi.fn((url: string, init?: RequestInit) => {
      if (url.includes("/process/groups?")) return Promise.resolve(json({ highSeq: 4, frames: [sampleFrame()] }));
      if (url === "/api/traces" || url.startsWith("/api/traces?")) return Promise.resolve(json({ runs }));
      if (init?.method === "DELETE") return Promise.resolve(new Response(null, { status: 202 }));
      if (url.endsWith("/traces/kinds")) return Promise.resolve(json([{ name: "process", title: "Processes", exportFormats: [] }]));
      if (url.includes("/seq?")) return Promise.resolve(json({ seq: 4 }));
      if (url.endsWith("/processes")) return Promise.resolve(json({ armed: true, rows: [] }));
      if (url.includes("/export?")) return Promise.resolve(new Response(rows));
      if (url.includes("/records?")) return Promise.resolve(json({ rows: [], nextCursor: "" }));
      return Promise.resolve(new Response("", { status: 404 }));
    });
    vi.stubGlobal("fetch", fetchMock);
    return fetchMock;
  }

  it("shows a running host run's groups as a host run", async () => {
    serveGroups([hostRun]);
    renderPage();
    expect(await screen.findByText("host run")).toBeInTheDocument();
    expect(statusTexts()).toContain("running");
  });

  it("shows a stopped host run's groups instead of saying it is unavailable", async () => {
    serveGroups([{ ...hostRun, status: "succeeded", captures: [{ kind: "process", ref: { ...groupsRef, toSeq: 4 } }] }]);
    renderPage();
    fireEvent.click(await screen.findByRole("tab", { name: "Process details" }));
    expect(await screen.findByRole("row", { name: /^claude/ })).toBeInTheDocument();
    expect(screen.getByText("host run")).toBeInTheDocument();
    expect(screen.getByText(/ended/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Stop" })).not.toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });
});

describe("trace windows", () => {
  it("builds a window's export URL under the run's mount", () => {
    expect(traceExportUrl(mount, { kind: "http", stream: "proxy-1", afterSeq: 3, toSeq: 9 }, "har"))
      .toBe(`${mount}/api/v1/traces/http/export?stream=proxy-1&afterSeq=3&toSeq=9&format=har`);
  });

  it("reads one record per non-empty NDJSON line", () => {
    expect(parseNdjson('{"seq":1}\n\n{"seq":2}\n')).toEqual([{ seq: 1 }, { seq: 2 }]);
  });

  it("puts only a filter's non-empty fields in its query", () => {
    expect(runFilterQuery({ q: "", status: "failed", kind: "http" })).toBe("status=failed&kind=http");
  });
});
