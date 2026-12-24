// The Cloudflare gateway: starts cmd/gateway-worker, compiled from Go, for each request, and Go decides.

import { asksTooOften, bearer, claimed, start } from "./program.mjs";
import module from "./gateway.wasm";
import policy from "./policy.cedar";

const GITHUB = "https://token.actions.githubusercontent.com";

export default {
  async fetch(request, env, ctx) {
    const url = new URL(request.url);
    const token = bearer(request);
    if (token && isAssetUpload(env, request, url)) return relayAssets(request, url);
    if (url.pathname !== "/health" && !(token && claimsToFit(env, token))) {
      return refuse(401, "send a GitHub Actions OIDC token, made for this gateway by a repository it serves, as the API token");
    }
    if (await asksTooOften(request, env)) return refuse(429, "too many requests from this address; wait 10 seconds", { "retry-after": "10" });
    return start(module, request, { ...env, POLICY: policy }, ctx, () => refuse(500, "it crashed; see its log"));
  },
};

function claimsToFit(env, token) {
  const { iss, aud, repository_owner_id } = claimed(token);
  return iss === GITHUB && [aud].flat().includes(env.AUDIENCE) && repository_owner_id === env.OWNER_ID;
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
