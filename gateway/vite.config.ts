import { defineConfig } from "vite";

// The program and the policy stay imports: a deployment supplies both beside gateway.js, or beside mcp.js with --mode mcp.
export default defineConfig(({ mode }) => ({
  build: {
    target: "es2023",
    minify: false,
    emptyOutDir: false,
    lib: mode === "mcp"
      ? { entry: "src/mcp.mjs", formats: ["es"], fileName: () => "mcp.js" }
      : { entry: "src/worker.mjs", formats: ["es"], fileName: () => "gateway.js" },
    rollupOptions: { external: ["./gateway.wasm", "./mcp.wasm", "./policy.cedar"] },
  },
}));
