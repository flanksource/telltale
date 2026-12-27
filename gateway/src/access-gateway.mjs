// The access gateway: starts cmd/access-gateway-worker, compiled from Go, for each request, and Go decides.

import { asksTooOften, bearer, claimed, start } from "./program.mjs";
import module from "./access-gateway.wasm";
import policies from "./policies.yaml";

export default {
  async fetch(request, env, ctx) {
    const { pathname } = new URL(request.url);
    if (pathname !== "/health" && !isPass(request, env)) {
      return refuse(401, "send the token that the access broker gives for a role, which telltale access exec does by itself", { "www-authenticate": "Bearer" });
    }
    if (await asksTooOften(request, env)) return refuse(429, "too many requests from this address; wait 10 seconds", { "retry-after": "10" });
    return start(module, request, { ...env, POLICIES: policies }, ctx, () => refuse(500, "the gateway crashed; see its log"));
  },
};

/** Whether Go could accept the token: Anthropic's tools send theirs in a header of its own. */
function isPass(request, env) {
  const token = bearer(request) ?? request.headers.get("x-api-key");
  if (!token) return false;
  const { iss, aud } = claimed(token);
  return iss === env.BROKER && [aud].flat().includes(env.GATEWAY);
}

/** As pkg/access/gateway answers. */
function refuse(status, reason, headers) {
  return Response.json({ type: "error", error: { type: "telltale_error", message: `telltale access gateway: ${reason}` } }, { status, headers });
}
