// Stands in for Cloudflare's API: a GitHub Actions job sends its OIDC token as its API token, and gets
// what the Cedar policy allows done with the real one.

import { type JWTVerifyGetKey, jwtVerify } from "jose";
import type { Access, BodyKind, Core } from "./core";

export const GITHUB_ISSUER = "https://token.actions.githubusercontent.com";
const CLOUDFLARE = "https://api.cloudflare.com";
const MAX_READ_BYTES = 30 * 1024 * 1024;

export interface GatewayOptions {
  account: string;
  /** What GitHub tokens must be made for: the gateway's own address. */
  audience: string;
  keys: JWTVerifyGetKey;
  core: () => Core;
  token: () => Promise<string>;
  /** Buckets attached to the gateway, by name. It uses them itself, so the real token needs no access to R2. */
  buckets: Record<string, AttachedBucket>;
  fetch: typeof fetch;
  log: (entry: Record<string, unknown>) => void;
}

export interface AttachedBucket {
  put(key: string, body: ReadableStream | Uint8Array, options: { httpMetadata: { contentType?: string } }): Promise<unknown>;
}

type Claims = Record<string, string>;

class Refusal extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly access?: Access,
    readonly rules?: string[],
  ) {
    super(message);
  }
}

export function createGateway(options: GatewayOptions) {
  return async (request: Request): Promise<Response> => {
    const url = new URL(request.url);
    const target = url.pathname + url.search;
    let claims: Claims | undefined;
    try {
      if (isAssetUpload(options.account, request.method, target)) return await forwardAssets(options, request, target);
      claims = await verify(options, request);
      return await serve(options, request, target, claims);
    } catch (error) {
      const refusal = error instanceof Refusal ? error : new Refusal(500, "the gateway failed, so it refused the request");
      options.log({
        ...caller(claims),
        allow: false,
        method: request.method,
        path: url.pathname,
        ...refusal.access,
        rules: refusal.rules,
        reason: refusal === error ? refusal.message : String(error),
      });
      return refuse(refusal);
    }
  };
}

async function serve(options: GatewayOptions, request: Request, target: string, claims: Claims): Promise<Response> {
  const core = options.core();
  const { method } = request;
  const kind = core.body(options.account, { method, target });
  if (!kind.body) throw new Refusal(403, kind.unknown ?? "unknown request");
  const { judged, sent, type } = await read(request, kind.body);
  const answer = core.decide(options.account, { method, target, body: judged }, claims);
  const { access, decision } = answer;
  if (!access) throw new Refusal(403, answer.unknown ?? "unknown request");
  if (!decision.allow) throw new Refusal(403, describe(claims, access), access, decision.rules);

  const bucket = access.resource.type === "Bucket" ? options.buckets[access.resource.id] : undefined;
  if (bucket && method === "PUT" && !request.headers.has("content-length")) throw new Refusal(411, "send the file's length", access);
  const response = bucket
    ? await useBucket(bucket, access, { sent, type })
    : await forward(options, { method, target, sent, type });
  options.log({ ...caller(claims), allow: true, ...access, rules: decision.rules, status: response.status });
  return relay(response);
}

async function forward(
  options: GatewayOptions,
  { method, target, sent, type }: Pick<Body, "sent" | "type"> & { method: string; target: string },
): Promise<Response> {
  const headers = new Headers({ authorization: `Bearer ${await options.token()}`, "user-agent": "telltale-gateway" });
  if (type) headers.set("content-type", type);
  return options.fetch(CLOUDFLARE + target, { method, headers, body: sent, redirect: "manual" });
}

/** Answers for an attached bucket as Cloudflare's API would. */
async function useBucket(bucket: AttachedBucket, access: Access, { sent, type }: Pick<Body, "sent" | "type">): Promise<Response> {
  const answer = (result: unknown) => Response.json({ success: true, errors: [], messages: [], result });
  if (access.operation === "r2:read") return answer({ name: access.resource.id });
  if (access.operation !== "r2:put" || !access.key) throw new Refusal(403, `the gateway cannot ${access.operation} an attached bucket`, access);
  await bucket.put(access.key, sent as ReadableStream | Uint8Array, { httpMetadata: { contentType: type } });
  return answer({ key: access.key });
}

async function verify(options: GatewayOptions, request: Request): Promise<Claims> {
  const [, token] = /^Bearer (\S+)$/i.exec(request.headers.get("authorization") ?? "") ?? [];
  if (!token) throw new Refusal(401, "send a GitHub Actions OIDC token as the API token");
  const verified = await jwtVerify(token, options.keys, {
    issuer: GITHUB_ISSUER,
    audience: options.audience,
    algorithms: ["RS256"],
    requiredClaims: ["exp", "sub"],
  }).catch((error: { code?: string }) => {
    throw new Refusal(401, `the GitHub token was not accepted (${error.code ?? "unreadable"})`);
  });
  return Object.fromEntries(
    Object.entries(verified.payload).filter((claim): claim is [string, string] => typeof claim[1] === "string"),
  );
}

interface Body {
  judged: unknown;
  sent?: BodyInit;
  type?: string;
}

/** What is judged is what is sent: a body that was read is written out again from what was read. */
async function read(request: Request, kind: BodyKind): Promise<Body> {
  if (kind === "none") return { judged: null };
  if (kind === "object") {
    const type = request.headers.get("content-type") ?? undefined;
    return { judged: null, sent: request.body ?? new Uint8Array(), type };
  }
  if (Number(request.headers.get("content-length") ?? 0) > MAX_READ_BYTES) throw new Refusal(413, "the body is too large");
  if (kind === "version") return readVersion(request);
  const judged = parse(await request.text());
  return { judged, sent: JSON.stringify(judged), type: "application/json" };
}

async function readVersion(request: Request): Promise<Body> {
  const form = await request.formData().catch(() => {
    throw new Refusal(400, "the upload is not a readable form");
  });
  const sent = new FormData();
  let judged: unknown = null;
  const seen = new Set<string>();
  for (const [name, value] of form) {
    if (seen.has(name)) throw new Refusal(400, `the upload has two parts named ${JSON.stringify(name)}`);
    seen.add(name);
    if (name === "metadata") {
      judged = parse(typeof value === "string" ? value : await value.text());
      sent.append(name, JSON.stringify(judged));
    } else if (typeof value === "string") {
      sent.append(name, value);
    } else {
      sent.append(name, value, value.name);
    }
  }
  return { judged, sent };
}

function parse(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    throw new Refusal(400, "the body is not JSON");
  }
}

/**
 * Wrangler uploads static files with a short-lived token that Cloudflare gave it for a session the
 * policy allowed. The gateway cannot judge that token, so it passes it on and never adds its own.
 */
function isAssetUpload(account: string, method: string, target: string): boolean {
  const path = `/client/v4/accounts/${account}/workers/assets/upload`;
  if (method !== "POST" || !target.startsWith(path)) return false;
  return /^(\?base64=true|\/[0-9a-f]{32})$/.test(target.slice(path.length));
}

async function forwardAssets(options: GatewayOptions, request: Request, target: string): Promise<Response> {
  const headers = new Headers({ "user-agent": "telltale-gateway" });
  for (const name of ["authorization", "content-type"]) {
    const value = request.headers.get(name);
    if (value) headers.set(name, value);
  }
  return relay(await options.fetch(CLOUDFLARE + target, { method: "POST", headers, body: request.body, redirect: "manual" }));
}

function relay(response: Response): Response {
  const type = response.headers.get("content-type");
  return new Response(response.body, { status: response.status, headers: type ? { "content-type": type } : {} });
}

function describe(claims: Claims, access: Access): string {
  const extras = [...(access.attachments ?? []), ...(access.hostnames ?? []), ...(access.key ? [access.key] : [])];
  const detail = extras.length ? ` with ${extras.join(", ")}` : "";
  return `${claims.repository ?? claims.sub} on ${claims.ref} may not ${access.operation} ${access.resource.type} ${access.resource.id}${detail}`;
}

function caller(claims: Claims | undefined): Claims {
  const names = ["repository", "workflow_ref", "ref", "environment", "event_name", "actor", "run_id", "run_attempt"];
  return Object.fromEntries(names.flatMap((name) => (claims?.[name] ? [[name, claims[name]]] : [])));
}

/** Cloudflare's own shape, so Wrangler prints the reason. */
function refuse({ status, message }: Refusal): Response {
  return Response.json(
    { success: false, errors: [{ code: status, message: `telltale gateway: ${message}` }], messages: [], result: null },
    { status },
  );
}
