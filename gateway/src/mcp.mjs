// The MCP gateway: starts cmd/mcp-worker, compiled from Go, for each request, and Go decides.

import { asksTooOften, bearer, claimed, start } from "./program.mjs";
import module from "./mcp.wasm";
import policy from "./policy.cedar";

export default {
  async fetch(request, env, ctx) {
    const token = bearer(request);
    if (new URL(request.url).pathname !== "/health" && !(token && claimsToFit(env, token))) {
      return refuse(401, "send a workload identity token, made for this gateway by an issuer it trusts, as a bearer token", { "www-authenticate": "Bearer" });
    }
    if (await asksTooOften(request, env)) return refuse(429, "too many requests from this address; wait 10 seconds", { "retry-after": "10" });
    return start(module, request, { ...env, POLICY: policy }, ctx, () => refuse(500, "the gateway crashed; see its log"));
  },
};

/** Left to Go when ISSUERS cannot be read, which logs why. */
function claimsToFit(env, token) {
  const { iss, aud } = claimed(token);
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
