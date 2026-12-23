// Starts cmd/gateway-worker, compiled from Go, for each request. Everything else is Go.

import "../build/wasm_exec.js";
import module from "./gateway.wasm";
import policy from "./policy.cedar";

globalThis.tryCatch = (work) => {
  try {
    return { result: work() };
  } catch (error) {
    return { error };
  }
};

export default {
  async fetch(request, env, ctx) {
    const go = new Go();
    const binding = {};
    const ready = Promise.withResolvers();
    const served = Promise.withResolvers();
    const instance = await WebAssembly.instantiate(module, { ...go.importObject, workers: { ready: ready.resolve } });
    // It never ends by itself, so its end is a crash, which Go has logged by then.
    const crashed = go.run(instance, { env: { ...env, POLICY: policy, SERVED: served.resolve }, ctx, binding }).then(() => {
      served.resolve();
      throw new Error("the gateway crashed");
    });
    try {
      await Promise.race([ready.promise, crashed]);
      ctx.waitUntil(served.promise);
      return await Promise.race([binding.handleRequest(request), crashed]);
    } catch {
      return Response.json(
        { success: false, errors: [{ code: 500, message: "telltale gateway: it crashed; see its log" }], messages: [], result: null },
        { status: 500 },
      );
    }
  },
};
