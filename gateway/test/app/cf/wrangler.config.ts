import { defineWranglerConfig } from "wrangler/experimental-config";

// What cf builds the app with.
export default defineWranglerConfig({ assetsDirectory: "../public" });
