import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import viteConfig, { createViteConfig } from "./vite.config";
import { createServer } from "vite";

mkdirSync(".tmp", { recursive: true });
const uiDirectory = mkdtempSync(resolve(".tmp/clicky-ui-"));
const options = { localUI: false, uiDirectory, apiURL: "http://localhost:8080" };
// React Grab is compiled by its own toolchain: these exports have no file under src.
const reactGrabExports = { "./react-grab": { import: "./dist/react-grab/index.js" }, "./react-grab/styles.css": "./dist/react-grab/styles.css" };

beforeAll(() => {
  const source = resolve(uiDirectory, "packages/ui/src");
  mkdirSync(`${source}/styles`, { recursive: true });
  mkdirSync(resolve(source, "../dist/runtime"), { recursive: true });
  writeFileSync(resolve(source, "../dist/runtime/importmap.json"), "{}");
  mkdirSync(resolve(source, "../dist/themes/ocean"), { recursive: true });
  writeFileSync(resolve(source, "../dist/themes/ocean/ocean.css"), "");
  mkdirSync(resolve(source, "../dist/react-grab"), { recursive: true });
  for (const file of ["index.js", "styles.css"]) writeFileSync(resolve(source, "../dist/react-grab", file), "");
  for (const file of ["index.ts", "components.ts", "tailwind-preset.ts", "styles/full.css", "styles/mdx-editor.css"]) {
    writeFileSync(resolve(source, file), "");
  }
  writeFileSync(resolve(source, "../package.json"), JSON.stringify({ exports: {
    ".": { import: "./dist/index.js" },
    "./components": { import: "./dist/components.js" },
    "./tailwind-preset": { import: "./dist/tailwind-preset.js" },
    "./styles.css": "./dist/styles.css",
    "./mdx-editor.css": "./dist/mdx-editor.css",
    "./runtime/*": "./dist/runtime/*",
    "./themes/*": "./dist/themes/*/*.css",
    ...reactGrabExports,
  } }));
});
afterAll(() => rmSync(uiDirectory, { recursive: true }));
afterEach(() => vi.unstubAllEnvs());

describe("Clicky UI resolution", () => {
  it("watches the external source tree for live component changes", async () => {
    const config = createViteConfig({ ...options, localUI: true });
    const server = await createServer({ ...config, root: resolve("webapp"), configFile: false, server: { ...config.server, middlewareMode: true, ws: false } });
    try {
      const source = resolve(uiDirectory, "packages/ui/src");
      await expect.poll(() => Object.keys(server.watcher.getWatched()), { timeout: 3000 }).toContain(source);
      const changed: string[] = [];
      server.watcher.on("change", (path) => changed.push(path));
      // getWatched lists the directory before inotify has attached to it on
      // linux, so a single write can land unseen; rewrite until one is reported.
      let revision = 0;
      await expect.poll(() => {
        writeFileSync(`${source}/components.ts`, `export const revision = ${++revision};\n`);
        return changed;
      }, { timeout: 5000 }).toContain(`${source}/components.ts`);
    } finally {
      await server.close();
    }
  });

  it("ignores local development environment variables during production builds", async () => {
    vi.stubEnv("TELLTALE_DEV", "1");
    vi.stubEnv("TELLTALE_CLICKY_UI_DIR", `${uiDirectory}/missing`);
    const config = await viteConfig({ command: "build", mode: "production" });
    expect(config.resolve?.alias).toEqual([]);
  });

  it("builds against local source in local-ui mode", async () => {
    vi.stubEnv("TELLTALE_CLICKY_UI_DIR", uiDirectory);
    const config = await viteConfig({ command: "build", mode: "local-ui" });
    const aliases = config.resolve?.alias;
    if (!Array.isArray(aliases)) throw new Error("Expected alias array");
    expect(aliases.find((alias) => new RegExp(alias.find).test("@flanksource/clicky-ui/components"))?.replacement).toBe(`${uiDirectory}/packages/ui/src/components.ts`);
  });

  it("builds relative asset URLs, so a host can mount the viewer under a prefix", () => {
    expect(createViteConfig(options).base).toBe("./");
  });

  it("keeps production builds on installed dependencies", () => {
    const config = createViteConfig(options);
    expect(config.resolve?.alias).toEqual([]);
  });

  it("resolves generated runtime assets from the local package build", () => {
    const aliases = createViteConfig({ ...options, localUI: true }).resolve?.alias;
    if (!Array.isArray(aliases)) throw new Error("Expected alias array");
    const entry = "@flanksource/clicky-ui/runtime/importmap.json";
    const alias = aliases.find(value => new RegExp(value.find).test(entry));
    expect(alias && entry.replace(alias.find, alias.replacement)).toBe(`${uiDirectory}/packages/ui/dist/runtime/importmap.json`);
  });

  it("substitutes the same export subpath at every wildcard in the target", () => {
    const aliases = createViteConfig({ ...options, localUI: true }).resolve?.alias;
    if (!Array.isArray(aliases)) throw new Error("Expected alias array");
    const entry = "@flanksource/clicky-ui/themes/ocean";
    const alias = aliases.find(value => new RegExp(value.find).test(entry));
    expect(alias && entry.replace(alias.find, alias.replacement)).toBe(`${uiDirectory}/packages/ui/dist/themes/ocean/ocean.css`);
  });

  it("uses exact aliases for local source, CSS, and theme entries", () => {
    const config = createViteConfig({ ...options, localUI: true });
    const aliases = config.resolve?.alias;
    expect(Array.isArray(aliases)).toBe(true);
    if (!Array.isArray(aliases)) throw new Error("Expected alias array");
    const components = aliases.find((alias) => new RegExp(alias.find).test("@flanksource/clicky-ui/components"));
    expect(components?.replacement).toBe(`${uiDirectory}/packages/ui/src/components.ts`);
    expect(aliases.find((alias) => new RegExp(alias.find).test("@flanksource/clicky-ui/mdx-editor.css"))?.replacement).toBe(`${uiDirectory}/packages/ui/src/styles/mdx-editor.css`);
    expect(aliases.some((alias) => new RegExp(alias.find).test("@flanksource/clicky-ui-extra"))).toBe(false);
    expect(config.resolve?.dedupe).toEqual(expect.arrayContaining(["react", "react-dom", "@tanstack/react-query"]));
    expect(config.server?.fs?.allow).toContain(`${uiDirectory}/packages/ui`);
  });

  it("resolves the separately compiled React Grab entries from the local package build", () => {
    const aliases = createViteConfig({ ...options, localUI: true }).resolve?.alias;
    if (!Array.isArray(aliases)) throw new Error("Expected alias array");
    const replacement = (entry: string) => aliases.find(alias => new RegExp(alias.find).test(entry))?.replacement;
    expect({ module: replacement("@flanksource/clicky-ui/react-grab"), styles: replacement("@flanksource/clicky-ui/react-grab/styles.css") }).toEqual({
      module: `${uiDirectory}/packages/ui/dist/react-grab/index.js`,
      styles: `${uiDirectory}/packages/ui/dist/react-grab/styles.css`,
    });
  });

  it("fails when a React Grab entry has not been built", () => {
    const unbuilt = mkdtempSync(resolve(".tmp/clicky-ui-unbuilt-"));
    try {
      mkdirSync(resolve(unbuilt, "packages/ui/src"), { recursive: true });
      writeFileSync(resolve(unbuilt, "packages/ui/src/index.ts"), "");
      writeFileSync(resolve(unbuilt, "packages/ui/package.json"), JSON.stringify({ exports: reactGrabExports }));
      expect(() => createViteConfig({ ...options, localUI: true, uiDirectory: unbuilt })).toThrow(`Missing local Clicky UI build output ${unbuilt}/packages/ui/dist/react-grab/index.js; build the local package first`);
    } finally {
      rmSync(unbuilt, { recursive: true });
    }
  });

  it("fails when local source is explicitly requested but missing", () => {
    expect(() => createViteConfig({ ...options, localUI: true, uiDirectory: `${uiDirectory}/missing` })).toThrow("TELLTALE_CLICKY_UI_DIR");
  });
});
