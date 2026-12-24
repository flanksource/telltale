// Evaluates the CEL transforms of the MCP gateway's policies: starts cmd/transform-worker, compiled from Go, for each.

import { WorkerEntrypoint } from "cloudflare:workers";
import { start } from "./program.mjs";
import module from "./transform.wasm";

/** What the gateway binds as TRANSFORMS. Nothing on the internet reaches an entrypoint with a name. */
export class Transforms extends WorkerEntrypoint {
  fetch(request) {
    return start(module, request, this.env, this.ctx, () => new Response("the program crashed", { status: 500 }));
  }
}

export default {
  fetch: () => new Response("this Worker is for the MCP gateway alone", { status: 404 }),
};
