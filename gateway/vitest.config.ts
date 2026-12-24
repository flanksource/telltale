import { fileURLToPath } from "node:url";
import { defineConfig } from "vitest/config";

const at = (path: string) => fileURLToPath(new URL(path, import.meta.url));

// The specs run what Go compiles to: run task gateway:build first. Node cannot import what a Worker does.
export default defineConfig({
  plugins: [
    {
      name: "worker-modules",
      enforce: "pre",
      resolveId: (id) => (id === "./gateway.wasm" || id === "./policy.cedar" ? `\0${id}` : undefined),
      load(id) {
        const read = (path: string, rest = "") => `import { readFileSync } from "node:fs"; const file = readFileSync(${JSON.stringify(at(path))}${rest});`;
        if (id === "\0./gateway.wasm") return `${read("dist/gateway.wasm")} export default new WebAssembly.Module(file);`;
        if (id === "\0./policy.cedar") return `${read("../pkg/proxy/cedar/testdata/policy.cedar", ', "utf8"')} export default file;`;
      },
    },
  ],
  test: { name: "gateway", environment: "node", include: ["test/*.test.ts"], testTimeout: 30_000 /* a spec may start the runtime with 50 MB of programs */ },
});
