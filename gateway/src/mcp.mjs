// The MCP gateway: starts cmd/mcp-worker, compiled from Go, for each request, and Go decides.

import { asksTooOften, bearer, claimed, start } from "./program.mjs";
import module from "./mcp.wasm";
import policy from "./policy.cedar";

const signIn = /^\/(authorize|approve|callback|token|\.well-known\/oauth-(authorization-server|protected-resource\/.+))$/;

export default {
  async fetch(request, env, ctx) {
    const { pathname } = new URL(request.url);
    if (pathname !== "/health" && !(env.SIGN_IN && signIn.test(pathname)) && !mayBeKnown(request, env)) {
      return refuse(401, "send a token as a bearer token: a workload's own, made for this gateway by an issuer it trusts, or one from signing in", {
        "www-authenticate": challenge(env, pathname),
      });
    }
    if (await asksTooOften(request, env)) return refuse(429, "too many requests from this address; wait 10 seconds", { "retry-after": "10" });
    return start(module, request, { ...env, POLICY: policy }, ctx, () => refuse(500, "the gateway crashed; see its log"));
  },
};

/** Whether Go could accept the token. pkg/proxy/signin gives its own a prefix, and the rest are for a trusted issuer to have signed. */
function mayBeKnown(request, env) {
  if (env.SIGN_IN && /^Bearer telltale_access_[\w-]{43}$/i.test(request.headers.get("authorization") ?? "")) return true;
  const token = bearer(request);
  return Boolean(token) && claimsToFit(env, token);
}

/** Where a client finds out how to sign in, as pkg/proxy/signin has it. */
function challenge(env, pathname) {
  try {
    const { address } = JSON.parse(env.SIGN_IN);
    if (/^\/[a-z0-9-]+\/mcp$/.test(pathname)) return `Bearer resource_metadata="${address}/.well-known/oauth-protected-resource${pathname}"`;
  } catch {
    // Without sign-in, or with one that Go says the fault of.
  }
  return "Bearer";
}

/** Left to Go when ISSUERS cannot be read, which logs why. */
function claimsToFit(env, token) {
  const { iss, aud } = claimed(token);
  if (!env.ISSUERS) return false;
  try {
    return JSON.parse(env.ISSUERS).some(({ issuer, audience }) => issuer === iss && [aud].flat().includes(audience));
  } catch {
    return true;
  }
}

/** A JSON-RPC error, so that a client can say why. */
function refuse(status, reason, headers) {
  return Response.json({ jsonrpc: "2.0", error: { code: -32600, message: `telltale: ${reason}` } }, { status, headers });
}
