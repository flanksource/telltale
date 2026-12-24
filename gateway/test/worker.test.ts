import { createSign, generateKeyPairSync, type KeyObject } from "node:crypto";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
// @ts-expect-error a module without types
import gateway from "../src/worker.mjs";

// pkg/proxy/gateway has the specs of what the gateway decides. These are for what only a Worker does.
const account = "0123456789abcdef0123456789abcdef";
const accounts = `https://gateway.example.com/client/v4/accounts/${account}`;
const { publicKey, privateKey } = generateKeyPairSync("rsa", { modulusLength: 2048 });
const keys = { keys: [{ ...publicKey.export({ format: "jwk" }), kid: "k", use: "sig" }] };

function sign(changes: Record<string, string> = {}, key: KeyObject = privateKey): string {
  const encode = (value: object) => Buffer.from(JSON.stringify(value)).toString("base64url");
  const text = `${encode({ alg: "RS256", kid: "k" })}.${encode({
    iss: "https://token.actions.githubusercontent.com",
    aud: "https://gateway.example.com",
    exp: Math.floor(Date.now() / 1000) + 300,
    sub: "repo:acme/app:environment:production",
    repository_owner_id: "1",
    repository_id: "10",
    ref: "refs/heads/main",
    environment: "production",
    event_name: "workflow_dispatch",
    workflow_ref: "acme/app/.github/workflows/deploy.yml@refs/heads/main",
    ...changes,
  })}`;
  return `${text}.${createSign("RSA-SHA256").update(text).sign(key).toString("base64url")}`;
}

// A Worker's Request streams a body without being told to.
class WorkerRequest extends Request {
  constructor(input: RequestInfo | URL, init?: RequestInit) {
    super(input, init?.body ? ({ ...init, duplex: "half" } as RequestInit) : init);
  }
}

let sent: { url: string; authorization: string | null; body: string }[];
let stored: { key: string; text: string; options: unknown }[];
let lasting: Promise<unknown>[];

const env = () => ({
  ACCOUNT_ID: account,
  AUDIENCE: "https://gateway.example.com",
  OWNER_ID: "1",
  CLOUDFLARE_TOKEN: { get: async () => "the-real-token" },
  BUCKETS: { files: "FILES" },
  FILES: {
    put: async (key: string, body: ReadableStream, options: unknown) => {
      stored.push({ key, text: await new Response(body).text(), options });
    },
  },
});

const call = (path: string, init: RequestInit & { token?: string } = {}, bindings: object = env()): Promise<Response> => {
  const headers = { ...(init.token && { authorization: `Bearer ${init.token}` }), ...(init.headers as Record<string, string>) };
  const request = new WorkerRequest(path, { ...init, headers });
  return gateway.fetch(request, bindings, { waitUntil: (work: Promise<unknown>) => lasting.push(work) });
};

beforeEach(() => {
  [sent, stored, lasting] = [[], [], []];
  vi.spyOn(console, "log").mockImplementation(() => {});
  vi.stubGlobal("Request", WorkerRequest);
  vi.stubGlobal("fetch", async (input: Request | string, init?: RequestInit) => {
    if (input === "https://token.actions.githubusercontent.com/.well-known/jwks") return Response.json(keys);
    const request = new Request(input, init);
    sent.push({ url: request.url, authorization: request.headers.get("authorization"), body: await request.text() });
    return Response.json({ success: true, result: {} }, { status: 201 });
  });
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("the Worker", () => {
  it("sends an allowed request on with the real token", async () => {
    const response = await call(`${accounts}/d1/database/8dd73741-d5a8-491d-b9ab-7dd272b89cb8/query`, { method: "POST", body: '{"sql":"SELECT 1"}', token: sign() });
    expect([response.status, await response.json()]).toEqual([201, { success: true, result: {} }]);
    expect(sent).toEqual([
      { url: `https://api.cloudflare.com/client/v4/accounts/${account}/d1/database/8dd73741-d5a8-491d-b9ab-7dd272b89cb8/query`, authorization: "Bearer the-real-token", body: '{"sql":"SELECT 1"}' },
    ]);
  });

  it("stays until Cloudflare has answered, even if nobody waits for it", async () => {
    const slow = Promise.withResolvers<Response>();
    vi.stubGlobal("fetch", async (input: unknown) => (typeof input === "string" ? Response.json(keys) : slow.promise));
    void call(`${accounts}/workers/services/app`, { token: sign() });
    const done = vi.fn();
    await vi.waitFor(() => expect(lasting).toHaveLength(1));
    void lasting[0].then(done);
    await new Promise((resolve) => setTimeout(resolve, 200));
    expect(done).not.toHaveBeenCalled();
    slow.resolve(Response.json({}));
    await vi.waitFor(() => expect(done).toHaveBeenCalled());
    expect(vi.mocked(console.log).mock.calls.map(([line]) => JSON.parse(line).event)).toEqual(["decision", "result"]);
  });

  it("does not wait for ever on an address Go cannot read", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    expect((await call("https://gateway.example.com/%zz", { token: sign() })).status).toBe(500);
    await Promise.all(lasting);
    expect(console.error).toHaveBeenCalled();
  });

  it("answers when the program crashes, and leaves the requests beside it alone", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    const broken = { ...env(), CLOUDFLARE_TOKEN: { get: "not a function" } };
    const app = `${accounts}/workers/services/app`;
    const [response, ...beside] = await Promise.all([call(app, { token: sign() }, broken), call(app, { token: sign() }), call(app, { token: sign() })]);
    expect([response.status, ...beside.map(({ status }) => status)]).toEqual([500, 201, 201]);
    expect(await response.text()).toContain("it crashed");
    await Promise.all(lasting);
  });

  it("ends after an answer without a body", async () => {
    vi.stubGlobal("fetch", async (input: unknown) => (typeof input === "string" ? Response.json(keys) : new Response(null, { status: 204 })));
    expect((await call(`${accounts}/workers/services/app`, { token: sign() })).status).toBe(204);
    await Promise.all(lasting);
  });

  it("gives a bucket the request's own stream, with what describes it", async () => {
    const response = await call(`${accounts}/r2/buckets/files/objects/releases/a.gz`, {
      method: "PUT",
      body: "hello",
      token: sign(),
      headers: { "content-length": "5", "content-type": "text/plain", "content-encoding": "gzip", "cache-control": "public, max-age=60", expires: "Wed, 21 Oct 2026 07:28:00 GMT" },
    });
    expect(await response.text()).toContain('"success":true');
    expect(stored).toEqual([
      { key: "releases/a.gz", text: "hello", options: { httpMetadata: { contentType: "text/plain", contentEncoding: "gzip", cacheControl: "public, max-age=60", cacheExpiry: new Date("2026-10-21T07:28:00Z") } } },
    ]);
    expect(sent).toEqual([]);
  });

  it("stores an empty file", async () => {
    const response = await call(`${accounts}/r2/buckets/files/objects/releases/empty`, { method: "PUT", token: sign(), headers: { "content-length": "0" } });
    expect(response.status).toBe(200);
    expect(stored).toMatchObject([{ key: "releases/empty", text: "" }]);
  });

  it("starts no program for a token that says it is not for it", async () => {
    const instantiate = vi.spyOn(WebAssembly, "instantiate");
    for (const token of [undefined, "x", "a.b.c", sign({ repository_owner_id: "2" }), sign({ aud: "https://github.com/acme" }), sign({ iss: "https://evil.example.com" })]) {
      expect((await call(`${accounts}/workers/services/app`, { token })).status).toBe(401);
    }
    expect(instantiate).not.toHaveBeenCalled();
  });

  it("starts no program for an address that asks too often", async () => {
    const instantiate = vi.spyOn(WebAssembly, "instantiate");
    const limit = vi.fn(async () => ({ success: false }));
    const limited = { ...env(), RATE_LIMIT: { limit } };
    const headers = { "cf-connecting-ip": "192.0.2.1" };
    for (const path of ["https://gateway.example.com/health", `${accounts}/workers/services/app`]) {
      const response = await call(path, { token: sign(), headers }, limited);
      expect([response.status, response.headers.get("retry-after")]).toEqual([429, "10"]);
    }
    expect(limit).toHaveBeenCalledWith({ key: "192.0.2.1" });
    expect(instantiate).not.toHaveBeenCalled();

    limit.mockClear();
    expect((await call(`${accounts}/workers/services/app`, { token: "x", headers }, limited)).status).toBe(401);
    expect((await call(`${accounts}/workers/assets/upload?base64=true`, { method: "POST", body: "files", token: "a.b.c", headers }, limited)).status).toBe(201);
    expect(limit).not.toHaveBeenCalled();
  });

  it("does not believe a token that only says it is for it", async () => {
    const other = generateKeyPairSync("rsa", { modulusLength: 2048 }).privateKey;
    const response = await call(`${accounts}/workers/services/app`, { token: sign({}, other) });
    expect(response.status).toBe(401);
    expect(await response.text()).toContain("the token was not accepted");
    expect(sent).toEqual([]);
  });

  it("passes static files on with the uploader's own token, never the real one", async () => {
    const path = `${accounts}/workers/assets/upload`;
    for (const target of [`${path}?base64=true`, `${path}/${account}`]) {
      expect((await call(target, { method: "POST", body: "files", token: "a.b.c" })).status).toBe(201);
      expect(sent.pop()).toEqual({ url: target.replace("gateway.example.com", "api.cloudflare.com"), authorization: "Bearer a.b.c", body: "files" });
    }
    for (const target of [`${path}?base64=true&x=1`, `${path}${account}`, `${path}/../../tokens`, path]) {
      expect((await call(target, { method: "POST", body: "files", token: "a.b.c" })).status).toBe(401);
    }
    expect(sent).toEqual([]);
  });

  it("does not read a stranger's body", async () => {
    const pull = vi.fn((controller: ReadableStreamDefaultController) => controller.enqueue(new Uint8Array(65536)));
    const body = new ReadableStream({ pull }, { highWaterMark: 0 });
    const response = await call(`${accounts}/d1/database/x/query`, { method: "POST", body, token: sign({ repository_owner_id: "2" }) });
    expect(response.status).toBe(401);
    expect(pull).not.toHaveBeenCalled();
  });

  it("serves requests side by side", async () => {
    const statuses = await Promise.all(
      ["app", "other", "app", "app"].map(async (name) => (await call(`${accounts}/workers/services/${name}`, { token: sign() })).status),
    );
    expect(statuses).toEqual([201, 403, 201, 201]);
  });

  it("is healthy only when it has everything", async () => {
    expect((await call("https://gateway.example.com/health")).status).toBe(200);
    for (const missing of [{ OWNER_ID: undefined }, { CLOUDFLARE_TOKEN: undefined }, { FILES: undefined }]) {
      expect((await call("https://gateway.example.com/health", {}, { ...env(), ...missing })).status).toBe(500);
    }
    expect(sent).toEqual([]);
  });
});
