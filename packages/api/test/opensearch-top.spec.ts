import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { once } from "node:events";
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { createServer, type Server } from "node:http";
import { basename, join, resolve } from "node:path";
import { afterAll, beforeAll, describe, expect, it } from "vitest";

let testDir: string;
let cli: ChildProcessWithoutNullStreams;
let backend: Server;
let backendURL: string;
let apiURL: string;
let active = true;
let holdSearch = false;
let releaseSearch: (() => void) | undefined;
let heldQuery = "";
const searchQuery = '{"query":{"match_all":{}}}';

interface Run { runId: string; mount: string; status: string }
interface Frame { id: string; observed: number; retained: number; summary: { state?: string; clusterMetrics: Record<string, unknown> } }
interface Top {
  frame: Frame;
  rows: Record<string, unknown>[];
  table: { node: { columns: { name: string; defaultHidden?: boolean }[]; rows: { detail?: unknown }[] } };
}

function startCLI(args: string[]): ChildProcessWithoutNullStreams {
  return spawn(".bin/telltale", [...args, "--data-dir", testDir], { env: { ...process.env, XDG_CONFIG_HOME: join(testDir, "config") } });
}

function startSource() {
  holdSearch = true;
  return startCLI(["run", "query", "--opensearch-activity", "--provider", JSON.stringify({
    type: "opensearch", query: searchQuery, opensearch: { address: backendURL, index: "logs", limit: "1" },
  })]);
}

function awaitOutput(child: ChildProcessWithoutNullStreams, pattern: RegExp): Promise<string> {
  return new Promise((resolve, reject) => {
    let output = "";
    const read = (chunk: Buffer) => {
      output += chunk.toString();
      const match = pattern.exec(output)?.[1];
      if (match) resolve(match);
    };
    child.stdout.on("data", read);
    child.stderr.on("data", read);
    child.once("error", reject);
    child.once("exit", code => reject(new Error(`Telltale exited (${code}) before ${pattern.source}: ${output}`)));
  });
}

beforeAll(async () => {
  backend = createServer((request, response) => {
    const path = new URL(request.url ?? "/", "http://localhost").pathname;
    const send = (value: unknown) => {
      response.setHeader("Content-Type", "application/json");
      response.end(JSON.stringify(value));
    };
    if (path === "/") return send({});
    if (path === "/_cluster/health") return send({ cluster_name: "search-fixture", status: "yellow", active_shards_percent_as_number: 80 });
    if (path.startsWith("/_nodes/")) return send({ nodes: { node: { jvm: { mem: { heap_used_percent: 64 } }, os: { cpu: { percent: 0 } } } } });
    if (path === "/_tasks") {
      const tasks = active || heldQuery ? [
        { node: "node", id: 1, action: "indices:data/read/search", running_time_in_nanos: 1e9, headers: { "X-Opaque-Id": heldQuery || "orders" } },
        { node: "node", id: 2, action: "indices:data/read/search", running_time_in_nanos: 2e9 },
        { node: "node", id: 3, action: "indices:data/read/search[phase/query]", parent_task_id: "node:2", running_time_in_nanos: 1e9 },
      ] : [];
      return send({ tasks });
    }
    if (path === "/logs/_search") {
      heldQuery = String(request.headers["x-opaque-id"] ?? "");
      releaseSearch = () => {
        heldQuery = "";
        send({ hits: { total: { value: 1, relation: "eq" }, hits: [{ _id: "one", _index: "logs", _source: { message: "order received" } }] } });
      };
      if (!holdSearch) releaseSearch();
      return;
    }
    response.writeHead(404).end(path);
  });
  backend.listen(0, "127.0.0.1");
  await once(backend, "listening");
  const address = backend.address();
  if (!address || typeof address === "string") throw new Error("OpenSearch fixture has no Internet address");
  backendURL = `http://127.0.0.1:${address.port}`;
  await mkdir(".tmp", { recursive: true });
  testDir = await mkdtemp(resolve(".tmp", "opensearch-top-"));
  const connections = join(testDir, "config", "flanksource", "connections");
  await mkdir(connections, { recursive: true });
  await writeFile(join(connections, "search.yaml"), JSON.stringify({
    apiVersion: "mission-control.flanksource.com/v1", kind: "Connection", metadata: { name: "search" },
    spec: { opensearch: { urls: [backendURL] } },
  }));
  const profiles = join(testDir, "config", "telltale", "profiles");
  await mkdir(profiles, { recursive: true });
  await writeFile(join(profiles, "orders.yaml"), JSON.stringify({
    profile: "orders", query: searchQuery, provider: { type: "opensearch", options: { address: backendURL, index: "logs", limit: "1" } },
  }));
  cli = startCLI(["serve", "--port", "0"]);
  apiURL = await awaitOutput(cli, /Telltale API: (http:\/\/\S+)/);
});

afterAll(async () => {
  if (cli?.exitCode === null) {
    const stopped = once(cli, "exit");
    cli.kill("SIGTERM");
    await stopped;
  }
  if (backend?.listening) {
    backend.closeAllConnections();
    await new Promise<void>(resolve => backend.close(() => resolve()));
  }
  if (testDir) await rm(testDir, { recursive: true, force: true });
});

const start = (params: Record<string, unknown>, duration?: string) => fetch(`${apiURL}/api/traces`, {
  method: "POST", headers: { "Content-Type": "application/json" },
  body: JSON.stringify({ duration, traces: { opensearch_top: [{ enabled: true, ...params }] } }),
});

async function monitor(params: Record<string, unknown>, duration?: string): Promise<Run> {
  const response = await start(params, duration);
  const body = await response.text();
  expect(response.status, body).toBe(201);
  return JSON.parse(body) as Run;
}

async function frames(run: Run): Promise<Frame[]> {
  const response = await fetch(`${apiURL}${run.mount}/traces/opensearch_top/records?view=frames`);
  if (response.status === 404) return [];
  expect(response.ok, await response.clone().text()).toBe(true);
  return response.json() as Promise<Frame[]>;
}

async function top(run: Run, frame: Frame): Promise<Top> {
  const response = await fetch(`${apiURL}${run.mount}/traces/opensearch_top/records?view=top&frame=${frame.id}`);
  expect(response.ok, await response.clone().text()).toBe(true);
  return response.json() as Promise<Top>;
}

async function status(run: Run): Promise<string | undefined> {
  const { runs } = await (await fetch(`${apiURL}/api/traces`)).json() as { runs: Run[] };
  return runs.find(item => item.runId === run.runId)?.status;
}

describe("OpenSearch top", () => {
  it("validates incompatible sources and records ranked searches and idle frames", async () => {
    const invalid = await start({ profile: "orders", connection: "connection://search" });
    expect(invalid.ok).toBe(false);
    expect(await invalid.text()).toContain("exactly one");

    const run = await monitor({ connection: "connection://search", poll: "100ms", top: 1 }, "2s");
    const [first] = await frames(run);
    expect(first).toMatchObject({ observed: 2, retained: 1, summary: { clusterMetrics: { status: "yellow", heapPercent: 64, cpuPercent: 0 } } });
    const ranked = await top(run, first!);
    expect(ranked.rows).toMatchObject([{ taskId: "node:2", elapsedMs: 2000 }]);
    expect(ranked.table.node.columns.filter(column => !column.defaultHidden).map(column => column.name)).toEqual([
      "state", "description", "elapsedMs", "cpuMs", "memoryBytes", "node", "queryId", "rowsRead", "percentComplete",
    ]);
    expect(ranked.table.node.columns).toContainEqual(expect.objectContaining({ name: "taskId", defaultHidden: true }));
    expect(ranked.table.node.rows[0]?.detail).toBeDefined();
    active = false;
    await expect.poll(async () => (await frames(run)).at(-1)?.observed).toBe(0);
    const idle = (await frames(run)).at(-1)!;
    expect((await top(run, idle)).rows).toEqual([]);
  });

  it("attaches to a live query in another process and replays the completed progress", async () => {
    const source = startSource();
    const ended = once(source, "exit");
    try {
      const sourceID = basename(await awaitOutput(source, /Recording the host into (.+); Ctrl\+C stops/));
      await expect.poll(() => heldQuery).toMatch(/^commons-db-query-/);
      const run = await monitor({ runId: sourceID });
      await expect.poll(async () => (await frames(run)).map(frame => frame.summary.state), { timeout: 7000 }).toContain("running");
      const short = await monitor({ runId: sourceID }, "200ms");
      await expect.poll(() => status(short)).toBe("succeeded");
      expect(source.exitCode).toBeNull();
      expect(heldQuery).toMatch(/^commons-db-query-/);
      releaseSearch?.();
      expect(await ended).toEqual([0, null]);
      await expect.poll(() => status(run), { timeout: 7000 }).toBe("succeeded");
      const completed = (await frames(run)).at(-1)!;
      const outcome = (await top(run, completed)).rows;
      expect(outcome).toMatchObject([{ state: "completed", pages: 1, rowsRead: 1, percentComplete: 100 }]);

      const replay = await monitor({ runId: sourceID });
      await expect.poll(() => status(replay)).toBe("succeeded");
      const replayed = (await frames(replay)).at(-1)!;
      expect((await top(replay, replayed)).rows).toMatchObject([{
        state: "completed", pages: 1, rowsRead: 1, percentComplete: 100,
        queryId: outcome[0]?.queryId, sampledAt: outcome[0]?.sampledAt,
      }]);
    } finally {
      holdSearch = false;
      if (source.exitCode === null && source.signalCode === null) {
        releaseSearch?.();
        source.kill("SIGTERM");
        await ended;
      }
    }
  }, 15000);

  it("ends the attachment when the source exits without sealing activity", async () => {
    const source = startSource();
    const ended = once(source, "exit");
    try {
      const sourceID = basename(await awaitOutput(source, /Recording the host into (.+); Ctrl\+C stops/));
      await expect.poll(() => heldQuery).toMatch(/^commons-db-query-/);
      const run = await monitor({ runId: sourceID });
      source.kill("SIGKILL");
      expect(await ended).toEqual([null, "SIGKILL"]);
      await expect.poll(() => status(run), { timeout: 7000 }).toBe("failed");
    } finally {
      holdSearch = false;
      releaseSearch?.();
      if (source.exitCode === null && source.signalCode === null) {
        source.kill("SIGTERM");
        await ended;
      }
    }
  });

  it("records final progress even when a saved profile completes before sampling", async () => {
    const run = await monitor({ profile: "orders" });
    await expect.poll(() => status(run)).toBe("succeeded");
    const completed = (await frames(run)).at(-1)!;
    expect((await top(run, completed)).rows).toMatchObject([{ state: "completed", pages: 1, rowsRead: 1, percentComplete: 100 }]);
  });
});
