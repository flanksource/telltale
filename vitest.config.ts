import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, resolve } from "node:path";
import { defineConfig } from "vitest/config";

const webappRequire = createRequire(new URL("./webapp/package.json", import.meta.url));
const sharedRuntimes = ["react", "react-dom", "@tanstack/react-query"];

// recharts is a peer of Clicky UI, so it resolves from Clicky UI's install, not the webapp's. The aliases above only reach modules Vite
// processes; recharts' CommonJS `main` is loaded by Node, which resolves its own `react` (the sibling checkout's 18.x when Clicky UI is linked)
// and breaks hooks against the webapp's React. Aliasing it to its ES module entry puts it, and the React it imports, through Vite.
function esModuleEntry(name: string) {
  const manifest = createRequire(webappRequire.resolve("@flanksource/clicky-ui/data")).resolve(`${name}/package.json`);
  const entry = (JSON.parse(readFileSync(manifest, "utf8")) as { module?: string }).module;
  if (!entry) throw new Error(`${name} has no "module" entry to alias in the unit project`);
  return resolve(dirname(manifest), entry);
}

export default defineConfig({
  test: {
    projects: [
      {
        resolve: {
          alias: { ...Object.fromEntries(sharedRuntimes.map(name => [name, dirname(webappRequire.resolve(`${name}/package.json`))])), recharts: esModuleEntry("recharts") },
          dedupe: sharedRuntimes,
        },
        test: {
          name: "unit",
          environment: "jsdom",
          server: { deps: { inline: true } },
          include: ["webapp/src/**/*.test.tsx"],
          setupFiles: ["./webapp/src/test/setup.ts"],
        },
      },
      {
        test: {
          name: "config",
          environment: "node",
          include: ["webapp/*.test.ts"],
        },
      },
      "./gateway/vitest.config.ts",
      {
        test: {
          name: "actions",
          environment: "node",
          include: ["actions/**/*.test.ts"],
        },
      },
      {
        test: {
          name: "api",
          environment: "node",
          include: ["packages/api/test/*.spec.ts"],
          // Each spec drives real telltale servers and child processes.
          testTimeout: 30000,
          hookTimeout: 30000,
        },
      },
    ],
  },
});
