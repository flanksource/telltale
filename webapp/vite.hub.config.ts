import { fileURLToPath } from "node:url";
import { defineConfig, mergeConfig } from "vite";
import viteConfig from "./vite.config";

const here = (path: string) => fileURLToPath(new URL(path, import.meta.url));

/** The page of the vault hub, which has a binary of its own. */
export default defineConfig(async env => mergeConfig(await viteConfig(env), {
  // The page has more than one path, and its content policy allows no <base>.
  base: "/",
  build: {
    outDir: here("hubpage/dist"),
    emptyOutDir: true,
    // The content policy allows no data: address for a font or a script.
    assetsInlineLimit: 0,
    rolldownOptions: { input: here("hub.html") },
  },
}));
