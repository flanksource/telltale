import {
  execFile,
  spawn,
  type ChildProcessWithoutNullStreams,
} from "node:child_process";
import { once } from "node:events";
import { mkdir, mkdtemp, rm } from "node:fs/promises";
import { join, resolve } from "node:path";
import { promisify } from "node:util";
import { afterAll, beforeAll, describe, expect, it } from "vitest";

const run = promisify(execFile);
const traceID = "11111111111111111111111111111111";
let server: ChildProcessWithoutNullStreams;
let testDir: string;
let apiURL: string;

beforeAll(async () => {
  await mkdir(".tmp", { recursive: true });
  testDir = await mkdtemp(resolve(".tmp/otel-api-"));
  await run("go", [
    "run",
    "./internal/tracequery/testdata/seed",
    "--data-dir",
    join(testDir, "cache", "telltale"),
  ]);
  server = spawn(resolve(".bin/telltale"), ["serve", "--port", "0"], {
    cwd: testDir,
    env: { ...process.env, XDG_CONFIG_HOME: join(testDir, "config"), XDG_CACHE_HOME: join(testDir, "cache") },
  });
  apiURL = await new Promise<string>((resolveURL, reject) => {
    let output = "";
    server.stdout.on("data", (chunk: Buffer) => {
      output += chunk.toString();
      const match = /Telltale API: (http:\/\/\S+)/.exec(output);
      if (match) resolveURL(match[1]);
    });
    server.stderr.on("data", (chunk: Buffer) => {
      output += chunk.toString();
    });
    server.once("error", reject);
    server.once("exit", (code) =>
      reject(new Error(`Server exited (${code}): ${output}`)),
    );
  });
}, 60000);
afterAll(async () => {
  if (server?.exitCode === null) {
    const stopped = once(server, "exit");
    server.kill("SIGTERM");
    await stopped;
  }
  if (testDir) await rm(testDir, { recursive: true, force: true });
});

describe("OpenTelemetry search API", () => {
  it("finds whole traces by a span, and by another span beside it", async () => {
    const filter = (value: Record<string, string>) => encodeURIComponent(JSON.stringify(value));
    const failedPayment = encodeURIComponent(JSON.stringify([
      { services: { payments: "include" }, statuses: { error: "include" }, attributes: { "http.status_code=5*": "include" } },
    ]));
    const response = await fetch(
      `${apiURL}/api/otel?source=records&operations=${filter({ "POST /orders": "include" })}&minDuration=100ms&minSpans=2&and=${failedPayment}`,
    );
    expect(response.status).toBe(200);
    expect(await response.json()).toMatchObject({
      total: 1,
      traces: [
        {
          traceId: traceID,
          service: "checkout",
          durationMs: 120,
          spanCount: 3,
          errors: 1,
        },
      ],
    });
    const all = (await (
      await fetch(`${apiURL}/api/otel?source=records`)
    ).json()) as { total: number };
    expect(all.total).toBe(3);
  });
  it("holds the filters of a search to one span", async () => {
    const include = (value: string) => encodeURIComponent(JSON.stringify({ [value]: "include" }));
    const response = await fetch(`${apiURL}/api/otel?source=records&operations=${include("POST /orders")}&statuses=${include("error")}`);
    expect(await response.json()).toMatchObject({ total: 0, traces: [] });
  });
  it("offers what the spans of the window have", async () => {
    const response = await fetch(`${apiURL}/api/otel?source=records&__lookup=filters&__lookup_filter=services`);
    expect(response.status).toBe(200);
    const { filters } = (await response.json()) as { filters: { services: { options: Record<string, unknown> } } };
    expect(Object.keys(filters.services.options).sort()).toEqual(["checkout", "database", "payments", "search"]);
  });
  it("retrieves a complete trace with parents and attributes", async () => {
    const response = await fetch(
      `${apiURL}/api/otel/trace/${traceID}?source=records`,
    );
    expect(response.status).toBe(200);
    expect(await response.json()).toMatchObject({
      missingParents: [],
      spans: expect.arrayContaining([
        expect.objectContaining({
          operation: "charge",
          parentId: "1111111111111111",
          attributes: {
            "http.status_code": 500,
            "error.message": "payment declined",
          },
        }),
      ]),
    });
  });
  it("serves the schema, source catalog and OpenAPI", async () => {
    expect(await (await fetch(`${apiURL}/api/otel/form`)).json()).toMatchObject(
      {
        schema: {
          properties: {
            attributes: { type: "object" },
            and: { type: "array" },
            source: { type: "string" },
            minSpans: { type: "integer" },
            format: { enum: ["flat", "jaeger"] },
          },
        },
        defaults: { source: "records", lookback: "1h", minSpans: 2 },
      },
    );
    expect(await (await fetch(`${apiURL}/api/otel/sources`)).json()).toEqual([
      { id: "records", name: "Recorded traces", type: "records" },
    ]);
    const spec = await (await fetch(`${apiURL}/api/openapi.json`)).json();
    expect(spec).toHaveProperty("paths./api/otel");
    expect(spec).toHaveProperty("paths./v1/profiles.post.parameters", [
      expect.objectContaining({ name: "OTLP-Profiles-Development-Version", in: "header", required: true }),
    ]);
    expect((await fetch(`${apiURL}/v1/profiles`, { method: "POST" })).status).toBe(404);
  });
  it.each([
    "limit=1001",
    "minDuration=-1ms",
    `statuses=${encodeURIComponent(JSON.stringify({ maybe: "include" }))}`,
    `services=${encodeURIComponent(JSON.stringify({ checkout: "only" }))}`,
    "from=not-a-date",
    "attributes=oops",
    "and=oops",
    "__lookup=filters&__lookup_filter=unknown",
    "unknown=1",
    "source=records&source=records",
  ])("refuses invalid search %s", async (query) => {
    const response = await fetch(
      `${apiURL}/api/otel?${query.startsWith("source=") ? query : `source=records&${query}`}`,
    );
    expect(response.status).toBe(400);
  });
  it("returns 404 for a trace absent from the selected source", async () => {
    expect(
      (await fetch(`${apiURL}/api/otel/trace/missing?source=records`)).status,
    ).toBe(404);
  });
  it.each(["/otel", `/otel/${traceID}`])(
    "serves the trace UI deep link %s",
    async (path) => {
      expect((await fetch(apiURL + path)).status).toBe(200);
    },
  );
});
