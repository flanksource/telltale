import { createSign, generateKeyPairSync, type KeyObject } from "node:crypto";
import { readFileSync } from "node:fs";
import { Miniflare, Response, type Request } from "miniflare";

const at = (path: string) => new URL(path, import.meta.url);
const audience = "https://gateway.example.com";
const github = "https://token.actions.githubusercontent.com";
export const account = "0123456789abcdef0123456789abcdef";
export const accounts = `/client/v4/accounts/${account}`;
const { publicKey, privateKey } = generateKeyPairSync("rsa", { modulusLength: 2048 });

export const example = readFileSync(at("../../pkg/proxy/cedar/testdata/policy.cedar"), "utf8");
export const database = "8dd73741-d5a8-491d-b9ab-7dd272b89cb8";

export type Sent = { method: string; url: string; authorization: string | null; body: string };

/** The built gateway in Cloudflare's own runtime. answer stands in for Cloudflare's API, and limit is its RATE_LIMIT. */
export async function start(policy: string, answer: (sent: Sent) => unknown, limit = 40): Promise<Miniflare> {
  const started = new Miniflare({
    modules: [
      { type: "ESModule", path: "gateway.js", contents: readFileSync(at("../dist/gateway.js"), "utf8") },
      { type: "CompiledWasm", path: "gateway.wasm", contents: readFileSync(at("../dist/gateway.wasm")) },
      { type: "Text", path: "policy.cedar", contents: policy },
    ],
    compatibilityDate: "2026-07-01",
    bindings: { ACCOUNT_ID: account, AUDIENCE: audience, OWNER_ID: "1", BUCKETS: { files: "FILES" } },
    r2Buckets: { FILES: "files" },
    ratelimits: { RATE_LIMIT: { namespace_id: "1", simple: { limit, period: 10 } } },
    secretsStoreSecrets: { CLOUDFLARE_TOKEN: { store_id: "store", secret_name: "token" } },
    outboundService: async (request: Request) => {
      if (request.url === `${github}/.well-known/jwks`) return Response.json({ keys: [{ ...publicKey.export({ format: "jwk" }), kid: "k" }] });
      const { method, url, headers } = request;
      return Response.json(answer({ method, url, authorization: headers.get("authorization"), body: await request.text() }));
    },
  });
  await (await started.getSecretsStoreSecretAPI("CLOUDFLARE_TOKEN"))().create("the-real-token");
  return started;
}

/** A token as GitHub signs it for a job that deploys acme/app, but for changes. */
export function sign(changes: Record<string, string> = {}, key: KeyObject = privateKey): string {
  const part = (value: object) => Buffer.from(JSON.stringify(value)).toString("base64url");
  const claims = {
    iss: github, aud: audience, exp: Math.floor(Date.now() / 1000) + 300, sub: "repo:acme/app:environment:production",
    repository_owner_id: "1", repository_id: "10", ref: "refs/heads/main", environment: "production", event_name: "push",
    workflow_ref: "acme/app/.github/workflows/deploy.yml@refs/heads/main", ...changes,
  };
  const text = `${part({ alg: "RS256", kid: "k" })}.${part(claims)}`;
  return `${text}.${createSign("RSA-SHA256").update(text).sign(key).toString("base64url")}`;
}
