// The access broker: starts cmd/access-worker, compiled from Go, for each request, and Go decides.

import { asksTooOften, mayBeKnown, start } from "./program.mjs";
import module from "./access.wasm";
import policies from "./policies.yaml";

// The sign-in, and what the broker's signatures are checked with.
const open = /^\/(authorize|approve|callback|token|\.well-known\/(openid-configuration|jwks\.json|oauth-(authorization-server|protected-resource\/access)))$/;

export default {
  async fetch(request, env, ctx) {
    const { pathname } = new URL(request.url);
    if (pathname !== "/health" && !open.test(pathname)) {
      if (!pathname.startsWith("/access/")) return refuse(404, "there is nothing here");
      if (!mayBeKnown(request, env)) return refuse(401, "sign in with telltale access login, or send the token of a workload that this broker trusts", { "www-authenticate": challenge(env) });
    }
    if (await asksTooOften(request, env)) return refuse(429, "too many requests from this address; wait 10 seconds", { "retry-after": "10" });
    return start(module, request, { ...env, POLICIES: policies }, ctx, () => refuse(500, "the broker crashed; see its log"));
  },
};

/** Where a client finds out how to sign in, as pkg/proxy/signin has it. */
function challenge(env) {
  try {
    return `Bearer resource_metadata="${JSON.parse(env.SIGN_IN).address}/.well-known/oauth-protected-resource/access"`;
  } catch {
    return "Bearer"; // Go says what is wrong with SIGN_IN.
  }
}

/** As pkg/access/broker/api has its problems. */
function refuse(status, error, headers) {
  return Response.json({ error }, { status, headers });
}
