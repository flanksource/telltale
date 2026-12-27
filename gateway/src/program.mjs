// What telltale's Workers share: each starts a program compiled from Go for each request. A program takes 12 MB
// of a Worker's 128, so what Go would certainly refuse is turned away first, without one.

import "../build/wasm_exec.js";

globalThis.tryCatch = (work) => {
  try {
    return { result: work() };
  } catch (error) {
    return { error };
  }
};

/** Has a program answer the request, or `crash` make the answer when it cannot. */
export async function start(module, request, env, ctx, crash) {
  const go = new Go();
  const binding = {};
  const ready = Promise.withResolvers();
  const instance = await WebAssembly.instantiate(module, { ...go.importObject, workers: { ready: ready.resolve } });
  // It never ends by itself, so its end is a crash.
  const crashed = go.run(instance, { env, ctx, binding }).then(() => {
    throw new Error("the Go program ended");
  });
  const handled = Promise.race([ready.promise.then(() => binding.handleRequest(request)), crashed]);
  // Go answers after it logged the result. This waits for that even when the caller has left.
  ctx.waitUntil(handled.catch(() => {}));
  try {
    return await handled;
  } catch (error) {
    console.error("the gateway crashed:", String(error));
    return crash();
  }
}

/** The JWT a request carries as its bearer token, if it looks like one. */
export function bearer(request) {
  return /^Bearer ([\w-]+\.[\w-]+\.[\w-]+)$/i.exec(request.headers.get("authorization") ?? "")?.[1];
}

/** What a token says of itself, unchecked: enough to turn it away, never to let it in. */
export function claimed(token) {
  try {
    return JSON.parse(atob(token.split(".")[1].replaceAll("-", "+").replaceAll("_", "/"))) ?? {};
  } catch {
    return {};
  }
}

/** Counts only what would start a program: a forged token gets this far, and /health needs none. */
export async function asksTooOften(request, env) {
  if (!env.RATE_LIMIT) return false;
  const { success } = await env.RATE_LIMIT.limit({ key: request.headers.get("cf-connecting-ip") ?? "unknown" });
  return !success;
}

/** Whether Go could accept the token. pkg/proxy/signin gives its own a prefix, and the rest are for a trusted issuer to have signed. */
export function mayBeKnown(request, env) {
  if (env.SIGN_IN && /^(Bearer|DPoP) telltale_access_[\w-]{43}$/i.test(request.headers.get("authorization") ?? "")) return true;
  const token = bearer(request);
  return Boolean(token) && claimsToFit(env, token);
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
