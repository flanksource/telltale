import { createHash, createPublicKey, createSign, createVerify, generateKeyPairSync, randomUUID, type KeyObject } from "node:crypto";
import { readFileSync } from "node:fs";
import { Miniflare, Response, type Request, type WorkerOptions } from "miniflare";
import { afterAll, beforeAll, expect, it } from "vitest";

// The built access broker in Cloudflare's own runtime, with its database. Only Google and GitHub are stand-ins.
// pkg/access/broker and its api have the specs of what they decide.

const at = (path: string) => new URL(path, import.meta.url);
const address = "https://access.example.com";
const gateway = "https://access-gateway.example.com";
const client = `${address}/access/cli`;
const redirect = "http://127.0.0.1:53682/callback";
const google = "https://accounts.google.com";
const github = "https://token.actions.githubusercontent.com";
const [googleKeys, githubKeys, brokerKeys, otherKeys, appKeys] = [0, 1, 2, 3, 4].map(() => generateKeyPairSync("rsa", { modulusLength: 2048 }));
const device = () => generateKeyPairSync("ec", { namedCurve: "P-256" });
const mine = device();
const sha256 = (text: string) => createHash("sha256").update(text).digest("base64url");
const part = (value: object) => Buffer.from(JSON.stringify(value)).toString("base64url");
const now = () => Math.floor(Date.now() / 1000);
const pem = ({ privateKey }: { privateKey: KeyObject }) => privateKey.export({ type: "pkcs8", format: "pem" }) as string;

const policies = `
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata: {name: staging}
spec:
  principals: [{provider: google, claims: {hd: acme.com}}]
  roles:
    - {name: logs, kubernetes: {cluster: staging, clusterRole: view}, approval: self, maxDuration: 1h, access: [local-proxy]}
    - {name: admin, kubernetes: {cluster: staging, clusterRole: cluster-admin}, privileged: true, approval: self-2fa, maxDuration: 1h, access: [local-proxy]}
    - {name: inspect, kubernetes: {cluster: staging, clusterRole: view}, approval: self, maxDuration: 1h, access: [install]}
    - {name: inventory, aws: {role: "arn:aws:iam::123456789012:role/inventory", region: eu-west-1}, approval: self, maxDuration: 1h, access: [install]}
    - {name: review, github: {app: {credential: deploy-app, repositories: [storefront], permissions: {contents: read}}}, approval: self, maxDuration: 1h, access: [install]}
    - {name: azure, oidc: {audience: "api://AzureADTokenExchange", exchange: {url: "https://login.example.com/token", grant: client-credentials, clientId: app}}, approval: self, maxDuration: 1h, access: [install]}
    - {name: reporting, gcp: {serviceAccount: {email: reporting@acme.iam.gserviceaccount.com, scopes: ["https://www.googleapis.com/auth/bigquery.readonly"]}}, approval: self, maxDuration: 1h, access: [install]}
---
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata: {name: ci}
spec:
  callers: workloads
  principals: [{provider: github, subject: "repo:acme/app:ref:refs/heads/main"}]
  roles:
    - {name: models, openai: {credential: a, models: [b]}, approval: auto, maxDuration: 1h, access: [remote-proxy]}
    - {name: runners, github: {app: {credential: runner-app, repositories: [app], permissions: {administration: write, metadata: read}}}, privileged: true, approval: auto, maxDuration: 1h, access: [install]}
    - {name: claude, anthropic: {credential: claude, models: ["claude-*"]}, approval: auto, maxDuration: 1h, access: [remote-proxy]}
    - {name: invoices, http: {credential: billing, url: "https://billing.example.com/api", methods: [GET], paths: [/v2/**]}, approval: auto, maxDuration: 1h, access: [remote-proxy]}
    - {name: docs, mcp: {url: "https://docs.example.com/mcp", credential: docs, tools: [search]}, approval: auto, maxDuration: 1h, access: [remote-proxy]}
---
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata: {name: platform}
spec:
  principals: [{provider: google, claims: {groups: platform@acme.com}}]
  roles: [{name: metrics, kubernetes: {cluster: staging, clusterRole: view}, approval: self, maxDuration: 1h, access: [local-proxy]}]
`;
const workloads = "projects/1/locations/global/workloadIdentityPools/telltale/providers/broker";
const groups = JSON.stringify({ account: "groups@acme.iam.gserviceaccount.com", provider: workloads });
const apps = JSON.stringify({ "deploy-app": { client_id: "1234", installation_id: 5678, key: "DEPLOY_APP_KEY" }, "runner-app": { client_id: "Iv1.example", installation_id: 7, key: "RUNNER_APP_KEY" } });
const clusters = JSON.stringify({ staging: { server: "https://staging.acme.com:6443" } });

let miniflare: Miniflare;
let asked: URLSearchParams;
let person: Record<string, unknown> = {};
let assumed: URLSearchParams;
let memberships: string[] | undefined;
let installed: { agent: string | null; app: string; wish: unknown } | undefined;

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
    case "https://sts.eu-west-1.amazonaws.com/":
      assumed = new URLSearchParams(await request.text());
      return new Response(
        "<AssumeRoleWithWebIdentityResponse><AssumeRoleWithWebIdentityResult><Credentials><AccessKeyId>ASIA</AccessKeyId><SecretAccessKey>s</SecretAccessKey><SessionToken>t</SessionToken></Credentials></AssumeRoleWithWebIdentityResult></AssumeRoleWithWebIdentityResponse>",
      );
    case "https://api.github.com/app/installations/7/access_tokens":
      installed = { agent: request.headers.get("user-agent"), app: verified(request.headers.get("authorization")!.slice("Bearer ".length), appKeys).iss as string, wish: await request.json() };
      return Response.json({ token: "ghs_1", expires_at: new Date(Date.now() + 3_600_000).toISOString() }, { status: 201 });
    case "https://sts.googleapis.com/v1/token": {
      const { subjectToken } = (await request.json()) as { subjectToken: string };
      expect(verified(subjectToken)).toMatchObject({ iss: address, sub: expect.stringMatching(/^(service:groups|role:reporting:ada@acme.com)$/), aud: `https://iam.googleapis.com/${workloads}` });
      return Response.json({ access_token: "federated" });
    }
    case "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/groups@acme.iam.gserviceaccount.com:generateAccessToken":
      return Response.json({ accessToken: "reads-groups" });
    case "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/reporting@acme.iam.gserviceaccount.com:generateAccessToken":
      return Response.json({ accessToken: "reports" });
    case "https://api.github.com/app/installations/5678/access_tokens": {
      const [head, claims, signature] = request.headers.get("authorization")!.replace("Bearer ", "").split(".");
      expect(createVerify("RSA-SHA256").update(`${head}.${claims}`).verify(appKeys.publicKey, signature, "base64url")).toBe(true);
      expect(await request.json()).toEqual({ repositories: ["storefront"], permissions: { contents: "read" } });
      return Response.json({ token: "ghs_x", expires_at: new Date(Date.now() + 3600_000).toISOString() }, { status: 201 });
    }
    case "https://login.example.com/token":
      expect(verified(new URLSearchParams(await request.text()).get("client_assertion")!)).toMatchObject({ sub: "role:azure:ada@acme.com", aud: "api://AzureADTokenExchange" });
      return Response.json({ access_token: "swapped", expires_in: 3600 });
  }
  if (request.url.startsWith("https://cloudidentity.googleapis.com/") && memberships) return Response.json({ memberships: memberships.map((id) => ({ groupKey: { id } })) });
  return new Response(null, { status: 404 });
}

/** What the broker signed, checked with the key that it signs with. */
function verified(token: string, key = brokerKeys): Record<string, unknown> {
  const [head, claims, signature] = token.split(".");
  expect(createVerify("RSA-SHA256").update(`${head}.${claims}`).verify(key.publicKey, signature, "base64url")).toBe(true);
  return JSON.parse(Buffer.from(claims, "base64url").toString());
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
    SIGNING_KEY: pem(brokerKeys),
    CLUSTERS: clusters,
    GITHUB_APPS: apps,
    DEPLOY_APP_KEY: pem(appKeys),
    // As GitHub gives it out, in PKCS #1.
    RUNNER_APP_KEY: appKeys.privateKey.export({ type: "pkcs1", format: "pem" }) as string,
    GCP_PROVIDER: workloads,
    GATEWAY: gateway,
    ...bindings,
  },
  d1Databases: { DB: "access" },
  outboundService: outside,
});

const transforms: WorkerOptions = {
  name: "transform",
  modules: [
    { type: "ESModule", path: "transform.js", contents: readFileSync(at("../dist/transform.js"), "utf8") },
    { type: "CompiledWasm", path: "transform.wasm", contents: readFileSync(at("../dist/transform.wasm")) },
  ],
  compatibilityDate: "2026-07-01",
};
const transforming = (expression: string) => policies.replace("kind: AccessPolicy\nmetadata: {name: staging}\nspec:", `kind: AccessPolicy\nmetadata: {name: staging}\nspec:\n  transform: {grant: '${expression}'}`);

const statements = () => readFileSync(at("../dist/access.sql"), "utf8").replace(/^\s*--.*$/gm, "").split(/^(?=CREATE )/m).map((statement) => statement.trim()).filter(Boolean);

beforeAll(async () => {
  miniflare = new Miniflare(worker());
  const database = await miniflare.getD1Database("DB");
  for (const statement of statements()) await database.prepare(statement).run();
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
  const text = `${part({ typ: "dpop+jwt", alg: "ES256", jwk: jwk(key) })}.${part({ jti: randomUUID(), htm: method, htu: address + path.split("?")[0], iat: now(), ...(token && { ath: sha256(token) }) })}`;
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
  expect(roles.map(({ role }: { role: string }) => role)).toEqual(["logs", "admin", "inspect", "inventory", "review", "azure", "reporting"]);
  expect(roles.map(({ opens }: { opens?: string[] }) => opens ?? [])).toEqual([[], [], ["install"], ["install"], ["install"], ["install"], ["install"]]);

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

it("gives a credential of its own making to who has a role, and none once it is revoked", async () => {
  const { access_token: token } = await signIn();
  const credential = async (role: string) => {
    const { id } = await (await call("POST", "/access/grants", token, { body: { policy: "staging", role, reason: "OPS-1", minutes: 20 } })).json();
    const response = await call("POST", `/access/grants/${id}/credential`, token);
    return { id, response, made: await response.json() };
  };
  const cluster = await credential("inspect");
  expect([cluster.response.status, cluster.response.headers.get("cache-control"), cluster.made.kubernetes.server]).toEqual([200, "no-store", "https://staging.acme.com:6443"]);
  expect(verified(cluster.made.kubernetes.token)).toMatchObject({ iss: address, sub: "role:inspect:ada@acme.com", aud: "telltale:staging", groups: ["telltale:inspect"] });
  expect((await call("POST", `/access/grants/${cluster.id}/revoke`, token)).status).toBe(200);
  expect((await call("POST", `/access/grants/${cluster.id}/credential`, token)).status).toBe(403);

  const cloud = await credential("inventory");
  expect(cloud.made).toMatchObject({ role: "inventory", aws: { accessKeyId: "ASIA", secretAccessKey: "s", sessionToken: "t", region: "eu-west-1" } });
  expect(assumed.get("RoleArn")).toBe("arn:aws:iam::123456789012:role/inventory");
  expect(verified(assumed.get("WebIdentityToken")!)).toMatchObject({ sub: "role:inventory:ada@acme.com", aud: "sts.amazonaws.com" });
  expect((await credential("logs")).response.status).toBe(403);
  for (const [role, type, token] of [["review", "github", "ghs_x"], ["azure", "oidc", "swapped"], ["reporting", "gcp", "reports"]]) {
    expect((await credential(role)).made).toMatchObject({ role, [type]: { token } });
  }
});

it("gives a workload the token of a GitHub App, for the token that its platform signed", async () => {
  const as = (sub: string) => (path: string, body?: object) =>
    ask(path, {
      method: "POST", body: body && JSON.stringify(body),
      headers: { authorization: `Bearer ${rs256({ iss: github, aud: address, sub, repository_owner_id: "1" }, githubKeys)}`, ...(body && { "content-type": "application/json" }) },
    });
  const job = as("repo:acme/app:ref:refs/heads/main");
  const wish = { policy: "ci", role: "runners", reason: "Run jobs", minutes: 60, access: "install" };
  const { id, state } = await (await job("/access/grants", wish)).json();
  expect(state).toBe("approved");
  const answer = await job(`/access/grants/${id}/credential`);
  const made = await answer.json();
  expect([answer.status, answer.headers.get("cache-control"), made]).toEqual([200, "no-store", { role: "runners", expires: made.expires, github: { token: "ghs_1", ends: made.github.ends } }]);
  expect(Date.parse(made.expires) - Date.now()).toBeLessThanOrEqual(900_000);
  expect(installed).toEqual({ agent: "telltale", app: "Iv1.example", wish: { repositories: ["app"], permissions: { administration: "write", metadata: "read" } } });
  expect((await job(`/access/grants/${id}/credential`)).status).toBe(200);

  const other = as("repo:acme/app:ref:refs/heads/other");
  expect([(await other("/access/grants", wish)).status, (await other(`/access/grants/${id}/credential`)).status]).toEqual([403, 403]);
  expect((await job(`/access/grants/${id}/revoke`)).status).toBe(200);
  expect((await job(`/access/grants/${id}/credential`)).status).toBe(403);
});

it("exchanges the token of a workload for the one of a role, at the address that the issuer says", async () => {
  const { issuer, token_endpoint } = await (await ask("/.well-known/openid-configuration")).json();
  expect([issuer, token_endpoint]).toEqual([address, `${address}/token`]);
  const swap = async (sub: string, role: string) => {
    const answer = await ask("/token", {
      method: "POST",
      body: new URLSearchParams({
        grant_type: "urn:ietf:params:oauth:grant-type:token-exchange", audience: `role:${role}`, subject_token_type: "urn:ietf:params:oauth:token-type:jwt",
        subject_token: rs256({ iss: github, aud: address, sub, repository_owner_id: "1" }, githubKeys),
      }),
    });
    return [answer.status, answer.headers.get("cache-control"), await answer.json()];
  };
  const [status, cached, made] = await swap("repo:acme/app:ref:refs/heads/main", "runners");
  expect([status, cached, made]).toEqual([200, "no-store", { access_token: "ghs_1", issued_token_type: "urn:ietf:params:oauth:token-type:access_token", token_type: "Bearer", expires_in: made.expires_in }]);
  expect(made.expires_in).toBeGreaterThan(890);
  expect(made.expires_in).toBeLessThanOrEqual(900);
  for (const [sub, role] of [["repo:acme/app:ref:refs/heads/other", "runners"], ["repo:acme/app:ref:refs/heads/main", "models"], ["repo:acme/app:ref:refs/heads/main", "review"]]) {
    const [refused, , why] = await swap(sub, role);
    expect([refused, why.error]).toEqual([400, "invalid_target"]);
  }
});

it.each([
  ["an App that a role needs is missing", "{}"],
  ["a key is in the settings", JSON.stringify({ "runner-app": { client_id: "a", installation_id: 7, key: pem(appKeys) } })],
])("does not start while %s", async (_, GITHUB_APPS) => {
  const fresh = new Miniflare(worker({ GITHUB_APPS }));
  try {
    const response = await fetch(new URL("/health", await fresh.ready));
    expect(response.status).toBe(500);
    expect(await response.text()).not.toContain("PRIVATE KEY");
  } finally {
    await fresh.dispose();
  }
});

it("publishes the keys that its signatures are checked with", async () => {
  const configuration = await (await ask("/.well-known/openid-configuration")).json();
  expect(configuration).toMatchObject({ issuer: address, jwks_uri: `${address}/.well-known/jwks.json` });
  const { keys } = await (await ask("/.well-known/jwks.json")).json();
  expect(keys.map((key: object) => createPublicKey({ key: key as never, format: "jwk" }).equals(brokerKeys.publicKey))).toEqual([true]);
});

it("knows the Google groups of a person each time that they ask", async () => {
  const fresh = new Miniflare(worker({ GOOGLE_GROUPS: groups, OTHER_SIGNING_KEY: pem(otherKeys) }));
  const before = miniflare;
  try {
    const database = await fresh.getD1Database("DB");
    for (const statement of statements()) await database.prepare(statement).run();
    miniflare = fresh;
    memberships = ["Platform@acme.com"];
    const { access_token: token } = await signIn();
    const roles = async () => (await (await call("GET", "/access/roles", token)).json()).map(({ role }: { role: string }) => role);
    expect(await roles()).toContain("metrics");
    memberships = [];
    expect(await roles()).not.toContain("metrics");
    memberships = undefined;
    const away = await call("GET", "/access/roles", token);
    expect([away.status, away.headers.get("www-authenticate"), await away.json()]).toEqual([503, null, { error: "the broker cannot check who you are now: try again" }]);
    expect((await (await ask("/.well-known/jwks.json")).json()).keys).toHaveLength(2);
  } finally {
    miniflare = before;
    await fresh.dispose();
  }
});

it("answers 503, and not that the token is bad, while its database fails", async () => {
  const { access_token: token } = await signIn();
  const database = await miniflare.getD1Database("DB");
  await database.prepare("ALTER TABLE tokens RENAME TO away").run();
  try {
    expect((await call("GET", "/access/grants", token)).status).toBe(503);
  } finally {
    await database.prepare("ALTER TABLE away RENAME TO tokens").run();
  }
  expect((await call("GET", "/access/grants", token)).status).toBe(200);
  expect((await call("GET", "/access/grants", `telltale_access_${"x".repeat(43)}`)).status).toBe(401);
});

it("has an administrator end the sign-ins and the grants of a person, so that nothing can be renewed", async () => {
  const theirs = await signIn();
  const made = await (await call("POST", "/access/grants", theirs.access_token, { body: { policy: "staging", role: "inspect", reason: "OPS-1", minutes: 20 } })).json();
  const whose = { person: "ada@acme.com" };
  expect((await call("POST", "/access/admin/revoke", theirs.access_token, { body: whose })).status).toBe(403);
  expect((await call("GET", "/access/admin/grants", theirs.access_token)).status).toBe(403);

  person = { sub: "5678", email: "grace@acme.com" };
  const { access_token: grace } = await signIn();
  person = {};
  const everybodys = await (await call("GET", `/access/admin/grants?person=ada%40acme.com&device=${thumbprint(mine)}`, grace)).json();
  expect(everybodys).toContainEqual(expect.objectContaining({ id: made.id, person: "ada@acme.com", subject: "1234", device: thumbprint(mine) }));
  const ended = await (await call("POST", "/access/admin/revoke", grace, { body: whose })).json();
  expect(ended.grants.map(({ id }: { id: string }) => id).sort()).toEqual(everybodys.map(({ id }: { id: string }) => id).sort());
  expect(ended.signIns).toBeGreaterThan(0);

  expect((await call("GET", "/access/grants", theirs.access_token)).status).toBe(401);
  expect(await (await exchange({ grant_type: "refresh_token", refresh_token: theirs.refresh_token })).json()).toMatchObject({ error: "invalid_grant" });
  expect((await call("GET", "/access/grants", grace)).status).toBe(200);
  const database = await miniflare.getD1Database("DB");
  expect((await database.prepare("SELECT subject, person, device FROM access_revocations").all()).results).toEqual([{ subject: "5678", person: "ada@acme.com", device: "" }]);
  expect((await database.prepare("SELECT event, subject FROM access_events WHERE grant_id = ? ORDER BY id DESC").bind(made.id).first())).toEqual({ event: "revoked", subject: "5678" });
});

it.each([
  ["that compile", transforming("grant"), 200],
  ["that do not", transforming("grant.merge({"), 500],
])("starts only with transforms %s", async (_, documents, status) => {
  const fresh = new Miniflare({ workers: [{ ...worker({}, documents), name: "access", serviceBindings: { TRANSFORMS: { name: "transform", entrypoint: "Transforms" } } } as WorkerOptions, transforms] });
  try {
    for (let i = 0; i < 2; i++) expect((await fetch(new URL("/.well-known/oauth-authorization-server", await fresh.ready))).status).toBe(status);
  } finally {
    await fresh.dispose();
  }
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

const main = { iss: github, aud: address, sub: "repo:acme/app:ref:refs/heads/main", repository_owner_id: "1" };

/** What the broker gives a workload for a role that the gateway opens. */
async function pass(role: "claude" | "invoices" | "docs"): Promise<{ address: string; token: string }> {
  const headers = { authorization: `Bearer ${rs256(main, githubKeys)}`, "content-type": "application/json" };
  const { id } = await (await ask("/access/grants", { method: "POST", headers, body: JSON.stringify({ policy: "ci", role, minutes: 5 }) })).json();
  const made = await (await ask(`/access/grants/${id}/credential`, { method: "POST", headers })).json();
  const type = { claude: "anthropic", invoices: "http", docs: "mcp" }[role];
  expect(made).toMatchObject({ role, [type]: { address: `${gateway}/${role}` } });
  return made[type];
}

let sent: { url: string; key: string | null; bearer: string | null; body: string } | undefined;

async function upstream(request: Request): Promise<Response> {
  if (request.url === `${address}/.well-known/openid-configuration`) return Response.json({ issuer: address, jwks_uri: `${address}/.well-known/jwks.json` });
  if (request.url === `${address}/.well-known/jwks.json`) return Response.json(await (await ask("/.well-known/jwks.json")).json());
  sent = { url: request.url, key: request.headers.get("x-api-key"), bearer: request.headers.get("authorization"), body: await request.text() };
  if (request.url.startsWith("https://api.anthropic.com/")) return new Response("event: message_start\ndata: {}\n\n", { headers: { "content-type": "text/event-stream" } });
  return Response.json({ jsonrpc: "2.0", id: 1, result: {} });
}

const held = {
  a: { origin: "https://api.openai.com", secret: "HELD" },
  claude: { origin: "https://api.anthropic.com", secret: "HELD" },
  billing: { origin: "https://billing.example.com", secret: "HELD" },
  docs: { origin: "https://docs.example.com", secret: "HELD" },
};

async function withGateway(run: (go: (path: string, init?: RequestInit) => ReturnType<typeof fetch>) => Promise<void>, bindings: Record<string, string> = {}, documents = policies) {
  const running = new Miniflare({
    modules: [
      { type: "ESModule", path: "access-gateway.js", contents: readFileSync(at("../dist/access-gateway.js"), "utf8") },
      { type: "CompiledWasm", path: "access-gateway.wasm", contents: readFileSync(at("../dist/access-gateway.wasm")) },
      { type: "Text", path: "policies.yaml", contents: documents },
    ],
    compatibilityDate: "2026-07-01",
    bindings: { BROKER: address, GATEWAY: gateway, CREDENTIALS: JSON.stringify(held), HELD: "the-secret", ...bindings },
    outboundService: upstream,
  });
  sent = undefined;
  try {
    await run(async (path, init) => fetch(new URL(path, await running.ready), init));
  } finally {
    await running.dispose();
  }
}

it("opens what the broker granted through the gateway, which alone has the secret", () =>
  withGateway(async (go) => {
    expect(await (await go("/health")).json()).toEqual({ ok: true });

    const claude = await pass("claude");
    const body = JSON.stringify({ model: "claude-opus-5-6", messages: [] });
    for (const headers of [{ authorization: `Bearer ${claude.token}` }, { "x-api-key": claude.token }] as Record<string, string>[]) {
      const answer = await go("/claude/v1/messages", { method: "POST", headers, body });
      expect([answer.status, answer.headers.get("content-type"), await answer.text()]).toEqual([200, "text/event-stream", "event: message_start\ndata: {}\n\n"]);
      expect(sent).toEqual({ url: "https://api.anthropic.com/v1/messages", key: "the-secret", bearer: null, body });
    }

    const invoices = { headers: { authorization: `Bearer ${(await pass("invoices")).token}` } };
    expect((await go("/invoices/v2/7?page=2", invoices)).status).toBe(200);
    expect(sent).toEqual({ url: "https://billing.example.com/api/v2/7?page=2", key: null, bearer: "Bearer the-secret", body: "" });

    const docs = { authorization: `Bearer ${(await pass("docs")).token}`, "content-type": "application/json", accept: "application/json, text/event-stream" };
    const use = (name: string) => go("/docs/mcp", { method: "POST", headers: docs, body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/call", params: { name, arguments: {} } }) });
    expect(await (await use("search")).json()).toMatchObject({ result: {} });
    expect(sent!.url).toBe("https://docs.example.com/mcp");

    sent = undefined;
    expect(await (await use("delete")).json()).toMatchObject({ error: {} });
    expect((await go("/claude/v1/messages", { method: "POST", headers: { "x-api-key": claude.token }, body: JSON.stringify({ model: "other" }) })).status).toBe(403);
    expect((await go("/invoices/v1/7", invoices)).status).toBe(403);
    expect((await go("/claude/v2/7", invoices)).status).toBe(403);
    for (const token of ["", "x", rs256({ iss: address, aud: gateway, sub: "1" }, googleKeys)]) {
      expect((await go("/invoices/v2/7", { headers: { authorization: `Bearer ${token}` } })).status).toBe(401);
    }
    expect(sent).toBeUndefined();
  }));

it("does not open a role that is another at the gateway", async () => {
  const { token } = await pass("invoices");
  await withGateway(async (go) => {
    expect((await go("/invoices/v2/7", { headers: { authorization: `Bearer ${token}` } })).status).toBe(403);
    expect(sent).toBeUndefined();
  }, {}, policies.replace("paths: [/v2/**]", "paths: [/**]"));
});

it("runs as its publisher deploys it, with a header of its own and without the roles that it cannot serve", async () => {
  const published = { RELEASE: "r1", CREDENTIALS: JSON.stringify({ ...held, billing: { ...held.billing, header: "Authorization" } }), HELD: "Basic YTpi" };
  await withGateway(async (go) => {
    expect(await (await go("/health")).json()).toEqual({ ok: true, release: "r1" });
    expect((await go("/invoices/v2/7", { headers: { authorization: `Bearer ${(await pass("invoices")).token}` } })).status).toBe(200);
    expect(sent!.bearer).toBe("Basic YTpi");
  }, published);
  const { token } = await pass("invoices");
  const none = "# The policies of an AccessGateway, by its publisher.\n";
  await withGateway(async (go) => {
    expect((await go("/health")).status).toBe(200);
    expect((await go("/invoices/v2/7", { headers: { authorization: `Bearer ${token}` } })).status).toBe(403);
    expect(sent).toBeUndefined();
  }, published, none);
  await withGateway(async (go) => expect((await go("/health")).status).toBe(500), {}, none);
});

it.each([
  ["a credential that nobody described", { CREDENTIALS: JSON.stringify({ ...held, docs: undefined }) }, policies],
  ["a policy that does not hold", {}, policies.replace("privileged: true, ", "")],
  ["transforms that nothing can run", {}, policies.replace("{name: invoices, ", "{name: invoices, transform: {request: request}, ")],
])("starts the gateway only with settings that hold: %s", async (_, bindings, documents) => {
  const { token } = await pass("claude");
  await withGateway(async (go) => {
    expect((await go("/claude/v1/models", { headers: { "x-api-key": token } })).status).toBe(500);
    expect(sent).toBeUndefined();
  }, bindings, documents);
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
  ["no key to sign with", { SIGNING_KEY: "" }, policies, 500],
  ["two keys that are one", { OTHER_SIGNING_KEY: pem(brokerKeys) }, policies, 500],
  ["a cluster that nobody described", { CLUSTERS: "{}" }, policies, 500],
  ["a GitHub App that nobody described", { GITHUB_APPS: "{}" }, policies, 500],
  ["nobody in Google Cloud who trusts the broker", { GCP_PROVIDER: "" }, policies, 500],
  ["a gateway that is not at an address of its own", { GATEWAY: "https://access-gateway.example.com/x" }, policies, 500],
  ["a token for the gateway by another way", {}, policies.replace("api://AzureADTokenExchange", gateway), 500],
  ["groups of no account", { GOOGLE_GROUPS: JSON.stringify({ account: "ada@acme.com", provider: workloads }) }, policies, 500],
  ["transforms that nothing can compile", {}, transforming("grant"), 500],
  ["one role name in two policies", {}, policies.replace("name: models", "name: logs"), 500],
])("starts only with settings that hold: %s", async (_, bindings, documents, status) => {
  const fresh = new Miniflare(worker(bindings, documents));
  try {
    expect((await fetch(new URL("/.well-known/oauth-authorization-server", await fresh.ready))).status).toBe(status);
  } finally {
    await fresh.dispose();
  }
});
