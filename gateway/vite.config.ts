import { defineConfig } from "vite";

// The core and the policy stay imports: a deployment supplies both beside gateway.js.
export default defineConfig({
  build: {
    target: "es2023",
    minify: false,
    emptyOutDir: false,
    lib: { entry: "src/index.ts", formats: ["es"], fileName: () => "gateway.js" },
    rollupOptions: { external: ["./core.wasm", "./policy.cedar"] },
  },
});
