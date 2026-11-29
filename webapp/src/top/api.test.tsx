import { afterEach, describe, expect, it, vi } from "vitest";
import { applyProcessAction, fetchTopFrame, fetchTopProcesses, framesFromRecords } from "./api";
import { sampleFrame } from "./testFrames";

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
