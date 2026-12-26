import { defineConfig } from "vite";

// Each mode is a Worker. Its program and policy stay imports: a deployment supplies both beside the script.
const workers: Record<string, string> = { gateway: "src/worker.mjs", mcp: "src/mcp.mjs", access: "src/access.mjs", transform: "src/transform.mjs" };

export default defineConfig(({ mode }) => ({
  build: {
    target: "es2023",
    minify: false,
    emptyOutDir: false,
    lib: { entry: workers[mode], formats: ["es"], fileName: () => `${mode}.js` },
    rollupOptions: { external: ["./gateway.wasm", "./mcp.wasm", "./access.wasm", "./policies.yaml", "./transform.wasm", "./policy.cedar", "cloudflare:workers"] },
  },
}));
