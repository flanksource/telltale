import { createSign, generateKeyPairSync, type KeyObject } from "node:crypto";
import { readFileSync } from "node:fs";
import { Miniflare, Response, type Request } from "miniflare";
import { afterAll, beforeAll, beforeEach, describe, expect, it } from "vitest";

// The built gateway in Cloudflare's own runtime. Only the network outside the Worker is a stand-in, so the real
// fetch, R2 and Secrets Store are used the way they insist on.

const at = (path: string) => new URL(path, import.meta.url);
const audience = "https://gateway.example.com";
const github = "https://token.actions.githubusercontent.com";
const account = "0123456789abcdef0123456789abcdef";
const accounts = `/client/v4/accounts/${account}`;
const { publicKey, privateKey } = generateKeyPairSync("rsa", { modulusLength: 2048 });

let miniflare: Miniflare;
let sent: { url: string; authorization: string | null; body: string }[];

const example = readFileSync(at("../../pkg/proxy/cedar/testdata/policy.cedar"), "utf8");
const database = "8dd73741-d5a8-491d-b9ab-7dd272b89cb8";

async function start(policy: string): Promise<Miniflare> {
  const started = new Miniflare({
    modules: [
      { type: "ESModule", path: "gateway.js", contents: readFileSync(at("../dist/gateway.js"), "utf8") },
      { type: "CompiledWasm", path: "gateway.wasm", contents: readFileSync(at("../dist/gateway.wasm")) },
      { type: "Text", path: "policy.cedar", contents: policy },
    ],
    compatibilityDate: "2026-07-01",
    bindings: { ACCOUNT_ID: account, AUDIENCE: audience, OWNER_ID: "1", BUCKETS: { files: "FILES" } },
    r2Buckets: { FILES: "files" },
    ratelimits: { RATE_LIMIT: { namespace_id: "1", simple: { limit: 40, period: 10 } } },
    secretsStoreSecrets: { CLOUDFLARE_TOKEN: { store_id: "store", secret_name: "token" } },
    outboundService: async (request: Request) => {
      if (request.url === `${github}/.well-known/jwks`) return Response.json({ keys: [{ ...publicKey.export({ format: "jwk" }), kid: "k" }] });
      sent.push({ url: request.url, authorization: request.headers.get("authorization"), body: await request.text() });
      if (request.url.endsWith(`/d1/database/${database}`)) return Response.json({ success: true, result: { uuid: database, name: "shop" } });
      return Response.json({ success: true });
    },
  });
  await (await started.getSecretsStoreSecretAPI("CLOUDFLARE_TOKEN"))().create("the-real-token");
  return started;
}

beforeAll(async () => {
  miniflare = await start(example);
});

beforeEach(() => {
  sent = [];
});

afterAll(() => miniflare.dispose());

function sign(changes: Record<string, string> = {}, key: KeyObject = privateKey): string {
  const part = (value: object) => Buffer.from(JSON.stringify(value)).toString("base64url");
  const claims = {
    iss: github, aud: audience, exp: Math.floor(Date.now() / 1000) + 300, sub: "repo:acme/app:environment:production",
    repository_owner_id: "1", repository_id: "10", ref: "refs/heads/main", environment: "production", event_name: "push",
    workflow_ref: "acme/app/.github/workflows/deploy.yml@refs/heads/main", ...changes,
  };
  const text = `${part({ alg: "RS256", kid: "k" })}.${part(claims)}`;
  return `${text}.${createSign("RSA-SHA256").update(text).sign(key).toString("base64url")}`;
}

let address = 0;
beforeEach(() => {
  address++;
});

const call = async (path: string, { headers, ...init }: { method?: string; body?: string | Buffer; headers?: Record<string, string> } = {}, token = sign()) =>
  fetch(new URL(path, await miniflare.ready), { ...init, headers: { authorization: `Bearer ${token}`, "cf-connecting-ip": `192.0.2.${address}`, ...headers } } as RequestInit);

describe("the gateway in Cloudflare's runtime", () => {
  it("is healthy", async () => {
    expect(await (await call("/health")).json()).toEqual({ ok: true });
  });

  it("checks a token with GitHub's keys, and sends an allowed request on with the real one", async () => {
    const path = `${accounts}/d1/database/8dd73741-d5a8-491d-b9ab-7dd272b89cb8/query`;
    const response = await call(path, { method: "POST", body: '{"sql":"SELECT 1"}' });
    expect([response.status, await response.json()]).toEqual([200, { success: true }]);
    expect(sent).toEqual([{ url: `https://api.cloudflare.com${path}`, authorization: "Bearer the-real-token", body: '{"sql":"SELECT 1"}' }]);
  });

  it("refuses a forged token", async () => {
    const response = await call(`${accounts}/workers/services/app`, {}, sign({}, generateKeyPairSync("rsa", { modulusLength: 2048 }).privateKey));
    expect(response.status).toBe(401);
    expect(await response.text()).toContain("the token was not accepted");
    expect(sent).toEqual([]);
  });

  it("passes a whole version on", async () => {
    const form = new FormData();
    form.set("metadata", JSON.stringify({ main_module: "index.js", bindings: [] }));
    form.set("index.js", new Blob(["x".repeat(3_000_000)], { type: "application/javascript+module" }), "index.js");
    const encoded = new globalThis.Response(form);
    const response = await call(`${accounts}/workers/scripts/app/versions?bindings_inherit=strict`, {
      method: "POST", body: Buffer.from(await encoded.arrayBuffer()), headers: { "content-type": encoded.headers.get("content-type")! },
    });
    expect(response.status).toBe(200);
    expect(sent[0].body.match(/x{1000,}/)?.[0]).toHaveLength(3_000_000);
  });

  it("stores a file, even an empty one, with what describes it", async () => {
    const bucket = (await miniflare.getR2Bucket("FILES")) as unknown as { head(key: string): Promise<unknown> };
    for (const size of [5_000_000, 0]) {
      const response = await call(`${accounts}/r2/buckets/files/objects/releases/a.gz`, {
        method: "PUT", body: Buffer.alloc(size, 97), headers: { "content-encoding": "gzip", "cache-control": "public, max-age=60", expires: "Wed, 21 Oct 2026 07:28:00 GMT" },
      });
      expect([response.status, await response.json()]).toMatchObject([200, { success: true }]);
      expect(await bucket.head("releases/a.gz")).toMatchObject({
        size, httpMetadata: { contentEncoding: "gzip", cacheControl: "public, max-age=60", cacheExpiry: new Date("2026-10-21T07:28:00Z") },
      });
    }
  });

  it("refuses an address that asks too often, and only that one", async () => {
    // The count can start over once in between, when 10 seconds end.
    const statuses = [];
    for (let i = 0; i < 81; i++) statuses.push((await call("/health")).status);
    expect(new Set(statuses.slice(0, 40))).toEqual(new Set([200]));
    expect(statuses).toContain(429);
    expect((await call("/health", { headers: { "cf-connecting-ip": "198.51.100.1" } })).status).toBe(200);
  });

  it("answers requests side by side", async () => {
    const responses = await Promise.all(Array.from({ length: 12 }, () => call(`${accounts}/workers/services/app`)));
    expect(responses.map(({ status }) => status)).toEqual(Array.from({ length: 12 }, () => 200));
  });
});

describe("a policy that goes by a database's name", () => {
  let first: Miniflare;
  beforeAll(async () => {
    first = miniflare;
    miniflare = await start('@id("shop") permit (principal, action in Action::"d1:write", resource in D1DatabaseName::"shop") when { context.repository_id == "10" };');
  });
  afterAll(async () => {
    await miniflare.dispose();
    miniflare = first;
  });

  it("lets a job create that database, and no other", async () => {
    const create = (name: string) => call(`${accounts}/d1/database`, { method: "POST", body: JSON.stringify({ name }) });
    expect((await create("shop")).status).toBe(200);
    expect((await create("other")).status).toBe(403);
    expect(sent.map(({ url, body }) => [url, body])).toEqual([[`https://api.cloudflare.com${accounts}/d1/database`, '{"name":"shop"}']]);
  });

  it("asks Cloudflare what a database is called", async () => {
    const path = `${accounts}/d1/database/${database}`;
    expect((await call(`${path}/query`, { method: "POST", body: '{"sql":"SELECT 1"}' })).status).toBe(200);
    expect(sent).toEqual([
      { url: `https://api.cloudflare.com${path}`, authorization: "Bearer the-real-token", body: "" },
      { url: `https://api.cloudflare.com${path}/query`, authorization: "Bearer the-real-token", body: '{"sql":"SELECT 1"}' },
    ]);
  });
});
