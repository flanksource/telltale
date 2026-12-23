import { readFileSync } from "node:fs";
import { createLocalJWKSet, exportJWK, generateKeyPair, SignJWT } from "jose";
import { beforeAll, beforeEach, describe, expect, it } from "vitest";
import { type ApiRequest, type Core, loadCore } from "../src/core";
import { createGateway, GITHUB_ISSUER, type GatewayOptions } from "../src/gateway";

const fixture = (path: string) => new URL(`../../pkg/proxy/cedar/testdata/${path}`, import.meta.url);
const account = "0123456789abcdef0123456789abcdef";
const accounts = `/client/v4/accounts/${account}`;
const database = "8dd73741-d5a8-491d-b9ab-7dd272b89cb8";
const audience = "https://gateway.example.com";
const job = {
  sub: "repo:acme/app:environment:production",
  repository: "acme/app",
  repository_owner_id: "1",
  repository_id: "10",
  ref: "refs/heads/main",
  environment: "production",
  event_name: "workflow_dispatch",
  workflow_ref: "acme/app/.github/workflows/deploy.yml@refs/heads/main",
};

let core: Core;
let keys: ReturnType<typeof createLocalJWKSet>;
let sign: (claims?: Record<string, unknown>, options?: SignOptions) => Promise<string>;
let otherKey: CryptoKey;
let sent: Request[];
let log: Record<string, unknown>[];
let stored: Record<string, unknown>[];

interface SignOptions {
  issuer?: string;
  audience?: string;
  expires?: string | number;
  key?: CryptoKey;
}

beforeAll(async () => {
  core = loadCore(
    await WebAssembly.compile(readFileSync(new URL("../dist/core.wasm", import.meta.url))),
    readFileSync(fixture("policy.cedar"), "utf8"),
  );
  const { publicKey, privateKey } = await generateKeyPair("RS256");
  otherKey = (await generateKeyPair("RS256")).privateKey;
  keys = createLocalJWKSet({ keys: [{ ...(await exportJWK(publicKey)), kid: "k", alg: "RS256" }] });
  sign = (claims = {}, options = {}) =>
    new SignJWT({ ...job, ...claims })
      .setProtectedHeader({ alg: "RS256", kid: "k" })
      .setIssuer(options.issuer ?? GITHUB_ISSUER)
      .setAudience(options.audience ?? audience)
      .setIssuedAt()
      .setExpirationTime(options.expires ?? "5m")
      .sign(options.key ?? privateKey);
});

beforeEach(() => {
  sent = [];
  log = [];
  stored = [];
});

const gateway = (request: Request, buckets: GatewayOptions["buckets"] = {}) =>
  createGateway({
    buckets,
    account,
    audience,
    keys,
    core: () => core,
    token: async () => "the-real-token",
    fetch: async (input, init) => {
      sent.push(new Request(input as string, { ...init, duplex: "half" } as RequestInit));
      return Response.json({ success: true, result: {} });
    },
    log: (entry) => log.push(entry),
  })(request);

const call = async (method: string, target: string, init: RequestInit = {}, token?: string) =>
  gateway(
    new Request(audience + target, {
      ...init,
      method,
      headers: { authorization: `Bearer ${token ?? (await sign())}`, ...(init.headers as Record<string, string>) },
    }),
  );

const json = (body: unknown): RequestInit => ({
  body: JSON.stringify(body),
  headers: { "content-type": "application/json" },
});

function version(metadata: string, more: [string, string][] = []): RequestInit {
  const form = new FormData();
  form.append("metadata", metadata);
  form.append("index.js", new File(["export default {}"], "index.js", { type: "application/javascript+module" }));
  for (const [name, value] of more) form.append(name, value);
  return { body: form };
}

const reason = async (response: Response) => ((await response.json()) as { errors: { message: string }[] }).errors[0].message;

describe("gateway", () => {
  it("passes on everything Wrangler was recorded sending, with the real token", async () => {
    const recorded = JSON.parse(readFileSync(fixture("wrangler.json"), "utf8")) as ApiRequest[];
    for (const { method, target, body } of recorded) {
      const upload = body !== null && typeof body === "object" && "bindings" in body;
      const init = body === null ? (method === "PUT" ? { body: "file" } : {}) : upload ? version(JSON.stringify(body)) : json(body);
      const response = await call(method, target, init);
      expect(response.status, `${method} ${target}: ${await response.clone().text()}`).toBe(200);
    }
    expect(sent.map(({ method, url }) => `${method} ${url}`)).toEqual(
      recorded.map(({ method, target }) => `${method} https://api.cloudflare.com${target}`),
    );
    expect(new Set(sent.map(({ headers }) => headers.get("authorization")))).toEqual(new Set(["Bearer the-real-token"]));
  });

  it.each([
    ["a token for someone else", { audience: "https://github.com/acme" }],
    ["another issuer", { issuer: "https://evil.example.com" }],
    ["an expired token", { expires: 1 }],
  ])("refuses %s", async (_name, options) => {
    const response = await call("GET", `${accounts}/workers/services/app`, {}, await sign({}, options));
    expect(response.status).toBe(401);
    expect(sent).toEqual([]);
  });

  it("refuses a forged signature, an unsigned token and no token", async () => {
    const forged = await sign({}, { key: otherKey });
    const unsigned = `${btoa('{"alg":"none"}')}.${forged.split(".")[1]}.`;
    for (const authorization of [`Bearer ${forged}`, `Bearer ${unsigned}`, "Bearer the-real-token", ""]) {
      const response = await gateway(
        new Request(`${audience}${accounts}/workers/services/app`, { headers: authorization ? { authorization } : {} }),
      );
      expect(response.status).toBe(401);
    }
    expect(sent).toEqual([]);
  });

  it("says why it refused, in the shape Wrangler prints, and logs it without the token", async () => {
    const response = await call("POST", `${accounts}/d1/database/other/query`, json({ sql: "SELECT secret" }));
    expect(response.status).toBe(403);
    expect(await reason(response)).toBe("telltale gateway: acme/app on refs/heads/main may not d1:query D1Database other");
    expect(log).toEqual([expect.objectContaining({ allow: false, repository: "acme/app", operation: "d1:query" })]);
    expect(JSON.stringify(log)).not.toMatch(/Bearer|eyJ|SELECT/);
    expect(sent).toEqual([]);
  });

  it("refuses a version that attaches another app's database", async () => {
    const metadata = { main_module: "index.js", bindings: [{ name: "DB", type: "d1", id: "other" }] };
    const response = await call("POST", `${accounts}/workers/scripts/app/versions`, version(JSON.stringify(metadata)));
    expect(response.status).toBe(403);
    expect(await reason(response)).toContain("d1:other");
    expect(sent).toEqual([]);
  });

  it("sends the metadata it judged, not the text it was given", async () => {
    const hidden = `{"main_module":"index.js","bindings":[{"name":"DB","type":"d1","id":"other"}],"bindings":[{"name":"DB","type":"d1","id":"${database}"}]}`;
    const response = await call("POST", `${accounts}/workers/scripts/app/versions`, version(hidden));
    expect(response.status).toBe(200);
    const form = await sent[0].formData();
    expect(form.get("metadata")).toBe(`{"main_module":"index.js","bindings":[{"name":"DB","type":"d1","id":"${database}"}]}`);
    expect(await (form.get("index.js") as File).text()).toBe("export default {}");
  });

  it("refuses an upload with two metadata parts", async () => {
    const response = await call("POST", `${accounts}/workers/scripts/app/versions`, version('{"bindings":[]}', [["metadata", "{}"]]));
    expect(response.status).toBe(400);
    expect(sent).toEqual([]);
  });

  it("passes an uploaded file on unread, whatever it says it is", async () => {
    const response = await call("PUT", `${accounts}/r2/buckets/files/objects/releases/a.json`, {
      body: "{not json",
      headers: { "content-type": "application/json" },
    });
    expect(response.status).toBe(200);
    expect(await sent[0].text()).toBe("{not json");
  });

  it("drops headers that could change what a request means", async () => {
    await call("PUT", `${accounts}/r2/buckets/files/objects/releases/a`, {
      body: "a",
      headers: { "cf-r2-jurisdiction": "eu", "x-auth-key": "k", "x-http-method-override": "DELETE" },
    });
    expect([...sent[0].headers.keys()].sort()).toEqual(["authorization", "content-type", "user-agent"]);
  });

  describe("a bucket attached to the gateway", () => {
    const attached: GatewayOptions["buckets"] = {
      files: {
        put: async (key, body, options) => {
          stored.push({ key, text: await new Response(body as BodyInit).text(), ...options });
        },
      },
    };
    const callAttached = async (method: string, path: string, init: RequestInit = {}) =>
      gateway(
        new Request(`${audience}${accounts}/r2/buckets/${path}`, {
          ...init,
          method,
          headers: { authorization: `Bearer ${await sign()}`, ...(init.headers as Record<string, string>) },
        }),
        attached,
      );

    it("takes a file without using the real token", async () => {
      const response = await callAttached("PUT", "files/objects/releases/v1/a.txt", { body: "hello", headers: { "content-type": "text/plain", "content-length": "5" } });
      expect(response.status).toBe(200);
      expect(await response.json()).toMatchObject({ success: true });
      expect(stored).toEqual([{ key: "releases/v1/a.txt", text: "hello", httpMetadata: { contentType: "text/plain" } }]);
      expect(sent).toEqual([]);
      expect(log).toEqual([expect.objectContaining({ allow: true, operation: "r2:put", key: "releases/v1/a.txt", status: 200 })]);
    });

    it("is found by Wrangler", async () => {
      const response = await callAttached("GET", "files");
      expect(await response.json()).toMatchObject({ success: true, result: { name: "files" } });
      expect(sent).toEqual([]);
    });

    it("refuses a file whose length it is not told, which R2 cannot take", async () => {
      const response = await callAttached("PUT", "files/objects/releases/a", { body: "a" });
      expect(response.status).toBe(411);
      expect(stored).toEqual([]);
    });

    it("still asks the policy first", async () => {
      for (const path of ["files/objects/private/a", "other/objects/releases/a"]) {
        expect((await callAttached("PUT", path, { body: "a", headers: { "content-length": "1" } })).status).toBe(403);
      }
      expect(stored).toEqual([]);
    });
  });

  it("passes static files on with the uploader's own token, never the real one", async () => {
    const response = await call("POST", `${accounts}/workers/assets/upload?base64=true`, { body: new FormData() }, "session-token");
    expect(response.status).toBe(200);
    expect(sent[0].headers.get("authorization")).toBe("Bearer session-token");
    for (const target of [`${accounts}/workers/assets/upload?base64=true&x=1`, `${accounts}/workers/assets/upload/../../tokens`]) {
      expect((await call("POST", target, { body: "x" }, "session-token")).status).toBe(401);
    }
  });

  it("refuses when it fails", async () => {
    core = new Proxy(core, {
      get: (target, name: keyof Core) => (name === "decide" ? () => { throw new Error("broken"); } : target[name]),
    });
    const response = await call("GET", `${accounts}/workers/services/app`);
    expect(response.status).toBe(500);
    expect(sent).toEqual([]);
  });
});
