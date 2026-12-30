import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { once } from "node:events";
import { request } from "node:http";
import { afterAll, beforeAll, describe, expect, it } from "vitest";

let server: ChildProcessWithoutNullStreams;
let apiURL: string;

beforeAll(async () => {
  server = spawn(".bin/telltale", ["serve", "--port", "0"]);
  apiURL = await new Promise<string>((resolve, reject) => {
    let output = "";
    server.stdout.on("data", (chunk: Buffer) => {
      output += chunk.toString();
      const match = /Telltale API: (http:\/\/\S+)/.exec(output);
      if (match) resolve(match[1]);
    });
    server.once("error", reject);
    server.stderr.on("data", (chunk: Buffer) => { output += chunk.toString(); });
    server.once("exit", (code) => reject(new Error(`Server exited (${code}): ${output}`)));
  });
});

afterAll(async () => {
  if (server?.exitCode === null) {
    const stopped = once(server, "exit");
    server.kill("SIGTERM");
    expect(await stopped).toEqual([0, null]);
  }
});

describe("standalone API and embedded UI", () => {
  it("reports backend health", async () => {
    const response = await fetch(`${apiURL}/health`);
    expect(response.status).toBe(200);
    expect(await response.json()).toMatchObject({ status: "healthy", version: expect.any(String) });
  });

  // fetch sets Host itself, so ask as a page whose name points at this computer would.
  it("starts no run for a site that points its name at this computer", async () => {
    const post = (host: string) => new Promise<number | undefined>((resolve, reject) => {
      const call = request(`${apiURL}/api/traces`, { method: "POST", headers: { Host: host, Origin: `http://${host}`, "Content-Type": "application/json" } },
        (response) => { response.resume(); resolve(response.statusCode); });
      call.once("error", reject);
      call.end("{}");
    });
    const { host, port } = new URL(apiURL);
    expect(await post(`attacker.example:${port}`)).toBe(403);
    expect(await post(host)).toBe(400);
  });

  it("exposes the generated OpenAPI contract", async () => {
    const response = await fetch(`${apiURL}/api/openapi.json`);
    expect(response.status).toBe(200);
    expect(await response.json()).toMatchObject({ info: { title: "Telltale" }, openapi: expect.stringMatching(/^3\./) });
  });

  it("includes explain in the generated command catalog", async () => {
    const response = await fetch(`${apiURL}/api/openapi.json`);
    expect(response.status).toBe(200);
    const spec = await response.json() as { paths: Record<string, unknown> };
    expect(Object.keys(spec.paths).some((path) => path.startsWith('/api/v1/explain'))).toBe(true);
  });

  it("derives run arguments and checkpoint choices from kind schemas", async () => {
    const response = await fetch(`${apiURL}/api/openapi.json`);
    expect(response.status).toBe(200);
    const spec = await response.json() as { paths: Record<string, { post?: { requestBody?: { content: Record<string, { schema: { properties: Record<string, unknown> } }> } } }> };
    const http = spec.paths["/api/v1/run/http"].post?.requestBody?.content["application/json"].schema.properties;
    expect(http).toMatchObject({
      mode: { type: "string", enum: ["connect", "mitm"], default: "connect" },
      seam: { type: "string", enum: ["self", "agent", "proxy", "overlay"], default: "self" },
      hosts: { type: "array", items: { type: "string" } },
      pid: { type: "integer" },
    });
    expect(http).not.toHaveProperty("format");
    const checkpoint = spec.paths["/api/v1/run/goprof"].post?.requestBody?.content["application/json"].schema.properties;
    expect(checkpoint).toMatchObject({
      profile: { type: "string", enum: ["cpu", "heap", "allocs", "mutex", "block", "goroutine"], default: "heap" },
      source: { type: "string", enum: ["pprof", "gops", "file"], default: "gops" },
      seconds: { type: "integer" },
    });
  });

  it("serves deep links with revalidated HTML", async () => {
    const response = await fetch(`${apiURL}/settings`);
    expect(response.status).toBe(200);
    expect(response.headers.get("cache-control")).toBe("no-cache");
    expect(await response.text()).toContain("<title>Telltale</title>");
  });

  it.each(["/api/missing", "/assets/missing.js"])("returns 404 for %s", async (path) => {
    const response = await fetch(`${apiURL}${path}`);
    expect(response.status).toBe(404);
    expect(response.headers.get("content-type")).not.toContain("text/html");
  });
});
