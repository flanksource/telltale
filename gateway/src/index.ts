import { createRemoteJWKSet } from "jose";
import module from "./core.wasm";
import policy from "./policy.cedar";
import { type Core, loadCore } from "./core";
import { type AttachedBucket, createGateway, GITHUB_ISSUER } from "./gateway";

interface Env {
  ACCOUNT_ID: string;
  AUDIENCE: string;
  /** The real token, from Secrets Store. */
  CLOUDFLARE_TOKEN: { get(): Promise<string> };
  /** The name of the binding for each attached bucket, by bucket name. */
  BUCKETS?: Record<string, string>;
  [binding: string]: unknown;
}

const keys = createRemoteJWKSet(new URL(`${GITHUB_ISSUER}/.well-known/jwks`));
let core: Core | undefined;

function running(): Core {
  core ??= loadCore(module, policy);
  return {
    body: (...args) => keep(() => core!.body(...args)),
    decide: (...args) => keep(() => core!.decide(...args)),
  };
}

function attachedBuckets(env: Env): Record<string, AttachedBucket> {
  return Object.fromEntries(
    Object.entries(env.BUCKETS ?? {}).map(([name, binding]) => {
      if (!env[binding]) throw new Error(`BUCKETS names the binding ${binding}, which does not exist`);
      return [name, env[binding] as AttachedBucket];
    }),
  );
}

/** A core that failed may be left half way through, so the next request starts another. */
function keep<T>(work: () => T): T {
  try {
    return work();
  } catch (error) {
    core = undefined;
    throw error;
  }
}

export default {
  async fetch(request: Request, env: Env): Promise<Response> {
    if (!env.ACCOUNT_ID || !env.AUDIENCE) throw new Error("ACCOUNT_ID and AUDIENCE must be set");
    if (new URL(request.url).pathname === "/health") {
      running();
      attachedBuckets(env);
      await env.CLOUDFLARE_TOKEN.get();
      return Response.json({ ok: true });
    }
    return createGateway({
      account: env.ACCOUNT_ID,
      audience: env.AUDIENCE,
      keys,
      core: running,
      buckets: attachedBuckets(env),
      token: () => env.CLOUDFLARE_TOKEN.get(),
      fetch: (input, init) => fetch(input, init),
      log: (entry) => console.log(JSON.stringify(entry)),
    })(request);
  },
};
