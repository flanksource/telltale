import { defineConfig } from "vite";

// The program and the policy stay imports: a deployment supplies both beside gateway.js.
export default defineConfig({
  build: {
    target: "es2023",
    minify: false,
    emptyOutDir: false,
    lib: { entry: "src/worker.mjs", formats: ["es"], fileName: () => "gateway.js" },
    rollupOptions: { external: ["./gateway.wasm", "./policy.cedar"] },
  },
});
