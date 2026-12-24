import { createSign, generateKeyPairSync } from "node:crypto";
import { readFileSync } from "node:fs";
import { Miniflare, Response, type Request } from "miniflare";
import { afterEach, describe, expect, it } from "vitest";

// The built Cloudflare gateway with a transform, which the Worker with gomplate evaluates, in Cloudflare's own runtime.

const at = (path: string) => new URL(path, import.meta.url);
const audience = "https://gateway.example.com";
const github = "https://token.actions.githubusercontent.com";
const accounts = "/client/v4/accounts/0123456789abcdef0123456789abcdef";
const database = `${accounts}/d1/database/8dd73741-d5a8-491d-b9ab-7dd272b89cb8/query`;
const { publicKey, privateKey } = generateKeyPairSync("rsa", { modulusLength: 2048 });

let miniflare: Miniflare;
let sent: { url: string; authorization: string | null; body: string }[];
afterEach(() => miniflare.dispose());

function start(transform: unknown) {
  sent = [];
  miniflare = new Miniflare({
    workers: [
      {
        name: "gateway",
        modules: [
          { type: "ESModule", path: "gateway.js", contents: readFileSync(at("../dist/gateway.js"), "utf8") },
          { type: "CompiledWasm", path: "gateway.wasm", contents: readFileSync(at("../dist/gateway.wasm")) },
          { type: "Text", path: "policy.cedar", contents: readFileSync(at("../../pkg/proxy/cedar/testdata/policy.cedar"), "utf8") },
        ],
        compatibilityDate: "2026-07-01",
        bindings: {
          ACCOUNT_ID: accounts.split("/").at(-1)!, AUDIENCE: audience, OWNER_ID: "1", CLOUDFLARE_TOKEN: "the-real-token",
          BUCKETS: { files: "FILES" }, TRANSFORM: transform as string,
        },
        r2Buckets: { FILES: "files" },
        serviceBindings: { TRANSFORMS: { name: "transform", entrypoint: "Transforms" } },
        outboundService: async (request: Request) => {
          if (request.url === `${github}/.well-known/jwks`) return Response.json({ keys: [{ ...publicKey.export({ format: "jwk" }), kid: "k" }] });
          sent.push({ url: request.url, authorization: request.headers.get("authorization"), body: await request.text() });
          return Response.json({ success: true, result: [{ email: "a@example.com", id: 1 }] });
        },
      },
      {
        name: "transform",
        modules: [
          { type: "ESModule", path: "transform.js", contents: readFileSync(at("../dist/transform.js"), "utf8") },
          { type: "CompiledWasm", path: "transform.wasm", contents: readFileSync(at("../dist/transform.wasm")) },
        ],
        compatibilityDate: "2026-07-01",
      },
    ],
  });
}

const call = (path: string, init: { method?: string; body?: string; type?: string } = {}) => {
  const part = (value: object) => Buffer.from(JSON.stringify(value)).toString("base64url");
  const text = `${part({ alg: "RS256", kid: "k" })}.${part({
    iss: github, aud: audience, exp: Math.floor(Date.now() / 1000) + 300, sub: "repo:acme/app:environment:production",
    repository_owner_id: "1", repository_id: "10", ref: "refs/heads/main", environment: "production", event_name: "push",
    workflow_ref: "acme/app/.github/workflows/deploy.yml@refs/heads/main",
  })}`;
  const token = `${text}.${createSign("RSA-SHA256").update(text).sign(privateKey).toString("base64url")}`;
  return miniflare.dispatchFetch(`${audience}${path}`, {
    method: init.method ?? "GET", body: init.body, headers: { authorization: `Bearer ${token}`, "content-type": init.type ?? "application/json", ...(init.body && { "content-length": `${init.body.length}` }) },
  });
};

describe("a transform of the Cloudflare gateway", () => {
  it("changes requests and responses, without ever seeing a token", async () => {
    start({
      request: `request.toJSON().contains("eyJ") ? test.Fail(["seen"]) : request.merge({"body": request.body.merge({"sql": request.body.sql + " LIMIT 5"})})`,
      response: `response.merge({"body": response.body.merge({"result": response.body.result.map(r, r.omit(["email"]))})})`,
    });
    const response = await call(database, { method: "POST", body: '{"sql":"SELECT 1"}' });
    expect([response.status, await response.json()]).toEqual([200, { success: true, result: [{ id: 1 }] }]);
    expect(sent).toEqual([{ url: `https://api.cloudflare.com${database}`, authorization: "Bearer the-real-token", body: '{"sql":"SELECT 1 LIMIT 5"}' }]);
    expect((await call("/health")).status).toBe(200);
  });

  it("stores a file, whether or not an expression could read it", async () => {
    start(JSON.stringify({ request: `has(request.body) ? request.merge({"body": request.body.replace("a", "b")}) : request` }));
    type Files = { get(key: string): Promise<{ text(): Promise<string> } | null> };
    const files = (await miniflare.getR2Bucket("FILES", "gateway")) as unknown as Files;
    for (const [type, body, stored] of [["text/plain", "aaa", "bbb"], ["application/octet-stream", "aaa", "aaa"]] as const) {
      const response = await call(`${accounts}/r2/buckets/files/objects/releases/v1/a.txt`, { method: "PUT", body, type });
      expect(response.status, await response.text()).toBe(200);
      expect(await (await files.get("releases/v1/a.txt"))?.text()).toBe(stored);
    }
  });

  it("lets nothing pass when it fails, and says so before that at /health", async () => {
    start({ request: "request.merge({" });
    expect((await call(database, { method: "POST", body: '{"sql":"SELECT 1"}' })).status).toBe(403);
    expect(sent).toEqual([]);
    expect((await call("/health")).status).toBe(500);
  });
});
