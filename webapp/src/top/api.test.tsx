import { afterEach, describe, expect, it, vi } from "vitest";
import { applyProcessAction, fetchTopFrame, fetchTopProcesses, framesFromRecords, mergeFacetFrame, topFacetsStream, type FacetFrame, type ProcessFacetsHeader } from "./api";
import { sampleFrame } from "./testFrames";

describe("mergeFacetFrame", () => {
  const header: ProcessFacetsHeader = { pid: 42, key: "42@1", name: "acme", command: "acme serve", context: {} };
  const file = (fd: number) => ({ fd: `${fd}r`, type: "REG", name: `/work/acme/file-${fd}` });
  const listening = { fd: "7u", type: "IPv4", name: "localhost:8080", protocol: "TCP", state: "LISTEN", localAddr: "127.0.0.1:8080", port: 8080 };
  const counts = (openFiles: number) => ({ openFiles, sockets: 1, ports: 1, connections: 0 });
  const reset: FacetFrame = { op: "reset", readAt: "2026-12-02T10:00:00Z", header, counts: counts(3), rows: { openFiles: [file(1), file(2)], sockets: [listening] }, complete: false };

  it("holds a reset's rows, appends each page's, and is complete with the reading's last page", () => {
    const first = mergeFacetFrame(undefined, reset);
    expect(first).toEqual({ header, readAt: reset.readAt, counts: counts(3), complete: false, descriptors: { openFiles: [file(1), file(2)], sockets: [listening], ports: [], connections: [] } });
    const whole = mergeFacetFrame(first, { op: "page", readAt: reset.readAt, rows: { openFiles: [file(3)], ports: [listening] }, complete: true });
    expect(whole.descriptors).toEqual({ openFiles: [file(1), file(2), file(3)], sockets: [listening], ports: [listening], connections: [] });
    expect(whole.complete).toBe(true);
  });

  it("applies a delta by removing one held occurrence of each removed row and appending the added, keeping the header it did not resend", () => {
    const held = mergeFacetFrame(undefined, { ...reset, rows: { openFiles: [file(1), file(2), file(2)] }, complete: true });
    const next = mergeFacetFrame(held, { op: "delta", readAt: "2026-12-02T10:00:05Z", counts: counts(3), removed: { openFiles: [file(2)] }, rows: { openFiles: [file(4)] }, complete: true });
    expect(next.descriptors.openFiles).toEqual([file(1), file(2), file(4)]);
    expect(next.header).toBe(header);
    expect(next.readAt).toBe("2026-12-02T10:00:05Z");
  });

  it.each<[string, FacetFrame]>([
    ["a page before any reset", { op: "page", readAt: reset.readAt, rows: { openFiles: [file(1)] }, complete: true }],
    ["a delta before any reset", { op: "delta", readAt: reset.readAt, counts: counts(1), complete: true }],
    ["a reset with no header", { op: "reset", readAt: reset.readAt, counts: counts(0), complete: true }],
  ])("refuses %s", (_name, frame) => {
    expect(() => mergeFacetFrame(undefined, frame)).toThrow(/before any reset|no header/);
  });

  it("refuses a delta removing a row it does not hold", () => {
    const held = mergeFacetFrame(undefined, { ...reset, complete: true });
    expect(() => mergeFacetFrame(held, { op: "delta", readAt: reset.readAt, counts: counts(2), removed: { openFiles: [file(9)] }, complete: true })).toThrow(/does not hold/);
  });

  it("follows at the refresh interval, and reads once and ends while refresh is paused", () => {
    expect(topFacetsStream(42, 5000)).toBe("/api/top/facets?pid=42&all=true&follow=1&everyMs=5000");
    expect(topFacetsStream(42, false)).toBe("/api/top/facets?pid=42&all=true&follow=1&once=1");
  });
});

afterEach(() => vi.unstubAllGlobals());

describe("framesFromRecords", () => {
  it("groups rows into frames by tick, oldest first, keeping each tick's row order", () => {
    const [first, second] = [sampleFrame(1), sampleFrame(2)];
    const interleaved = [second.groups[0]!, first.groups[0]!, second.groups[1]!, first.groups[1]!, first.groups[2]!, first.groups[3]!];
    const frames = framesFromRecords(interleaved as unknown as Record<string, unknown>[]);
    expect(frames.map(frame => ({ tick: frame.tick, sampledAt: frame.sampledAt, keys: frame.groups.map(g => g.key) }))).toEqual([
      { tick: 1, sampledAt: first.sampledAt, keys: ["claude:1", "vitest:2", "chrome:3", "gavel:4"] },
      { tick: 2, sampledAt: second.sampledAt, keys: ["claude:1", "vitest:2"] },
    ]);
  });

  it("makes no frames of no rows", () => {
    expect(framesFromRecords([])).toEqual([]);
  });

  it("refuses a row without a numeric tick", () => {
    expect(() => framesFromRecords([{ key: "claude:1", tick: "1" }])).toThrow(/no numeric tick/);
  });
});

describe("fetchTopFrame", () => {
  it("asks for the latest frame with the choice of all and net", async () => {
    const frame = sampleFrame();
    const fetchMock = vi.fn(() => Promise.resolve(new Response(JSON.stringify(frame))));
    vi.stubGlobal("fetch", fetchMock);
    expect(await fetchTopFrame({ all: true, net: false })).toEqual(frame);
    expect(fetchMock).toHaveBeenCalledWith("/api/top?all=true&net=false", expect.anything());
  });

  it("reports the server's refusal", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response("net bytes are unsupported here\n", { status: 501 }))));
    await expect(fetchTopFrame({ all: false, net: true })).rejects.toThrow("read process groups failed (501): net bytes are unsupported here");
  });
});

describe("fetchTopProcesses", () => {
  const reading = { sampledAt: "2026-10-25T10:00:01Z", tick: 1, processes: [] };

  it.each([
    ["a program by name", { name: "Google Chrome Helper" }, "/api/top/processes?name=Google+Chrome+Helper&all=true"],
    ["a process and its subtree by pid", { pid: 4242 }, "/api/top/processes?pid=4242&all=true"],
  ])("asks for %s, with the processes no group holds", async (_what, target, url) => {
    const fetchMock = vi.fn(() => Promise.resolve(new Response(JSON.stringify(reading))));
    vi.stubGlobal("fetch", fetchMock);
    expect(await fetchTopProcesses(target)).toEqual(reading);
    expect(fetchMock).toHaveBeenCalledWith(url, expect.anything());
  });

  it("reports the server's refusal", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response("give a program's name= or a process's pid=, one of them\n", { status: 400 }))));
    await expect(fetchTopProcesses({ pid: 0 })).rejects.toThrow("read processes failed (400): give a program's name= or a process's pid=, one of them");
  });
});

describe("applyProcessAction", () => {
  const key = "4242@100";

  // The bodies are processcontrol.Request as internal/server/process_action.go decodes it: key, action, and the one of nice or signal the action takes.
  it.each([
    ["terminate", { key, action: "terminate" }, '{"key":"4242@100","action":"terminate"}'],
    ["force kill", { key, action: "signal", signal: "SIGKILL" }, '{"key":"4242@100","action":"signal","signal":"SIGKILL"}'],
    ["renice", { key, action: "renice", nice: -5 }, '{"key":"4242@100","action":"renice","nice":-5}'],
  ] as const)("posts a %s as the JSON the server decodes strictly", async (_name, request, body) => {
    const fetchMock = vi.fn(() => Promise.resolve(new Response(null, { status: 204 })));
    vi.stubGlobal("fetch", fetchMock);
    await applyProcessAction(request);
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith("/api/top/action", { method: "POST", headers: { "Content-Type": "application/json" }, body });
  });

  it.each([
    [403, "permission denied", "SIGKILL 4242@100 failed (403): permission denied", { key, action: "signal", signal: "SIGKILL" }],
    [409, "process exited or identity changed", "terminate 4242@100 failed (409): process exited or identity changed", { key, action: "terminate" }],
  ] as const)("reports the server's %s refusal", async (status, text, message, request) => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response(`${text}\n`, { status }))));
    await expect(applyProcessAction(request)).rejects.toThrow(message);
  });
});

describe("framesFromRecords origin", () => {
  it("refuses a row recorded without an origin", () => {
    expect(() => framesFromRecords([{ key: "claude:1", tick: 1 }])).toThrow(/has no origin/);
  });
});
