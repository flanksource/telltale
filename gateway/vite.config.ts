import { readFileSync } from "node:fs";
import { defineConfig, type Plugin } from "vite";

// Each mode is a Worker. Its program and policy stay imports: a deployment supplies both beside the script.
const workers: Record<string, string> = { gateway: "src/worker.mjs", mcp: "src/mcp.mjs", access: "src/access.mjs", "access-gateway": "src/access-gateway.mjs", transform: "src/transform.mjs", onepassword: "src/onepassword.mjs" };

// 1Password publishes its library for Node, which reads its program from a file. A Worker may only import one. The
// rest of what it takes from Node is the name of the system, and a way to the desktop app that is never used here.
const node: Record<string, string> = {
  fs: "export default {};",
  path: "export default {};",
  os: 'export default { type: () => "Linux", arch: () => "wasm" };',
  util: "const { TextDecoder, TextEncoder } = globalThis; export { TextDecoder, TextEncoder };",
};
const loading = `const path = require('path').join(__dirname, 'core_bg.wasm');
const bytes = require('fs').readFileSync(path);

const wasmModule = new WebAssembly.Module(bytes);`;

const licence = `/*! With 1Password's JavaScript SDK:\n\n${readFileSync(new URL("src/1password.LICENSE", import.meta.url), "utf8")}*/`;

const onePassword: Plugin = {
  name: "1password",
  enforce: "pre",
  resolveId: (id) => (id in node ? `\0node:${id}` : undefined),
  load: (id) => (id.startsWith("\0node:") ? node[id.slice(6)] : undefined),
  transform(code, id) {
    if (!id.endsWith("/sdk-core/nodejs/core.js")) return;
    if (!code.includes(loading)) throw new Error("1Password's library loads its program in another way now: change vite.config.ts");
    return `import wasmModule from "./onepassword.wasm";\n${code.replace(loading, "")}`;
  },
};

export default defineConfig(({ mode }) => ({
  plugins: mode === "onepassword" ? [onePassword] : [],
  build: {
    target: "es2023",
    minify: false,
    emptyOutDir: false,
    lib: { entry: workers[mode], formats: ["es"], fileName: () => `${mode}.js` },
    commonjsOptions: { transformMixedEsModules: true },
    rollupOptions: {
      makeAbsoluteExternalsRelative: false,
      output: { banner: mode === "onepassword" ? licence : "" },
      external: ["./gateway.wasm", "./mcp.wasm", "./access.wasm", "./access-gateway.wasm", "./policies.yaml", "./transform.wasm", "./onepassword.wasm", "./policy.cedar", "cloudflare:workers"],
    },
  },
}));
