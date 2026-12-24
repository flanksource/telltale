// Starts cmd/gateway-worker, compiled from Go, for each request, and Go decides. A program takes 12 MB of
// a Worker's 128, so what Go would certainly refuse is turned away here first, without one.

import "../build/wasm_exec.js";
import module from "./gateway.wasm";
import policy from "./policy.cedar";

const GITHUB = "https://token.actions.githubusercontent.com";

globalThis.tryCatch = (work) => {
  try {
    return { result: work() };
  } catch (error) {
    return { error };
  }
};

export default {
  async fetch(request, env, ctx) {
    const url = new URL(request.url);
    const token = /^Bearer ([\w-]+\.[\w-]+\.[\w-]+)$/.exec(request.headers.get("authorization") ?? "")?.[1];
    if (token && isAssetUpload(env, request, url)) return relayAssets(request, url);
    if (url.pathname !== "/health" && !(token && claimsToFit(env, token))) {
      return refuse(401, "send a GitHub Actions OIDC token, made for this gateway by a repository it serves, as the API token");
    }
    if (await asksTooOften(request, env)) return refuse(429, "too many requests from this address; wait 10 seconds", { "retry-after": "10" });
    return start(request, env, ctx);
  },
};

async function start(request, env, ctx) {
  const go = new Go();
  const binding = {};
  const ready = Promise.withResolvers();
  const instance = await WebAssembly.instantiate(module, { ...go.importObject, workers: { ready: ready.resolve } });
  // It never ends by itself, so its end is a crash.
  const crashed = go.run(instance, { env: { ...env, POLICY: policy }, ctx, binding }).then(() => {
    throw new Error("the Go program ended");
  });
  const handled = Promise.race([ready.promise.then(() => binding.handleRequest(request)), crashed]);
  // Go answers after it logged the result. This waits for that even when the caller has left.
  ctx.waitUntil(handled.catch(() => {}));
  try {
    return await handled;
  } catch (error) {
    console.error("the gateway crashed:", String(error));
    return refuse(500, "it crashed; see its log");
  }
}

/** Counts only what would start a program: a forged token passes the check above, and /health needs none. */
async function asksTooOften(request, env) {
  if (!env.RATE_LIMIT) return false;
  const { success } = await env.RATE_LIMIT.limit({ key: request.headers.get("cf-connecting-ip") ?? "unknown" });
  return !success;
}

/** What the token says of itself, unchecked: enough to turn it away, never to let it in. */
function claimsToFit(env, token) {
  try {
    const text = atob(token.split(".")[1].replaceAll("-", "+").replaceAll("_", "/"));
    const { iss, aud, repository_owner_id } = JSON.parse(text);
    return iss === GITHUB && [aud].flat().includes(env.AUDIENCE) && repository_owner_id === env.OWNER_ID;
  } catch {
    return false;
  }
}

function isAssetUpload(env, request, { pathname, search }) {
  const path = `/client/v4/accounts/${env.ACCOUNT_ID}/workers/assets/upload`;
  if (request.method !== "POST" || !pathname.startsWith(path)) return false;
  return /^(\?base64=true|\/[0-9a-f]{32})$/.test(pathname.slice(path.length) + search);
}

/**
 * Wrangler uploads static files with a short-lived token that Cloudflare gave it for a session the policy
 * allowed. Nobody here can judge that token, so it is passed on, and the real one is never added.
 */
async function relayAssets(request, { pathname, search }) {
  const headers = new Headers({ "user-agent": "telltale" });
  for (const name of ["authorization", "content-type"]) {
    const value = request.headers.get(name);
    if (value) headers.set(name, value);
  }
  const response = await fetch(`https://api.cloudflare.com${pathname}${search}`, { method: "POST", headers, body: request.body, redirect: "manual" });
  console.log(JSON.stringify({ event: "relay", path: pathname, status: response.status, reason: "static files, with the uploader's own token" }));
  const type = response.headers.get("content-type");
  return new Response(response.body, { status: response.status, headers: type ? { "content-type": type } : {} });
}

/** In Cloudflare's own shape, so Wrangler prints the reason. */
function refuse(status, reason, headers = {}) {
  return Response.json({ success: false, errors: [{ code: status, message: `telltale gateway: ${reason}` }], messages: [], result: null }, { status, headers });
}
