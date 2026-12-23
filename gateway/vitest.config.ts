import { defineConfig } from "vitest/config";

// The specs judge with the real core: run task gateway:build first.
export default defineConfig({
  test: { name: "gateway", environment: "node", include: ["test/*.test.ts"] },
});
