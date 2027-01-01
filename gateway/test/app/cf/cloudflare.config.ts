import { bindings, defineConfig, triggers } from "cf/config";

// The app that ../wrangler/wrangler.json describes, for cf.
export default defineConfig({
  accountId: "0123456789abcdef0123456789abcdef",
  worker: {
    name: "app",
    entrypoint: "../index.js",
    compatibilityDate: "2026-07-01",
    workersDev: false,
    previewUrls: false,
    domains: ["app.example.com"],
    triggers: [triggers.scheduled({ schedule: "0 3 * * *" })],
    observability: { enabled: true },
    env: {
      GREETING: bindings.text("hello"),
      ASSETS: bindings.assets(),
      DB: bindings.d1({ name: "shop", id: "8dd73741-d5a8-491d-b9ab-7dd272b89cb8" }),
      FILES: bindings.r2({ name: "files" }),
      IMAGES: bindings.images(),
    },
  },
});
