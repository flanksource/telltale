import { createHash, createSign, generateKeyPairSync, randomUUID, type KeyObject } from "node:crypto";
import { readFileSync } from "node:fs";
import { Miniflare, Response, type Request, type WorkerOptions } from "miniflare";
import { afterAll, beforeAll, expect, it } from "vitest";

// The built access broker in Cloudflare's own runtime, with its database. Only Google and GitHub are stand-ins.
// pkg/access/broker and its api have the specs of what they decide.

const at = (path: string) => new URL(path, import.meta.url);
const address = "https://access.example.com";
const client = `${address}/access/cli`;
const redirect = "http://127.0.0.1:53682/callback";
const google = "https://accounts.google.com";
const github = "https://token.actions.githubusercontent.com";
const [googleKeys, githubKeys] = [0, 1].map(() => generateKeyPairSync("rsa", { modulusLength: 2048 }));
const device = () => generateKeyPairSync("ec", { namedCurve: "P-256" });
const mine = device();
const sha256 = (text: string) => createHash("sha256").update(text).digest("base64url");
const part = (value: object) => Buffer.from(JSON.stringify(value)).toString("base64url");
const now = () => Math.floor(Date.now() / 1000);

const policies = `
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata: {name: staging}
spec:
  principals: [{provider: google, claims: {hd: acme.com}}]
  roles:
    - {name: logs, kubernetes: {cluster: staging, clusterRole: view}, approval: self, maxDuration: 1h, access: [local-proxy]}
    - {name: admin, kubernetes: {cluster: staging, clusterRole: cluster-admin}, privileged: true, approval: self-2fa, maxDuration: 1h, access: [local-proxy]}
---
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata: {name: ci}
spec:
  callers: workloads
  principals: [{provider: github, subject: "repo:acme/app:ref:refs/heads/main"}]
  roles: [{name: models, openai: {credential: a, models: [b]}, approval: auto, maxDuration: 1h, access: [remote-proxy]}]
`;

let miniflare: Miniflare;
let asked: URLSearchParams;
let person: Record<string, unknown> = {};

function rs256(claims: object, { privateKey }: { privateKey: KeyObject }): string {
  const text = `${part({ alg: "RS256", kid: "k" })}.${part({ exp: now() + 300, ...claims })}`;
  return `${text}.${createSign("RSA-SHA256").update(text).sign(privateKey).toString("base64url")}`;
}

const keySet = ({ publicKey }: { publicKey: KeyObject }) => Response.json({ keys: [{ ...publicKey.export({ format: "jwk" }), kid: "k" }] });

async function outside(request: Request): Promise<Response> {
  switch (request.url) {
    case `${google}/.well-known/openid-configuration`:
      return Response.json({ issuer: google, authorization_endpoint: `${google}/auth`, token_endpoint: "https://oauth2.googleapis.com/token", jwks_uri: "https://www.googleapis.com/certs" });
    case "https://www.googleapis.com/certs":
      return keySet(googleKeys);
    case `${github}/.well-known/jwks`:
      return keySet(githubKeys);
    case "https://oauth2.googleapis.com/token":
      return Response.json({ id_token: rs256({ iss: google, aud: "the-client", sub: "1234", email: "ada@acme.com", email_verified: true, hd: "acme.com", nonce: asked.get("nonce"), ...person }, googleKeys) });
  }
  return new Response(null, { status: 404 });
}

const worker = (bindings: Record<string, string> = {}, documents = policies): WorkerOptions => ({
  modules: [
    { type: "ESModule", path: "access.js", contents: readFileSync(at("../dist/access.js"), "utf8") },
    { type: "CompiledWasm", path: "access.wasm", contents: readFileSync(at("../dist/access.wasm")) },
    { type: "Text", path: "policies.yaml", contents: documents },
  ],
  compatibilityDate: "2026-07-01",
  bindings: {
    SIGN_IN: JSON.stringify({ address, provider: { name: "google", issuer: google, client_id: "the-client", secret: "GOOGLE", require: { hd: "acme.com" } } }),
    ISSUERS: JSON.stringify([{ name: "github", issuer: github, audience: address, jwks: `${github}/.well-known/jwks`, require: { repository_owner_id: "1" } }]),
    ADMINISTRATORS: JSON.stringify([{ provider: "google", claims: { email: "grace@acme.com" } }]),
    GOOGLE: "the-secret",
    ...bindings,
  },
  d1Databases: { DB: "access" },
  outboundService: outside,
});

beforeAll(async () => {
  miniflare = new Miniflare(worker());
  const database = await miniflare.getD1Database("DB");
  for (const statement of readFileSync(at("../dist/access.sql"), "utf8").replace(/^\s*--.*$/gm, "").split(/^(?=CREATE )/m)) {
    if (statement.trim()) await database.prepare(statement.trim()).run();
  }
});

afterAll(() => miniflare.dispose());

const ask = async (path: string, init: RequestInit = {}) => fetch(new URL(path, await miniflare.ready), { redirect: "manual", ...init });

/** The thumbprint of a device's key (RFC 7638), and a proof that it makes a request (RFC 9449). */
const jwk = ({ publicKey }: { publicKey: KeyObject }) => {
  const { x, y } = publicKey.export({ format: "jwk" });
  return { crv: "P-256", kty: "EC", x, y };
};
const thumbprint = (key: { publicKey: KeyObject }) => sha256(JSON.stringify(jwk(key)));
function proof(method: string, path: string, key: { publicKey: KeyObject; privateKey: KeyObject }, token?: string): string {
  const text = `${part({ typ: "dpop+jwt", alg: "ES256", jwk: jwk(key) })}.${part({ jti: randomUUID(), htm: method, htu: address + path, iat: now(), ...(token && { ath: sha256(token) }) })}`;
  return `${text}.${createSign("SHA256").update(text).sign({ key: key.privateKey, dsaEncoding: "ieee-p1363" }).toString("base64url")}`;
}

const call = (method: string, path: string, token: string, { key = mine, body, dpop }: { key?: typeof mine; body?: object; dpop?: string } = {}) =>
  ask(path, {
    method, body: body && JSON.stringify(body),
    headers: { authorization: `DPoP ${token}`, dpop: dpop ?? proof(method, path, key, token), ...(body && { "content-type": "application/json" }) },
  });

async function browse(id = client) {
  const query = new URLSearchParams({
    client_id: id, redirect_uri: redirect, response_type: "code", state: "s", code_challenge: sha256("a-verifier"), code_challenge_method: "S256", resource: `${address}/access`, dpop_jkt: thumbprint(mine),
  });
  const page = await ask(`/authorize?${query}`);
  if (page.status !== 200) return page;
  const text = await page.text();
  expect(text).toContain("Telltale command line");
  const cookie = page.headers.get("set-cookie")!.split(";")[0];
  const request = /name="request" value="([^"]+)"/.exec(text)![1];
  const approved = await ask("/approve", { method: "POST", body: new URLSearchParams({ request, answer: "continue" }), headers: { cookie } });
  asked = new URL(approved.headers.get("location")!).searchParams;
  return ask(`/callback?${new URLSearchParams({ state: asked.get("state")!, code: "googles" })}`, { headers: { cookie } });
}

const exchange = (form: Record<string, string>, key = mine) =>
  ask("/token", { method: "POST", body: new URLSearchParams({ client_id: client, ...form }), headers: { dpop: proof("POST", "/token", key) } });

async function signIn(): Promise<{ access_token: string; refresh_token: string }> {
  const back = new URL((await browse()).headers.get("location")!);
  expect([back.origin + back.pathname, back.searchParams.get("iss")]).toEqual([redirect, address]);
  const code = { grant_type: "authorization_code", redirect_uri: redirect, code: back.searchParams.get("code")!, code_verifier: "a-verifier" };
  expect(await (await exchange(code, device())).json()).toMatchObject({ error: "invalid_dpop_proof" });
  const tokens = await (await exchange(code)).json();
  expect(tokens).toMatchObject({ token_type: "DPoP", expires_in: 900 });
  return tokens;
}

it("is healthy", async () => {
  const response = await ask("/health");
  expect([response.status, await response.json()]).toEqual([200, { ok: true }]);
});

it("signs a person in on their device, and keeps their grants", async () => {
  const { access_token: token, refresh_token } = await signIn();
  const roles = await (await call("GET", "/access/roles", token)).json();
  expect(roles.map(({ role }: { role: string }) => role)).toEqual(["logs", "admin"]);

  const wish = { policy: "staging", role: "logs", reason: "OPS-1", minutes: 20 };
  const made = await (await call("POST", "/access/grants", token, { body: wish })).json();
  expect(made).toMatchObject({ role: "logs", state: "approved", minutes: 20, access: "local-proxy" });
  expect(await (await call("GET", "/access/grants", token)).json()).toMatchObject([{ id: made.id }]);
  expect((await call("POST", "/access/grants", token, { body: { ...wish, reason: "" } })).status).toBe(403);

  const once = proof("GET", "/access/grants", mine, token);
  expect((await call("GET", "/access/grants", token, { dpop: once })).status).toBe(200);
  expect((await call("GET", "/access/grants", token, { dpop: once })).status).toBe(401);
  const other = await call("GET", "/access/grants", token, { key: device() });
  expect([other.status, await other.json()]).toEqual([401, { error: "the token belongs to another device: sign in on this one" }]);

  expect((await call("POST", `/access/grants/${made.id}/revoke`, token)).status).toBe(200);
  expect(await (await call("GET", `/access/grants/${made.id}`, token)).json()).toMatchObject({ state: "revoked" });
  const events = await (await miniflare.getD1Database("DB")).prepare("SELECT event, subject FROM access_events WHERE grant_id = ? ORDER BY id").bind(made.id).all();
  expect(events.results).toEqual([{ event: "requested", subject: "1234" }, { event: "revoked", subject: "1234" }]);

  const fresh = await (await exchange({ grant_type: "refresh_token", refresh_token })).json();
  expect((await call("GET", "/access/grants", fresh.access_token)).status).toBe(200);
});

it("lets a role that needs a passkey wait", async () => {
  const { access_token: token } = await signIn();
  const made = await (await call("POST", "/access/grants", token, { body: { policy: "staging", role: "admin", reason: "OPS-1", minutes: 20 } })).json();
  expect(made).toMatchObject({ state: "requested", confirms: true });
});

it("gives nothing to who is not of the organization, or whose email nobody checked", async () => {
  for (const claims of [{ hd: "evil.com" }, { email_verified: false }]) {
    person = claims;
    const response = await browse();
    expect([response.status, response.headers.get("location")], JSON.stringify(claims)).toEqual([403, null]);
  }
  person = {};
  expect((await browse("https://claude.ai/oauth/client.json")).status).toBe(400);
});

it("knows a workload by the token that its platform signed", async () => {
  const claims = { iss: github, aud: address, sub: "repo:acme/app:ref:refs/heads/main", repository_owner_id: "1" };
  const send = (token: string, init: RequestInit = {}) => ask("/access/grants", { ...init, headers: { authorization: `Bearer ${token}`, "content-type": "application/json" } });
  const body = JSON.stringify({ policy: "ci", role: "models", minutes: 5 });
  expect(await (await send(rs256(claims, githubKeys), { method: "POST", body })).json()).toMatchObject({ role: "models", state: "approved" });
  expect((await send(rs256({ ...claims, repository_owner_id: "2" }, githubKeys))).status).toBe(401);
  expect((await send(rs256(claims, googleKeys))).status).toBe(401);
});

it("does not start the program for who cannot be known", async () => {
  for (const authorization of ["", "Bearer x", "DPoP telltale_access_short", `Bearer ${rs256({ iss: "https://evil.example.com" }, githubKeys)}`]) {
    const response = await ask("/access/grants", { headers: { authorization } });
    expect([response.status, response.headers.get("www-authenticate"), await response.json()]).toEqual([
      401, `Bearer resource_metadata="${address}/.well-known/oauth-protected-resource/access"`, { error: expect.stringContaining("telltale access login") },
    ]);
  }
  expect((await ask("/")).status).toBe(404);
  expect(await (await ask("/.well-known/oauth-protected-resource/access")).json()).toMatchObject({ resource: `${address}/access`, authorization_servers: [address] });
});

// Asked for a page that needs no tables, so that nothing but the settings can be at fault.
it.each([
  ["settings that hold", {}, policies, 200],
  ["no administrators", { ADMINISTRATORS: "[]" }, policies, 500],
  ["a sign-in for everybody", { SIGN_IN: JSON.stringify({ address, provider: { name: "google", issuer: google, client_id: "the-client", secret: "GOOGLE" } }) }, policies, 500],
  ["a policy that does not hold", {}, policies.replace("privileged: true, ", ""), 500],
  ["one role name in two policies", {}, policies.replace("name: models", "name: logs"), 500],
])("starts only with settings that hold: %s", async (_, bindings, documents, status) => {
  const fresh = new Miniflare(worker(bindings, documents));
  try {
    expect((await fetch(new URL("/.well-known/oauth-authorization-server", await fresh.ready))).status).toBe(status);
  } finally {
    await fresh.dispose();
  }
});
