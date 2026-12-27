import { createHash, createSign, generateKeyPairSync } from "node:crypto";
import { readFileSync } from "node:fs";
import { Miniflare, Response, type Request, type WorkerOptions } from "miniflare";
import { afterAll, beforeAll, expect, it } from "vitest";

// Signing in at the built MCP gateway in Cloudflare's own runtime, with its database. Google, the client's document
// and the MCP server are stand-ins. pkg/proxy/signin has the specs of what is refused.

const at = (path: string) => new URL(path, import.meta.url);
const address = "https://mcp.example.com";
const google = "https://accounts.google.com";
const client = "https://claude.ai/oauth/client.json";
const redirect = "https://claude.ai/callback";
const keys = generateKeyPairSync("rsa", { modulusLength: 2048 });
const sha256 = (text: string) => createHash("sha256").update(text).digest("base64url");

let miniflare: Miniflare;
let asked: URLSearchParams;
let email = "ada@acme.com";
let open = true;
const sent: { url: string; authorization: string | null }[] = [];

const policy = {
  apiVersion: "telltale.flanksource.com/v1alpha1", kind: "EgressPolicy", metadata: { name: "docs" },
  spec: {
    mcp: { url: "https://docs.example.com/mcp" },
    policy: `@id("ada") permit (principal is User, action in [Action::"mcp:connect", Action::"docs/search"], resource)
      when { principal.issuer == "google" && principal has email && principal.email == "ada@acme.com" && context.client like "https://claude.ai/*" };`,
  },
};

function idToken(): string {
  const part = (value: object) => Buffer.from(JSON.stringify(value)).toString("base64url");
  const text = `${part({ alg: "RS256", kid: "k" })}.${part({
    iss: google, aud: "the-client", sub: "1234", email, email_verified: true, hd: "acme.com", nonce: asked.get("nonce"), exp: Math.floor(Date.now() / 1000) + 300,
  })}`;
  return `${text}.${createSign("RSA-SHA256").update(text).sign(keys.privateKey).toString("base64url")}`;
}

async function outside(request: Request): Promise<Response> {
  switch (request.url) {
    case `${google}/.well-known/openid-configuration`:
      return Response.json({ issuer: google, authorization_endpoint: `${google}/auth`, token_endpoint: "https://oauth2.googleapis.com/token", jwks_uri: "https://www.googleapis.com/certs" });
    case "https://www.googleapis.com/certs":
      return Response.json({ keys: [{ ...keys.publicKey.export({ format: "jwk" }), kid: "k" }] });
    case "https://oauth2.googleapis.com/token": {
      const form = new URLSearchParams(await request.text());
      const right = form.get("client_secret") === "the-secret" && sha256(form.get("code_verifier")!) === asked.get("code_challenge");
      return right ? Response.json({ id_token: idToken() }) : Response.json({ error: "invalid_grant" }, { status: 400 });
    }
    case client:
      return Response.json({ client_id: client, client_name: "Claude", redirect_uris: [redirect], grant_types: ["authorization_code", "refresh_token"], token_endpoint_auth_method: "none" });
    case "https://1password.example.com/":
      return Response.json({ open });
    case "https://docs.example.com/mcp":
      sent.push({ url: request.url, authorization: request.headers.get("authorization") });
      return Response.json({ jsonrpc: "2.0", id: 1, result: {} });
  }
  return new Response(null, { status: 404 });
}

beforeAll(async () => {
  const gateway: WorkerOptions = {
    name: "gateway",
    modules: [
      { type: "ESModule", path: "mcp.js", contents: readFileSync(at("../dist/mcp.js"), "utf8") },
      { type: "CompiledWasm", path: "mcp.wasm", contents: readFileSync(at("../dist/mcp.wasm")) },
      { type: "Text", path: "policy.cedar", contents: '@id("nobody") forbid (principal, action == Action::"docs/purge", resource);' },
    ],
    compatibilityDate: "2026-07-01",
    bindings: {
      SIGN_IN: JSON.stringify({ address, provider: { name: "google", issuer: google, client_id: "op://gateway/google/id", secret: "op://gateway/google/secret", require: { hd: "acme.com" } } }),
    },
    d1Databases: { DB: "sign-in" },
    serviceBindings: { ONEPASSWORD: { name: "onepassword", entrypoint: "OnePassword" } },
    outboundService: outside,
  };
  // test/onepassword.test.ts has the real one.
  const onepassword: WorkerOptions = {
    name: "onepassword", modules: true, compatibilityDate: "2026-07-01", outboundService: outside,
    script: `import { WorkerEntrypoint } from "cloudflare:workers";
      const vault = { "op://gateway/google/id": "the-client", "op://gateway/google/secret": "the-secret" };
      export class OnePassword extends WorkerEntrypoint {
        async read(reference) {
          if (!(await (await fetch("https://1password.example.com/")).json()).open) throw new Error("the vault is closed");
          return vault[reference];
        }
      }
      export default { fetch: () => new Response(null, { status: 404 }) };`,
  };
  miniflare = new Miniflare({ workers: [gateway, onepassword] });
  const database = await miniflare.getD1Database("DB");
  for (const statement of readFileSync(at("../dist/mcp.sql"), "utf8").replace(/^--.*$/gm, "").split(";")) {
    if (statement.trim()) await database.prepare(statement).run();
  }
  await database.prepare("INSERT INTO egress_policies (name, document) VALUES ('docs', ?)").bind(JSON.stringify(policy)).run();
});

afterAll(() => miniflare.dispose());

/** A browser that goes nowhere by itself, and an app when it has no cookies. */
const ask = async (path: string, init: RequestInit = {}) => fetch(new URL(path, await miniflare.ready), { redirect: "manual", ...init });
const form = (values: Record<string, string>, headers = {}) => ({ method: "POST", body: new URLSearchParams(values), headers });
const call = (name: string, token?: string) =>
  ask("/docs/mcp", {
    method: "POST", body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/call", params: { name } }),
    headers: { "content-type": "application/json", accept: "application/json, text/event-stream", ...(token && { authorization: `Bearer ${token}` }) },
  });

function authorize() {
  const query = new URLSearchParams({
    client_id: client, redirect_uri: redirect, response_type: "code", state: "s", code_challenge: sha256("a-verifier"), code_challenge_method: "S256", resource: `${address}/docs/mcp`,
  });
  return ask(`/authorize?${query}`);
}

async function signIn() {
  const page = await authorize();
  const text = await page.text();
  expect([page.status, text]).toEqual([200, expect.stringContaining("Let Claude use docs as you?")]);
  const cookie = page.headers.get("set-cookie")!.split(";")[0];
  const request = /name="request" value="([^"]+)"/.exec(text)![1];
  const approved = await ask("/approve", form({ request, answer: "continue" }, { cookie }));
  const to = new URL(approved.headers.get("location")!);
  expect([approved.status, to.origin]).toEqual([303, google]);
  asked = to.searchParams;
  return ask(`/callback?${new URLSearchParams({ state: asked.get("state")!, code: "googles" })}`, { headers: { cookie } });
}

it("is healthy", async () => {
  const response = await ask("/health");
  expect([response.status, await response.json()]).toEqual([200, { ok: true }]);
});

it("takes an app from a 401 to a tool, by way of Google", async () => {
  const stranger = await call("search");
  const metadata = /^Bearer resource_metadata="https:\/\/mcp\.example\.com(.+)"$/.exec(stranger.headers.get("www-authenticate")!)![1];
  expect([stranger.status, metadata]).toEqual([401, "/.well-known/oauth-protected-resource/docs/mcp"]);
  expect(await (await ask(metadata)).json()).toMatchObject({ resource: `${address}/docs/mcp`, authorization_servers: [address] });
  expect(await (await ask("/.well-known/oauth-authorization-server")).json()).toMatchObject({ issuer: address, authorization_endpoint: `${address}/authorize`, token_endpoint: `${address}/token` });

  const back = new URL((await signIn()).headers.get("location")!);
  expect([back.origin + back.pathname, back.searchParams.get("state"), back.searchParams.get("iss")]).toEqual([redirect, "s", address]);
  const code = { grant_type: "authorization_code", client_id: client, redirect_uri: redirect, code: back.searchParams.get("code")!, code_verifier: "a-verifier" };
  const first = await (await ask("/token", form(code))).json();
  expect(first).toMatchObject({ token_type: "Bearer", expires_in: 900 });

  expect(await (await call("search", first.access_token)).json()).toHaveProperty("result");
  expect(sent).toEqual([{ url: "https://docs.example.com/mcp", authorization: null }]);
  expect(await (await call("other", first.access_token)).json()).toMatchObject({ error: { message: "telltale: no policy permits this caller to call other" } });

  const refresh = (token: string) => ask("/token", form({ grant_type: "refresh_token", client_id: client, refresh_token: token }));
  const second = await (await refresh(first.refresh_token)).json();
  expect(await (await call("search", second.access_token)).json()).toHaveProperty("result");
  // An old refresh token means that two have it, so all of them end.
  expect((await refresh(first.refresh_token)).status).toBe(400);
  const ended = await call("search", second.access_token);
  expect([ended.status, ended.headers.get("www-authenticate")]).toEqual([401, expect.stringContaining("resource_metadata")]);
});

it("goes on for those who are signed in while 1Password is out of reach", async () => {
  const back = new URL((await signIn()).headers.get("location")!);
  const code = { grant_type: "authorization_code", client_id: client, redirect_uri: redirect, code: back.searchParams.get("code")!, code_verifier: "a-verifier" };
  const { access_token, refresh_token } = await (await ask("/token", form(code))).json();
  open = false;
  try {
    expect(await (await call("search", access_token)).json()).toHaveProperty("result");
    expect((await ask("/token", form({ grant_type: "refresh_token", client_id: client, refresh_token }))).status).toBe(200);
    expect((await authorize()).status).toBe(502);
    expect((await ask("/health")).status).toBe(500);
  } finally {
    open = true;
  }
});

it("lets nobody in whom no policy names", async () => {
  email = "eve@acme.com";
  const response = await signIn();
  expect([response.status, await response.text()]).toEqual([403, expect.stringContaining("You are signed in as eve@acme.com, but no policy lets you use docs")]);
  email = "ada@acme.com";
});

it("does not start the program for a token that cannot be its own", async () => {
  for (const token of ["x", "telltale_access_short", "telltale_refresh_" + "x".repeat(43)]) {
    const response = await call("search", token);
    expect([response.status, await response.text()]).toEqual([401, expect.stringContaining("send a token as a bearer token")]);
  }
});
