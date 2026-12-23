import { defineConfig } from "vite";

// check.js runs under Node, with core.wasm, cedar.wasm and gateway.cedarschema beside it.
export default defineConfig({
  ssr: { noExternal: true },
  build: {
    ssr: "src/check-cli.ts",
    target: "node24",
    minify: false,
    emptyOutDir: false,
    rollupOptions: { output: { entryFileNames: "check.js" } },
  },
});
