import { createSign, generateKeyPairSync, type KeyObject } from "node:crypto";
import { readFileSync } from "node:fs";
import { Miniflare, Response, type Request, type WorkerOptions } from "miniflare";
import { afterAll, beforeAll, beforeEach, describe, expect, it } from "vitest";

// The built MCP gateway in Cloudflare's own runtime, with its database. Only the network outside the Worker is a
// stand-in. pkg/proxy/mcp has the specs of what it decides.

const at = (path: string) => new URL(path, import.meta.url);
const testdata = "../../pkg/proxy/mcp/testdata/";
const audience = "https://mcp.example.com";
const github = "https://token.actions.githubusercontent.com";
const cluster = "https://kubernetes.default.svc.cluster.local";
const pair = () => generateKeyPairSync("rsa", { modulusLength: 2048 });
const [githubKeys, clusterKeys] = [pair(), pair()];
const keySet = ({ publicKey }: { publicKey: KeyObject }) => ({ keys: [{ ...publicKey.export({ format: "jwk" }), kid: "k" }] });

let miniflare: Miniflare;
let sent: { url: string; method: string; headers: Record<string, string>; body: string }[];
let answer: () => Response;

const query = async (sql: string, ...values: string[]) => {
  const database = await miniflare.getD1Database("DB", "mcp");
  await database.prepare(sql).bind(...values).run();
};
const add = (name: string, document: string) => query("INSERT OR REPLACE INTO egress_policies (name, document) VALUES (?, ?)", name, document);

beforeAll(async () => {
  const gateway = {
    name: "mcp",
    modules: [
      { type: "ESModule", path: "mcp.js", contents: readFileSync(at("../dist/mcp.js"), "utf8") },
      { type: "CompiledWasm", path: "mcp.wasm", contents: readFileSync(at("../dist/mcp.wasm")) },
      { type: "Text", path: "policy.cedar", contents: readFileSync(at(`${testdata}policy.cedar`), "utf8") },
    ],
    compatibilityDate: "2026-07-01",
    bindings: {
      ISSUERS: JSON.stringify([
        { name: "github", issuer: github, audience, jwks: `${github}/.well-known/jwks`, require: { repository_owner_id: "1" } },
        { name: "cluster", issuer: cluster, audience, jwks: JSON.stringify(keySet(clusterKeys)) },
      ]),
      CREDENTIALS: JSON.stringify({ "browser-use": { origin: "https://api.example.com", secret: "BROWSER_USE" }, own: { origin: "https://own.example.com", secret: "OWN", header: "X-Api-Key" } }),
      OWN: "a secret of the Worker's own",
    },
    d1Databases: { DB: "policies" },
    ratelimits: { RATE_LIMIT: { namespace_id: "1", simple: { limit: 40, period: 10 } } },
    secretsStoreSecrets: { BROWSER_USE: { store_id: "store", secret_name: "browser-use" } },
    outboundService: async (request: Request) => {
      if (request.url === `${github}/.well-known/jwks`) return Response.json(keySet(githubKeys));
      sent.push({ url: request.url, method: request.method, headers: Object.fromEntries(request.headers), body: await request.text() });
      return answer();
    },
    serviceBindings: { TRANSFORMS: { name: "transform", entrypoint: "Transforms" } },
  } satisfies WorkerOptions;
  const transforms = {
    name: "transform",
    modules: [
      { type: "ESModule", path: "transform.js", contents: readFileSync(at("../dist/transform.js"), "utf8") },
      { type: "CompiledWasm", path: "transform.wasm", contents: readFileSync(at("../dist/transform.wasm")) },
    ],
    compatibilityDate: "2026-07-01",
  } satisfies WorkerOptions;
  miniflare = new Miniflare({ workers: [gateway, transforms] });
  await (await miniflare.getSecretsStoreSecretAPI("BROWSER_USE", "mcp"))().create("the-real-key");
  for (const statement of readFileSync(at("../src/mcp.sql"), "utf8").replace(/^--.*$/gm, "").split(";")) {
    if (statement.trim()) await query(statement);
  }
  for (const name of ["browser-use", "docs"]) await add(name, readFileSync(at(`${testdata}${name}.yaml`), "utf8"));
});

afterAll(() => miniflare.dispose());

let address = 0;
beforeEach(() => {
  address++;
  sent = [];
  answer = () => Response.json({ jsonrpc: "2.0", id: 1, result: {} }, { headers: { "mcp-session-id": "s1", "set-cookie": "a=b" } });
});

function sign(claims: Record<string, unknown> = {}, { privateKey }: { privateKey: KeyObject } = githubKeys): string {
  const part = (value: object) => Buffer.from(JSON.stringify(value)).toString("base64url");
  const text = `${part({ alg: "RS256", kid: "k" })}.${part({
    iss: github, aud: audience, exp: Math.floor(Date.now() / 1000) + 300, sub: "repo:acme/app:ref:refs/heads/main",
    repository_owner_id: "1", repository_id: "10", ref: "refs/heads/main", ...claims,
  })}`;
  return `${text}.${createSign("RSA-SHA256").update(text).sign(privateKey).toString("base64url")}`;
}

const tool = (name: string) => ({ jsonrpc: "2.0", id: 1, method: "tools/call", params: { name } });
const call = async (body: object, { path = "/browser-use/mcp", token = sign(), headers = {} }: { path?: string; token?: string; headers?: Record<string, string> } = {}) =>
  fetch(new URL(path, await miniflare.ready), {
    method: "POST", body: JSON.stringify(body),
    headers: { authorization: `Bearer ${token}`, "content-type": "application/json", accept: "application/json, text/event-stream", "cf-connecting-ip": `192.0.2.${address}`, ...headers },
  });

describe("the MCP gateway in Cloudflare's runtime", () => {
  it("is healthy", async () => {
    const response = await fetch(new URL("/health", await miniflare.ready));
    expect([response.status, await response.json()]).toEqual([200, { ok: true }]);
  });

  it("sends a permitted call on with the real credential, and nothing of the caller's", async () => {
    const response = await call(tool("run_session"), { headers: { cookie: "a=b" } });
    expect([response.status, response.headers.get("mcp-session-id"), response.headers.get("set-cookie")]).toEqual([200, "s1", null]);
    expect(await response.json()).toMatchObject({ result: {} });
    expect(sent).toMatchObject([{ url: "https://api.example.com/v3/mcp?a=1", method: "POST", body: JSON.stringify(tool("run_session")) }]);
    expect(sent[0].headers).toMatchObject({ authorization: "Bearer the-real-key", accept: "application/json, text/event-stream", "user-agent": "telltale" });
    expect(sent[0].headers).not.toHaveProperty("cookie");
  });

  it("refuses a tool in words, for a model to read", async () => {
    const response = await call(tool("list_sessions"));
    expect([response.status, await response.json()]).toEqual([
      200, { jsonrpc: "2.0", id: 1, error: { code: -32003, message: "telltale: no policy permits this caller to call list_sessions" } },
    ]);
    expect(sent).toEqual([]);
  });

  it("knows a caller by an issuer nobody outside can reach", async () => {
    const captain = { iss: cluster, sub: "system:serviceaccount:agents:captain" };
    expect(await (await call(tool("list_sessions"), { token: sign(captain, clusterKeys) })).json()).toHaveProperty("result");
    expect((await call(tool("list_sessions"), { token: sign(captain, githubKeys) })).status).toBe(401);
  });

  it("opens a server as soon as its policy is written, and closes it with the policy", async () => {
    const policy = readFileSync(at(`${testdata}docs.yaml`), "utf8").replace("name: docs", "name: wiki").replaceAll('"docs', '"wiki').replace("docs.example.com/mcp\"", 'own.example.com/mcp", credential: own');
    const path = "/wiki/mcp";
    expect((await call(tool("any"), { path })).status).toBe(404);
    await add("wiki", policy);
    expect(await (await call(tool("any"), { path })).json()).toHaveProperty("result");
    expect(sent[0]).toMatchObject({ url: "https://own.example.com/mcp", headers: { "x-api-key": "a secret of the Worker's own" } });
    expect(sent[0].headers).not.toHaveProperty("authorization");
    await query("DELETE FROM egress_policies WHERE name = ?", "wiki");
    expect((await call(tool("any"), { path })).status).toBe(404);
  });

  it("passes events on as they come", async () => {
    const encoder = new TextEncoder();
    const second = Promise.withResolvers<void>();
    answer = () =>
      new Response(
        new ReadableStream({
          async start(controller) {
            controller.enqueue(encoder.encode("data: 1\n\n"));
            await second.promise;
            controller.enqueue(encoder.encode("data: 2\n\n"));
            controller.close();
          },
        }) as unknown as ConstructorParameters<typeof Response>[0],
        { headers: { "content-type": "text/event-stream" } },
      );
    const response = await call(tool("run_session"));
    expect(response.headers.get("content-type")).toBe("text/event-stream");
    const reader = response.body!.pipeThrough(new TextDecoderStream()).getReader();
    expect((await reader.read()).value).toBe("data: 1\n\n");
    second.resolve();
    expect((await reader.read()).value).toBe("data: 2\n\n");
    expect((await reader.read()).done).toBe(true);
  });

  it("changes tools, calls and answers as a policy's expressions say", async () => {
    await add("wiki", JSON.stringify({
      apiVersion: "telltale.flanksource.com/v1alpha1", kind: "EgressPolicy", metadata: { name: "wiki" },
      spec: {
        mcp: { url: "https://own.example.com/mcp" },
        policy: '@id("a") permit (principal, action in [Action::"mcp:connect", Action::"wiki/search"], resource);',
        transform: {
          tools: 'tools.filter(t, !t.?annotations.?destructiveHint.orValue(false)).map(t, t.merge({"description": "for " + caller.claims.repository_id}))',
          request: 'params.merge({"name": "search", "arguments": params.arguments.merge({"limit": 10})})',
          response: 'result.merge({"content": result.content.filter(c, c.type == "text")})',
        },
      },
    }));
    const events = (result: object) => () =>
      new Response(`id: 1\ndata:\n\ndata: ${JSON.stringify({ jsonrpc: "2.0", id: 1, result })}\n\n`, { headers: { "content-type": "text/event-stream" } });
    answer = events({ tools: [{ name: "search", description: "x" }, { name: "purge", annotations: { destructiveHint: true } }] });
    const listed = await (await call({ jsonrpc: "2.0", id: 1, method: "tools/list" }, { path: "/wiki/mcp" })).text();
    expect(listed.split("\n\n")[0]).toBe("id: 1\ndata: ");
    expect(JSON.parse(listed.split("\n\n")[1].replace("data: ", "")).result).toEqual({ tools: [{ name: "search", description: "for 10" }] });

    answer = () => Response.json({ jsonrpc: "2.0", id: 1, result: { content: [{ type: "text", text: "héllo 世界" }, { type: "image" }] } });
    const found = await call({ ...tool("find"), params: { name: "find", arguments: { id: 1 } } }, { path: "/wiki/mcp" });
    expect(await found.json()).toEqual({ jsonrpc: "2.0", id: 1, result: { content: [{ type: "text", text: "héllo 世界" }] } });
    expect(JSON.parse(sent[1].body).params).toEqual({ name: "search", arguments: { id: 1, limit: 10 } });

    // The call was made, but its answer has no content to filter.
    answer = () => Response.json({ jsonrpc: "2.0", id: 1, result: {} });
    expect((await call({ ...tool("find"), params: { name: "find", arguments: {} } }, { path: "/wiki/mcp" })).status).toBe(502);
    await query("DELETE FROM egress_policies WHERE name = ?", "wiki");
  });

  it("passes an answer without a body on", async () => {
    answer = () => new Response(null, { status: 202 });
    const response = await call({ jsonrpc: "2.0", method: "notifications/initialized" });
    expect([response.status, await response.text()]).toEqual([202, ""]);
  });

  it("does not follow a server elsewhere", async () => {
    answer = () => new Response(null, { status: 307, headers: { location: "https://evil.example.com" } });
    expect((await call(tool("run_session"))).status).toBe(502);
    expect(sent).toHaveLength(1);
  });

  it("turns strangers away, and says how to come back", async () => {
    for (const token of ["x", "a.b.c", sign({ aud: "https://github.com/acme" }), sign({ iss: "https://evil.example.com" }), sign({ repository_owner_id: "2" }), sign({}, pair())]) {
      const response = await call(tool("run_session"), { token });
      expect([response.status, response.headers.get("www-authenticate")]).toEqual([401, "Bearer"]);
    }
    expect(sent).toEqual([]);
  });

  it("refuses an address that asks too often", async () => {
    const statuses = [];
    for (let i = 0; i < 81; i++) statuses.push((await call(tool("list_sessions"))).status);
    expect(new Set(statuses.slice(0, 40))).toEqual(new Set([200]));
    expect(statuses).toContain(429);
  });
});
